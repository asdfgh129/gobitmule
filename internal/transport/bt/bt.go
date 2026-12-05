// Package bttransport is the P1 WBS 7 BitTorrent / magnet Transport.
//
// It moves bytes from a torrent into the scheduler-owned ChunkWriter. The frozen
// Resource (ADR-0013) already carries the BT identity (infohash, private flag,
// trackers, raw metainfo), so no new fields are added. anacrolix/torrent is used
// as an in-process client; piece download is driven by the library and we copy
// the selected file's bytes back into the ChunkWriter via file.NewReader().
package bttransport

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	pp "github.com/anacrolix/torrent/peer_protocol"
	"github.com/anacrolix/torrent/storage"
	"github.com/asdfgh129/gobitmule/internal/core"
)

// Transport is the BitTorrent / magnet Transport.
type Transport struct {
	guard          core.URLGuard
	creds          core.CredentialStore
	bootstrapPeers []net.Addr // optional known peers (test seam + private-trackers bootstrap)
	dhtBootstrap   []net.Addr // optional custom DHT routers (restricted networks / isolated lab)
	plainHandshake bool       // prefer plaintext over MSE on outgoing handshakes (MSE stays as fallback)
	policy         SeedingPolicy
	observer       SeedingObserver
	manager        *SeedingManager
	logger         *slog.Logger // optional: daemon log for peer/tracker/DHT/metadata events
}

// Option customizes the Transport at construction.
type Option func(*Transport)

// WithPlainHandshake makes outgoing BT handshakes prefer a plaintext header
// instead of MSE obfuscation. The library default is MSE-first, but the daemon
// enables this option by default (bt.preferPlainHandshake): on long-tail public
// swarms many peers close the socket on an initial obfuscated handshake, which
// starves the download. It only changes the preference; RequirePreferred stays
// false, so encrypted-only peers remain reachable via fallback. No ADR-0004
// policy (NoUpload / Seed=false / private flag) changes.
func WithPlainHandshake() Option {
	return func(t *Transport) { t.plainHandshake = true }
}

// WithBootstrapPeers injects known peer addresses into every added torrent. This
// is a legitimate production feature (bootstrap / known-peer list) and doubles as
// the loopback test seam.
func WithBootstrapPeers(addrs ...net.Addr) Option {
	return func(t *Transport) { t.bootstrapPeers = append(t.bootstrapPeers, addrs...) }
}

// WithDHTBootstrapNodes injects custom DHT router addresses into the underlying
// client. This is a legitimate production feature for restricted networks
// (private DHT swarms, or isolation segments where the public routers are
// unreachable). It ONLY supplies the routers used to bootstrap the DHT routing
// table: pure-magnet metadata discovery still traverses the real DHT protocol
// (get_peers / announce_peer / ut_metadata), it does not bypass DHT with a known
// peer or a .torrent file. When unset, the library defaults (public routers) apply.
func WithDHTBootstrapNodes(addrs ...net.Addr) Option {
	return func(t *Transport) { t.dhtBootstrap = append(t.dhtBootstrap, addrs...) }
}

func New(g core.URLGuard, creds core.CredentialStore, opts ...Option) *Transport {
	t := &Transport{guard: g, creds: creds, manager: newSeedingManager(context.Background())}
	for _, o := range opts {
		o(t)
	}
	return t
}

// WithSeedingPolicy enables ADR-0021 path A bounded upload etiquette. Without
// it the Transport is leech-only, which is what the WBS 11 interop lab needs.
func WithSeedingPolicy(p SeedingPolicy) Option {
	return func(t *Transport) { t.policy = p }
}

// WithoutSeeding is the explicit spelling of the leech-only default.
func WithoutSeeding() Option {
	return func(t *Transport) { t.policy = SeedingPolicy{} }
}

// WithSeedingObserver wires the optional tasks.bytes_* / state observer.
func WithSeedingObserver(o SeedingObserver) Option {
	return func(t *Transport) { t.observer = o }
}

// WithLifecycleContext binds background seeding sessions to the daemon's
// lifetime so shutdown never leaves a client or temp directory behind.
func WithLifecycleContext(ctx context.Context) Option {
	return func(t *Transport) { t.manager = newSeedingManager(ctx) }
}

// WithLogger routes BT transport events into the daemon log. Without it the
// anacrolix client is silent by default, which made a stalled magnet task
// indistinguishable from a healthy one (no tracker answer, no peer dial, no
// metadata) in the console.
func WithLogger(l *slog.Logger) Option {
	return func(t *Transport) { t.logger = l }
}

// Close cancels all background seeding sessions and waits for their cleanup.
// It is safe to call more than once.
func (t *Transport) Close() error {
	t.manager.Close()
	return nil
}

func (t *Transport) Name() string { return "bt" }

func (t *Transport) Supports(r *core.Resource) bool {
	return r != nil && r.Kind == core.KindTorrent
}

// Probe learns the selected file size. For an embedded metainfo it is a pure
// parse; for a pure magnet it spins up a temporary client to fetch metadata
// (DHT / trackers / bootstrap peers), bounded by ctx.
func (t *Transport) Probe(ctx context.Context, r *core.Resource) (*core.ProbeResult, error) {
	if !t.Supports(r) {
		return nil, core.Err(core.E_RESOLVE_FAILED, "bt transport requires a torrent resource")
	}
	if len(r.Identity.TorrentMeta) > 0 {
		mi, err := metainfo.Load(bytes.NewReader(r.Identity.TorrentMeta))
		if err != nil {
			return nil, core.Err(core.E_INVALID_INPUT, "invalid embedded metainfo: %v", err)
		}
		info, err := mi.UnmarshalInfo()
		if err != nil {
			return nil, core.Err(core.E_INVALID_INPUT, "invalid embedded info dictionary: %v", err)
		}
		name, size := pickInfoFile(&info, r)
		return &core.ProbeResult{Size: size, AcceptRanges: true, Filename: name}, nil
	}
	// Pure magnet: fetch metadata via the torrent network.
	dataDir, err := os.MkdirTemp("", "ud-bt-probe-")
	if err != nil {
		return nil, core.Err(core.E_INTERNAL, "cannot create probe dir: %v", err)
	}
	defer os.RemoveAll(dataDir)
	cfg := clientConfigWithLogger(r, dataDir, t.plainHandshake, t.dhtBootstrap, t.logger)
	// LIFO with the two defers below: cl.Close() → close storage → remove dir.
	defer closeClientStorage(cfg)
	cl, err := newBTClient(cfg, t.logger)
	if err != nil {
		return nil, core.Err(core.E_TRANSIENT_NETWORK, "bt client init failed: %v", err)
	}
	defer cl.Close()
	spec := &torrent.TorrentSpec{Trackers: r.Identity.Trackers}
	if r.Identity.InfoHashV1 != "" {
		ih, err := infoHashFromHex(r.Identity.InfoHashV1)
		if err != nil {
			return nil, err
		}
		spec.InfoHash = ih
	}
	if spec.InfoHash == (metainfo.Hash{}) {
		return nil, core.Err(core.E_RESOLVE_FAILED, "magnet has no usable infohash")
	}
	tor, _, err := cl.AddTorrentSpec(spec)
	if err != nil {
		return nil, core.Err(core.E_RESOLVE_FAILED, "cannot add magnet: %v", err)
	}
	t.injectBootstrap(tor)
	if t.logger != nil {
		t.logger.Info("bt probe metadata fetch", "resource", r.ID, "trackers", len(spec.Trackers))
	}
	if err := waitInfo(ctx, tor); err != nil {
		if t.logger != nil {
			t.logger.Warn("bt probe metadata failed", "resource", r.ID, "error", err)
		}
		return nil, core.Err(core.E_RESOLVE_FAILED, "magnet metadata not available: %v", err)
	}
	if t.logger != nil {
		t.logger.Info("bt probe metadata ready", "resource", r.ID, "name", tor.Name())
	}
	info := tor.Info()
	name, size := pickInfoFile(info, r)
	return &core.ProbeResult{Size: size, AcceptRanges: true, Filename: name}, nil
}

// Run drains the authoritative chunk plan from the ChunkWriter, downloading the
// selected torrent file and copying its bytes back through the Budget.
func (t *Transport) Run(ctx context.Context, r *core.Resource, w core.ChunkWriter, b core.Budget) error {
	if !t.Supports(r) {
		return core.Err(core.E_RESOLVE_FAILED, "bt transport requires a torrent resource")
	}
	dataDir, err := os.MkdirTemp("", "ud-bt-")
	if err != nil {
		return core.Err(core.E_INTERNAL, "cannot create bt data dir: %v", err)
	}

	cfg := clientConfigWithLogger(r, dataDir, t.plainHandshake, t.dhtBootstrap, t.logger, t.policy)
	cl, err := newBTClient(cfg, t.logger)
	if err != nil {
		_ = os.RemoveAll(dataDir)
		closeClientStorage(cfg)
		return core.Err(core.E_TRANSIENT_NETWORK, "bt client init failed: %v", err)
	}
	// A seeding session may take ownership of cl/dataDir after the download
	// completes. In that case the session (not these defers) closes the client
	// and removes the temp directory, when its bounded target, the daemon
	// context, or Transport.Close() ends it.
	handedOff := false
	defer func() {
		if handedOff {
			return
		}
		cl.Close()
		closeClientStorage(cfg)
		_ = os.RemoveAll(dataDir)
	}()

	spec, err := buildSpec(r)
	if err != nil {
		return err
	}
	tor, _, err := cl.AddTorrentSpec(spec)
	if err != nil {
		return core.Err(core.E_RESOLVE_FAILED, "cannot add torrent: %v", err)
	}
	t.injectBootstrap(tor)

	if t.logger != nil {
		t.logger.Info("bt metadata fetch", "resource", r.ID,
			"trackers", len(spec.Trackers), "listenPort", cfg.ListenPort)
	}
	if err := waitInfo(ctx, tor); err != nil {
		if t.logger != nil {
			t.logger.Warn("bt metadata failed", "resource", r.ID, "error", err)
		}
		return core.Err(core.E_TRANSIENT_NETWORK, "torrent metadata unavailable: %v", err)
	}
	if t.logger != nil {
		t.logger.Info("bt metadata ready", "resource", r.ID, "name", tor.Name())
	}

	file := pickFile(tor, r)
	if file == nil {
		return core.Err(core.E_RESOLVE_FAILED, "torrent contains no files")
	}
	file.Download()

	reader := file.NewReader()
	defer reader.Close()
	reader.SetContext(ctx)
	reader.SetReadahead(1 << 20)

	// A stalled magnet often has zero chunks for minutes. Logging a snapshot
	// disambiguates "no peers/tracker answer" from "peers connected but no
	// useful pieces", which is the difference between a port problem and a
	// swarm/source problem.
	var progressTick <-chan time.Time
	if t.logger != nil {
		progressTicker := time.NewTicker(10 * time.Second)
		defer progressTicker.Stop()
		progressTick = progressTicker.C
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-progressTick:
			reportBTProgress(t.logger, r, tor)
		default:
		}
		c, ok, err := w.Next(ctx)
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		if c.Start < 0 || c.Start+c.Length > file.Length() {
			_ = w.Release(ctx, c, core.Err(core.E_INVALID_INPUT,
				"chunk [%d,%d) outside file bounds [0,%d)", c.Start, c.Start+c.Length, file.Length()))
			return core.Err(core.E_INVALID_INPUT, "chunk range outside the selected file")
		}
		buf := make([]byte, c.Length)
		if _, err := reader.Seek(c.Start, io.SeekStart); err != nil {
			_ = w.Release(ctx, c, err)
			return core.Err(core.E_TRANSIENT_NETWORK, "seek failed at %d: %v", c.Start, err)
		}
		if err := readWithBudget(ctx, reader, buf, b); err != nil {
			_ = w.Release(ctx, c, err)
			return err
		}
		if err := w.WriteChunk(ctx, c, buf); err != nil {
			return err
		}
	}
	// ADR-0021 path A: after the bytes have been handed to the ChunkWriter,
	// keep the torrent alive for bounded, honest seeding. Run returns
	// immediately so the scheduler worker is not held for the whole seed
	// window; the SeedingManager owns the remaining lifetime.
	if t.beginSeeding(r, cl, tor, dataDir, cfg) {
		handedOff = true
	}
	return nil
}

// beginSeeding hands the completed torrent to the background manager. It
// returns false (leaving cleanup to Run's defers) for leech-only transports,
// private torrents, or a manager that has already been closed.
func (t *Transport) beginSeeding(r *core.Resource, cl *torrent.Client, tor *torrent.Torrent, dataDir string, cfg *torrent.ClientConfig) bool {
	if !seedingApplicable(t.policy, r) || t.manager == nil {
		return false
	}
	return t.manager.start(newSession(r, cl, tor, dataDir, cfg, t.policy, t.observer))
}

// buildSpec assembles a TorrentSpec from the Resource identity.
func buildSpec(r *core.Resource) (*torrent.TorrentSpec, error) {
	if len(r.Identity.TorrentMeta) > 0 {
		mi, err := metainfo.Load(bytes.NewReader(r.Identity.TorrentMeta))
		if err != nil {
			return nil, core.Err(core.E_INVALID_INPUT, "invalid metainfo: %v", err)
		}
		spec := torrent.TorrentSpecFromMetaInfo(mi)
		if len(r.Identity.Trackers) > 0 && len(spec.Trackers) == 0 {
			spec.Trackers = r.Identity.Trackers
		}
		return spec, nil
	}
	if r.Identity.InfoHashV1 != "" {
		ih, err := infoHashFromHex(r.Identity.InfoHashV1)
		if err != nil {
			return nil, err
		}
		return &torrent.TorrentSpec{InfoHash: ih, Trackers: r.Identity.Trackers}, nil
	}
	return nil, core.Err(core.E_RESOLVE_FAILED, "resource has neither metainfo nor infohash")
}

// clientConfig builds a per-task anacrolix client config. Private torrents
// MUST NOT use DHT or PEX (BT-08). Seeding is opt-in via an explicit
// SeedingPolicy: with no policy the transport stays leech-only, which is the
// WBS 7 behaviour kept for the WBS 11 interop lab. Note that "库默认
// Seed=false" is a library default, NOT a product boundary (ADR-0004/0017
// require us to implement the etiquette ourselves; see ADR-0021).
// dhtAddrIsLoopback reports whether a custom DHT router is a loopback address.
// Only loopback routers need the security-extension override; routable private
// DHT routers retain the library's IP-derived secure node IDs.
func dhtAddrIsLoopback(a net.Addr) bool {
	host, _, err := net.SplitHostPort(a.String())
	if err != nil {
		host = a.String()
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func clientConfig(r *core.Resource, dataDir string, plainHandshake bool, dhtBootstrap []net.Addr, policies ...SeedingPolicy) *torrent.ClientConfig {
	return clientConfigWithLogger(r, dataDir, plainHandshake, dhtBootstrap, nil, policies...)
}

// clientConfigWithLogger builds the config and, when logger is non-nil, wires
// the library's structured log plus callbacks for the events that matter for a
// stalled magnet: tracker announcements, DHT queries, peer handshakes and
// piece bytes. All handler bodies are small and side-effect free (logging only).
func clientConfigWithLogger(r *core.Resource, dataDir string, plainHandshake bool, dhtBootstrap []net.Addr,
	logger *slog.Logger, policies ...SeedingPolicy) *torrent.ClientConfig {
	// Start from the defaults so the rate limiters and other required fields are
	// populated, then apply the BT-specific policy for this Resource.
	cfg := torrent.NewDefaultClientConfig()
	if len(dhtBootstrap) > 0 {
		// Custom DHT routers for restricted networks / the isolated L4 lab.
		// The public router defaults stay untouched when none are supplied.
		nodes := make([]dht.Addr, 0, len(dhtBootstrap))
		loopbackRouter := false
		for _, a := range dhtBootstrap {
			if a == nil {
				continue
			}
			nodes = append(nodes, dht.NewAddr(a))
			if dhtAddrIsLoopback(a) {
				loopbackRouter = true
			}
		}
		cfg.DhtStartingNodes = func(network string) dht.StartingNodesGetter {
			return func() ([]dht.Addr, error) { return nodes, nil }
		}
		// Loopback routers cannot present IP-derived secure node IDs, so a
		// lab-local DHT would otherwise reject them. Only that case disables
		// the security extension; routable custom routers keep it enabled.
		if loopbackRouter {
			cfg.ConfigureAnacrolixDhtServer = func(sc *dht.ServerConfig) {
				sc.NoSecurity = true
			}
		}
	}
	cfg.NoDHT = r.Identity.Private
	cfg.DisablePEX = r.Identity.Private
	cfg.NoUpload = true
	cfg.Seed = false
	cfg.PeerID = honestPeerID()
	cfg.ListenHost = func(network string) string { return "" }
	// Keep the library default (ephemeral) here; applySeedingPolicy overrides
	// it with bt.listenPort for every task, including leech-only downloads.
	// A fixed inbound port is what lets a router/NAT rule and DHT advertise a
	// reachable peer instead of scattering traffic over random high ports.
	if plainHandshake {
		cfg.HeaderObfuscationPolicy.Preferred = false
	}
	cfg.DefaultStorage = storage.NewFile(dataDir)
	if os.Getenv("UD_BT_DEBUG") != "" {
		cfg.Debug = true
	}
	var p SeedingPolicy
	if len(policies) > 0 {
		p = policies[0]
	}
	applySeedingPolicy(cfg, r, p)
	if logger != nil {
		installBTDiagnostics(cfg, r, logger)
	}
	return cfg
}

// newBTClient binds a client on the configured port. Multiple simultaneous
// BT tasks cannot all own the same port, so a busy port falls back to an
// ephemeral one (logged) instead of failing the whole download. The FIRST task
// keeps the configured port, which is the one the router/NAT rule maps.
func newBTClient(cfg *torrent.ClientConfig, logger *slog.Logger) (*torrent.Client, error) {
	cl, err := torrent.NewClient(cfg)
	if err == nil || cfg.ListenPort <= 0 {
		return cl, err
	}
	if logger != nil {
		logger.Warn("bt listen port busy, falling back to ephemeral",
			"port", cfg.ListenPort, "error", err)
	}
	cfg.ListenPort = 0
	cl, err = torrent.NewClient(cfg)
	return cl, err
}

// installBTDiagnostics turns on anacrolix's own slog stream and adds the
// high-signal callbacks. Tracker URLs may carry a passkey, so only the scheme
// and host are logged; query strings and userinfo are dropped.
func installBTDiagnostics(cfg *torrent.ClientConfig, r *core.Resource, logger *slog.Logger) {
	resourceID := ""
	infoHash := r.Identity.InfoHashV1
	if r != nil {
		resourceID = r.ID
	}
	log := logger.With("engine", "bt", "resource", resourceID, "infoHash", infoHash)
	cfg.Slogger = log
	safeTracker := func(raw string) string {
		if raw == "" {
			return ""
		}
		u, err := url.Parse(raw)
		if err != nil {
			return "<invalid-tracker-url>"
		}
		host := u.Hostname()
		if u.Port() != "" {
			host = net.JoinHostPort(host, u.Port())
		}
		return u.Scheme + "://" + host
	}

	cfg.DHTOnQuery = func(query *krpc.Msg, source net.Addr) bool {
		if query != nil {
			log.Debug("bt dht query", "query", query.Q, "from", source)
		}
		return true // propagate: never change routing behaviour
	}
	cfg.Callbacks.CompletedHandshake = func(conn *torrent.PeerConn, _ torrent.InfoHash) {
		if conn == nil {
			return
		}
		remote := ""
		if addr := conn.RemoteAddr; addr != nil {
			remote = addr.String()
		}
		log.Debug("bt peer handshake", "peer", remote)
	}
	cfg.Callbacks.StatusUpdated = append(cfg.Callbacks.StatusUpdated, func(ev torrent.StatusUpdatedEvent) {
		switch ev.Event {
		case torrent.PeerConnected:
			log.Debug("bt peer connected", "peerID", ev.PeerId)
		case torrent.TrackerAnnounceSuccessful:
			log.Info("bt tracker announce ok", "tracker", safeTracker(ev.Url), "infoHash", ev.InfoHash)
		case torrent.TrackerAnnounceError:
			log.Warn("bt tracker announce failed", "tracker", safeTracker(ev.Url), "error", ev.Error)
		}
	})
	cfg.Callbacks.ReceivedUsefulData = append(cfg.Callbacks.ReceivedUsefulData,
		func(ev torrent.PeerMessageEvent) {
			if ev.Message == nil || ev.Peer == nil {
				return
			}
			if ev.Message.Type == pp.Piece { // log the index, never the payload
				log.Debug("bt piece received", "index", ev.Message.Index, "length", ev.Message.Length)
			}
		})
}

// reportBTProgress logs a compact progress snapshot for an active magnet task.
// Called from the download loop so a stalled task shows peer/piece counts even
// when the library's own debug log is disabled.
func reportBTProgress(logger *slog.Logger, r *core.Resource, tor *torrent.Torrent) {
	if logger == nil || tor == nil {
		return
	}
	st := tor.Stats()
	logger.Debug("bt progress", "resource", r.ID,
		"bytesCompleted", tor.BytesCompleted(), "bytesMissing", tor.BytesMissing(),
		"piecesComplete", st.PiecesComplete, "activePeers", st.ActivePeers, "totalPeers", st.TotalPeers)
}

// closeClientStorage releases the bolt piece-completion handle that
// storage.NewFile opens EAGERLY at config-build time (NewBoltPieceCompletion
// locks <dataDir>/.torrent.bolt.db). torrent.Client.Close treats a
// caller-provided DefaultStorage as caller-owned — it only closes storage it
// created itself — so every client must be followed by this call. Otherwise
// each BT task leaks the handle for the process lifetime: on Linux an open fd
// per task, on Windows a share lock that keeps the task data directory
// undeletable (found by the 2026-11-19 Windows audit, where t.TempDir cleanup
// failed on every bt test).
func closeClientStorage(cfg *torrent.ClientConfig) {
	if cfg == nil {
		return
	}
	if c, ok := cfg.DefaultStorage.(storage.ClientImplCloser); ok {
		_ = c.Close()
	}
}

// CloseClientStorage is the exported form for harnesses that build their own
// client configs (interop suites, udinteropx) and must release the eager bolt
// piece-completion handle after torrent.Client.Close().
func CloseClientStorage(cfg *torrent.ClientConfig) { closeClientStorage(cfg) }

func (t *Transport) injectBootstrap(tor *torrent.Torrent) {
	if len(t.bootstrapPeers) == 0 {
		return
	}
	peers := make([]torrent.PeerInfo, 0, len(t.bootstrapPeers))
	for _, a := range t.bootstrapPeers {
		peers = append(peers, torrent.PeerInfo{Addr: a})
	}
	tor.AddPeers(peers)
}

// waitInfo blocks until the torrent metadata AND its file handles are ready.
//
// Polling Torrent.Info() is not sufficient: anacrolix publishes t.info under
// nameMu inside setInfo() but calls initFiles() only afterwards, so a caller
// that sees Info() != nil and immediately calls Files() races with the
// t.files write (found by the WBS 11 pure-magnet interop case under -race).
// GotInfo() is closed by onSetInfo(), which runs after setInfo() completed,
// so it is the correct readiness signal for both metadata and file handles.
func waitInfo(ctx context.Context, tor *torrent.Torrent) error {
	select {
	case <-tor.GotInfo():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// pickInfoFile returns the display name and size of the file selected for
// download, derived from the metainfo Info and the Resource's selected file.
func pickInfoFile(info *metainfo.Info, r *core.Resource) (string, int64) {
	if info.Length > 0 { // single-file torrent
		return info.BestName(), info.Length
	}
	want := selectedResourcePath(r)
	var best string
	var bestSize int64
	for _, f := range info.UpvertedFiles() {
		if want != "" && filepath.Base(filepath.Join(f.Path...)) == want {
			return filepath.Join(f.Path...), f.Length
		}
		if f.Length > bestSize {
			bestSize = f.Length
			best = filepath.Join(f.Path...)
		}
	}
	return best, bestSize
}

// pickFile chooses the *torrent.File to download/read from the live torrent.
func pickFile(tor *torrent.Torrent, r *core.Resource) *torrent.File {
	files := tor.Files()
	if len(files) == 0 {
		return nil
	}
	if len(files) == 1 {
		return files[0]
	}
	want := selectedResourcePath(r)
	var best *torrent.File
	var bestSize int64
	for _, f := range files {
		if filepath.Base(f.DisplayPath()) == want {
			return f
		}
		if f.Length() > bestSize {
			bestSize = f.Length()
			best = f
		}
	}
	return best
}

func selectedResourcePath(r *core.Resource) string {
	for _, f := range r.Files {
		if f.Selected {
			return f.Path
		}
	}
	if len(r.Files) > 0 {
		return r.Files[0].Path
	}
	return ""
}

// honestPeerID returns a 20-byte peer ID that honestly identifies this client
// (BT-14). The "-UD0000-" prefix is the legacy Universal Downloader identifier
// retained for wire compatibility and now marks GoBitMule; the trailing 12
// chars are hex of 6 random bytes, keeping the id 20 bytes long.
func honestPeerID() string {
	b := make([]byte, 20)
	copy(b, "-UD0000-")
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	hex.Encode(b[8:20], rnd[:])
	return string(b)
}

// infoHashFromHex decodes a 40-char hex SHA-1 infohash into metainfo.Hash without
// panicking on malformed input (metainfo.NewHashFromHex does). Resolvers already
// guarantee a valid value, but a hand-crafted Resource must not crash the daemon.
func infoHashFromHex(s string) (metainfo.Hash, error) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 20 {
		return metainfo.Hash{}, core.Err(core.E_INVALID_INPUT,
			"invalid infohash %q: must be 40 hex digits", s)
	}
	var h metainfo.Hash
	copy(h[:], b)
	return h, nil
}

// readWithBudget fills dst entirely, charging every byte to the single global
// Limiter (if any). Mirrors the HTTP transport's budget accounting.
func readWithBudget(ctx context.Context, src io.Reader, dst []byte, b core.Budget) error {
	const block = 32 << 10
	for off := 0; off < len(dst); {
		n := len(dst) - off
		if n > block {
			n = block
		}
		if b != nil {
			if err := b.Consume(ctx, n); err != nil {
				return err
			}
		}
		got, err := io.ReadFull(src, dst[off:off+n])
		off += got
		if err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return core.Err(core.E_TRANSIENT_NETWORK,
					"torrent read truncated at %d/%d bytes", off, len(dst))
			}
			return core.Err(core.E_TRANSIENT_NETWORK, "torrent read error: %v", err)
		}
	}
	return nil
}
