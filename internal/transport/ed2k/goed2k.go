package ed2ktransport

// Production eD2k engine adapter (WBS 16 / ADR-0030 / docs/25 §3).
//
// It drives the forked goed2k engine (internal/ed2k) with the same reader
// adapter pattern BitTorrent uses: the engine downloads into a controlled
// output dir, then Run reads the COMPLETE file back through a seekable reader
// and charges every byte to ud's single Budget. The engine's own rate limiter
// and AutoSave persistence are disabled so ud stays the unique rate/state
// authority (ADR-0002).
//
// Network I/O only happens when Open is called; construction, Probe and the
// engine factory seam are offline, so CI never touches the real eD2k network.

import (
	"context"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/asdfgh129/gobitmule/internal/core"
	goed2k "github.com/asdfgh129/gobitmule/internal/ed2k"
	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

// transferHandle is the narrow view of a completed transfer the adapter needs.
// goed2k.TransferHandle satisfies it natively; tests supply a fake with a
// temp-file reader so CI stays offline.
type transferHandle interface {
	IsFinished() bool
	GetFile() *os.File
}

// statusHandle is implemented by the real goed2k.TransferHandle. Keeping it
// optional lets offline fakes that only care about file/is-finished stay tiny.
type statusHandle interface {
	GetStatus() goed2k.TransferStatus
}

// pauseHandle is the optional pause/Resume view of a real engine handle. Fake
// handles in offline tests implement only transferHandle, so this stays a
// separate capability check rather than widening transferHandle.
type pauseHandle interface {
	IsPaused() bool
	Resume()
}

// reportEngineProgress samples the engine's byte counter and forwards it. It
// returns the sampled value so callers can log changes without a second call.
//
// The sample is TotalReceived (committed bytes plus the partially received
// block), not TotalDone. A 190 KiB block only commits every few seconds — tens
// of seconds on a slow swarm — so sampling TotalDone makes the counter advance
// once per block and the Web console's speed alternate between one spike and
// zero. TotalReceived moves on every SendingPart fragment, which is the same
// granularity eMule shows as 已下载.
func reportEngineProgress(report func(int64), h transferHandle) (int64, bool) {
	if h == nil {
		return 0, false
	}
	sh, ok := h.(statusHandle)
	if !ok {
		return 0, false
	}
	status := sh.GetStatus()
	done := status.TotalReceived
	if done < status.TotalDone {
		// Defensive: a resume load can briefly report committed bytes before the
		// inflight counters are rebuilt.
		done = status.TotalDone
	}
	if report != nil {
		report(done)
	}
	return done, true
}

// reportEngineUpload samples the engine's served-to-peers byte counter. It is
// separate from the download counter on purpose: a task can upload while its
// download is stalled, and conflating the two hid that entirely.
func reportEngineUpload(upload func(int64), h transferHandle) (int64, bool) {
	if upload == nil || h == nil {
		return 0, false
	}
	sh, ok := h.(statusHandle)
	if !ok {
		return 0, false
	}
	served := sh.GetStatus().Upload
	if served < 0 {
		served = 0
	}
	upload(served)
	return served, true
}

// statefulEngine is implemented by the real goed2k engine. The engine owns the
// .part file and writes blocks itself, so only it can tell a later run which
// pieces are already on disk. Without this the adapter restarts every transfer
// from byte 0 after a daemon restart, and the console's progress goes backwards.
// Kept optional so offline fakes stay tiny.
type statefulEngine interface {
	SetStatePath(path string)
	LoadState(path string) error
}

// engine is the narrow surface Goed2kDownloader needs from the forked client.
type engine interface {
	Start() error
	LoadDHTNodesDat(path ...string) error
	ConnectServerMet(path string) error
	AddLink(linkValue, outputDir string, initialPeers []string) (transferHandle, string, error)
	Wait() error
	Stop() error
	// RemoveTransfer cancels ONE transfer without tearing down the shared
	// engine. Production calls it on task cancel/completion; offline fakes
	// implement it as a no-op so the zero-network tests stay tiny.
	RemoveTransfer(hashHex string) error
}

// realEngine wraps *goed2k.Client to satisfy engine.
type realEngine struct{ c *goed2k.Client }

func (e *realEngine) Start() error                      { return e.c.Start() }
func (e *realEngine) LoadDHTNodesDat(p ...string) error { return e.c.LoadDHTNodesDat(p...) }
func (e *realEngine) ConnectServerMet(p string) error   { return e.c.ConnectServerMet(p) }
func (e *realEngine) Wait() error                       { return e.c.Wait() }
func (e *realEngine) Stop() error {
	defer goed2k.UnregisterActiveClient(e.c)
	return e.c.Stop()
}
func (e *realEngine) AddLink(link, out string, initialPeers []string) (transferHandle, string, error) {
	h, path, err := e.c.AddLinkWithSources(link, out, initialPeers)
	return h, path, err // goed2k.TransferHandle satisfies transferHandle
}
func (e *realEngine) RemoveTransfer(hashHex string) error {
	hash, err := protocol.HashFromString(hashHex)
	if err != nil {
		return err
	}
	return e.c.RemoveTransfer(hash, false)
}
func (e *realEngine) SetStatePath(path string)    { e.c.SetStatePath(path) }
func (e *realEngine) LoadState(path string) error { return e.c.LoadState(path) }

// engineFactory builds an engine per Downloader Open. Production returns a
// configured *realEngine; tests inject a fake factory (zero network).
type engineFactory func() (engine, error)

// Goed2kConfig carries the engine settings needed to join the eD2k network.
// KAD nodes.dat / server.met are explicit (ADR-0030 / ED-02); ListenPort/UDPPort
// mirror the lab peer ports (209 eMule uses 31969 / 41296).
type Goed2kConfig struct {
	ListenPort int
	UDPPort    int // eMule GetUDPPort: peer UDP + KAD
	// ServerUDPPort mirrors eMule's separate ServerUDPPort: 0 = random,
	// -1 = disabled. It is deliberately not the same as UDPPort.
	ServerUDPPort   int
	OutputDir       string       // controlled dir for completed files
	NodesDat        string       // optional KAD bootstrap file
	ServerMet       string       // optional eD2k server list
	DisableRate     bool         // zero the engine's own upload limiter (ADR-0002)
	DisableAutoSave bool         // zero AutoSaveInterval (ADR-0002)
	Obfuscation     bool         // accept eMule basic obfuscation on incoming peers (ED-05)
	SecureIdent     bool         // #5: RSA challenge; without it peers refuse to grant upload credit
	EnableUPnP      bool         // #15: map the eD2k TCP/UDP listen ports on the gateway
	IPFilterPath    string       // #10: ipfilter.dat-style peer block list
	IPFilterLevel   int          // #10: blocked range level threshold (0..255)
	SpamFilterPath  string       // #11: search spam keyword file
	Logger          *slog.Logger // optional: route engine logx into the daemon log
	// StateDir holds one engine resume file per transfer hash. It carries the
	// piece bitmap of what the engine already wrote to the .part file, which is
	// the only thing that survives a restart; ud keeps owning task state and
	// chunk accounting. Empty disables resume (every run starts from byte 0).
	StateDir string
	// Enabled is consulted at open time, not at registry construction. The
	// daemon registers this transport unconditionally so a runtime
	// ed2k.enabled toggle cannot leave recovered tasks with no transport;
	// nil means enabled (offline tests rely on that default).
	Enabled func() bool
}

// Goed2kDownloader implements Downloader by driving the forked goed2k engine.
//
// ONE engine per daemon process (production). Every eD2k task used to build
// its own Client, so each one tried to bind TCP 54662 / UDP 54672: the first
// won, every later task fell back to an ephemeral port, and the router rule
// for the configured UDP port saw zero packets. A single long-lived Client
// binds the ports exactly once and holds every transfer in one Session, which
// also fixes inbound peer routing (one listener, one hash->transfer map).
// Task cancel/finish therefore removes only that transfer; the engine stops
// when the daemon closes the transport registry.
//
// The injected-factory seam keeps one engine per Open for offline tests: they
// assert per-task Stop semantics and never touch a real socket.
type Goed2kDownloader struct {
	cfg     Goed2kConfig
	factory engineFactory
	shared  bool

	mu     sync.Mutex
	engine engine

	// Shared mode has ONE aggregate resume file for every transfer. Two task
	// starts must not read-modify-write it concurrently, or the second pass
	// overwrites the first task's recovered bitmap.
	resumeMu sync.Mutex
}

// NewGoed2kDownloader builds the production Downloader with a shared engine.
func NewGoed2kDownloader(cfg Goed2kConfig) *Goed2kDownloader {
	return &Goed2kDownloader{cfg: cfg, factory: defaultEngineFactory(cfg), shared: true}
}

// newGoed2kDownloaderWithFactory is the offline test seam.
func newGoed2kDownloaderWithFactory(cfg Goed2kConfig, f engineFactory) *Goed2kDownloader {
	return &Goed2kDownloader{cfg: cfg, factory: f}
}

// Close tears down the shared engine at daemon shutdown. It is intentionally
// NOT part of the Downloader interface: only the production owner calls it.
func (d *Goed2kDownloader) Close() error {
	if d == nil || !d.shared {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.engine == nil {
		return nil
	}
	eng := d.engine
	d.engine = nil
	return eng.Stop()
}

// acquireEngine returns the shared engine (production) or a fresh one (tests).
// The returned release function cancels only the caller's transfer when the
// engine is shared; injected engines keep their old Stop-on-exit semantics.
func (d *Goed2kDownloader) acquireEngine(ctx context.Context) (engine, func(hashHex string), error) {
	if !d.shared {
		eng, err := d.factory()
		if err != nil {
			return nil, nil, err
		}
		return eng, func(string) { _ = eng.Stop() }, nil
	}
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	default:
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.engine == nil {
		eng, err := d.factory()
		if err != nil {
			return nil, nil, err
		}
		if err := d.prepareEngine(eng); err != nil {
			_ = eng.Stop()
			return nil, nil, err
		}
		d.engine = eng
		if d.cfg.Logger != nil {
			d.cfg.Logger.Info("ed2k shared engine started", "tcpPort", d.cfg.ListenPort, "udpPort", d.cfg.UDPPort)
		}
	}
	eng := d.engine
	return eng, func(hashHex string) { _ = eng.RemoveTransfer(hashHex) }, nil
}

// prepareEngine loads the bootstrap files and starts the engine's single
// listener. shared mode calls it exactly once, when the engine is created.
func (d *Goed2kDownloader) prepareEngine(eng engine) error {
	if d.cfg.NodesDat != "" {
		if err := eng.LoadDHTNodesDat(d.cfg.NodesDat); err != nil {
			return core.Err(core.E_TRANSIENT_NETWORK, "KAD nodes.dat load failed: %v", err)
		}
	}
	if d.cfg.ServerMet != "" {
		if err := eng.ConnectServerMet(d.cfg.ServerMet); err != nil {
			return core.Err(core.E_TRANSIENT_NETWORK, "server.met connect failed: %v", err)
		}
	}
	if err := eng.Start(); err != nil {
		return core.Err(core.E_TRANSIENT_NETWORK, "goed2k start failed: %v", err)
	}
	return nil
}

// restoreUserIdentity gives the engine back the user hash it used last run,
// before it can reach a server.
//
// Every state file in StateDir carries the same identity, so reading any one of
// them is enough; transfers themselves are recovered by the scheduler, not by
// this path. Without this the engine generates a fresh hash at construction and
// logs in with it, so the very first login of every process is an unknown
// client: the server registers a stranger and every peer's upload queue treats
// us as someone with no credit.
func restoreUserIdentity(c *goed2k.Client, cfg Goed2kConfig) {
	if c == nil || cfg.StateDir == "" {
		return
	}
	paths, err := resumeStateFiles(cfg)
	if err != nil || len(paths) == 0 {
		return
	}
	for _, path := range paths {
		hash, err := goed2k.ReadUserHashFromStateFile(path)
		if err != nil || hash.Equal(protocol.Invalid) {
			continue
		}
		if err := c.SetUserHash(hash); err != nil {
			continue
		}
		if cfg.Logger != nil {
			cfg.Logger.Debug("ed2k identity restored", "userHash", hash.String(), "from", filepath.Base(path))
		}
		return
	}
}

// resumeStatePath is the state file an engine stores its transfer bitmaps in.
// Shared mode uses ONE aggregate file: the engine's autosave writes its whole
// transfer set to the stateStore path, so per-task files would overwrite each
// other and lose every task's progress except the last one. The injected
// factory path (offline tests) keeps the historical per-hash files.
func resumeStatePath(cfg Goed2kConfig, hashHex string) string {
	if cfg.StateDir == "" {
		return ""
	}
	if hashHex == "" {
		return filepath.Join(cfg.StateDir, "engine-state.json")
	}
	return filepath.Join(cfg.StateDir, strings.ToLower(hashHex)+".json")
}

// resumeStateFiles lists readable state files, covering both the legacy
// per-hash layout and the shared aggregate layout.
func resumeStateFiles(cfg Goed2kConfig) ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(cfg.StateDir, "*.json"))
	if err != nil {
		return nil, err
	}
	aggregate := resumeStatePath(cfg, "")
	ordered := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == aggregate {
			ordered = append([]string{p}, ordered...)
		} else {
			ordered = append(ordered, p)
		}
	}
	return ordered, nil
}

// dropStaleTransferResume drops ONE hash's resume record when the bitmap no
// longer describes the file at the current output path. Everything else in
// the state file (user hash, secure-ident key, credits, other transfers) is
// preserved — only the unusable bitmap is removed, so the engine starts this
// transfer from zero instead of claiming it is complete over an empty file.
func dropStaleTransferResume(statePath, hashHex, wantPath string, size int64, logger *slog.Logger) {
	store := goed2k.NewFileClientStateStore(statePath)
	state, err := store.Load()
	if err != nil {
		return
	}
	hash, err := protocol.HashFromString(hashHex)
	if err != nil {
		return
	}
	statPath := normalizeResumePath(wantPath)
	info, statErr := os.Stat(statPath)
	missing := statErr != nil
	var onDisk int64
	if !missing {
		onDisk = info.Size()
	}
	kept := make([]goed2k.ClientTransferState, 0, len(state.Transfers))
	dropped := false
	for _, tr := range state.Transfers {
		if tr.Hash.Equal(hash) {
			pathMatches := strings.EqualFold(normalizeResumePath(tr.TargetPath), statPath)
			claimsComplete := resumePiecesAllSet(tr.ResumeData)
			if !pathMatches || missing || (claimsComplete && size > 0 && onDisk != size) {
				dropped = true
				continue
			}
		}
		kept = append(kept, tr)
	}
	if !dropped {
		return
	}
	state.Transfers = kept
	if err := store.Save(state); err != nil {
		if logger != nil {
			logger.Warn("ed2k stale resume cleanup failed", "path", statePath, "error", err)
		}
		return
	}
	if logger != nil {
		logger.Warn("ed2k stale resume dropped; transfer restarts from zero",
			"hash", hashHex, "target", wantPath, "statPath", statPath, "fileMissing", missing)
	}
}

// normalizeResumePath makes the stale-resume path check robust against the
// two spellings the same eD2k file name can have: the escaped form carried in
// the ed2k:// link and the decoded form the engine actually writes to disk.
func normalizeResumePath(path string) string {
	clean := filepath.Clean(path)
	if decoded, err := url.QueryUnescape(clean); err == nil {
		clean = filepath.Clean(decoded)
	}
	return clean
}

func resumePiecesAllSet(rd *protocol.TransferResumeData) bool {
	if rd == nil {
		return false
	}
	bits := rd.Pieces.Bits()
	if len(bits) == 0 {
		return false
	}
	for _, have := range bits {
		if !have {
			return false
		}
	}
	return true
}

// defaultEngineFactory constructs a freshly configured goed2k Client.
// DisableRate/DisableAutoSave default true in NewGoed2kConfig semantics below;
// the zero value here also means "disable" so ud stays the single authority.
func defaultEngineFactory(cfg Goed2kConfig) engineFactory {
	return func() (engine, error) {
		st := goed2k.NewSettings()
		if cfg.ListenPort > 0 {
			st.ListenPort = cfg.ListenPort
		}
		if cfg.UDPPort > 0 {
			st.UDPPort = cfg.UDPPort
		}
		st.ServerUDPPort = cfg.ServerUDPPort // 0 = random, -1 = disabled
		st.EnableDHT = cfg.NodesDat != ""
		st.EnableObfuscation = cfg.Obfuscation // ED-05: opt-in via config.ED2K.Obfuscation
		st.SecureIdent = cfg.SecureIdent       // #5: opt-in via config.ED2K.SecureIdent; peers need this to trust our credit
		st.EnableUPnP = cfg.EnableUPnP         // #15: opt-in via config.ED2K.EnableUPnP
		st.IPFilterPath = cfg.IPFilterPath     // #10: peer block list
		st.IPFilterLevel = cfg.IPFilterLevel   // #10: 0..255, default 127
		st.SpamFilterPath = cfg.SpamFilterPath // #11: search spam keywords
		st.Logger = cfg.Logger                 // surface source discovery / KAD failures
		st.MaxUploadRateKB = 0                 // ud is the unique rate authority (ADR-0002)
		c := goed2k.NewClient(st)
		restoreUserIdentity(c, cfg)
		// AutoSave is the engine's periodic state write. It stays off unless the
		// adapter owns a resume dir: ud must not get a second task-state writer
		// (ADR-0002), but the piece bitmap of the .part file exists nowhere else,
		// so a resumable run has to persist it. 10s bounds the loss to one window.
		if cfg.StateDir != "" {
			c.SetAutoSaveInterval(10 * time.Second)
		} else {
			c.SetAutoSaveInterval(0)
		}
		goed2k.RegisterActiveClient(c)
		return &realEngine{c: c}, nil
	}
}

// Open drives the engine to completion and returns a seekable reader over the
// completed file. It is the only method that touches the network.
func (d *Goed2kDownloader) Open(ctx context.Context, r *core.Resource) (io.ReadSeekCloser, int64, error) {
	return d.open(ctx, r, nil, nil)
}

// OpenWithProgress is Open plus a periodic engine byte counter. The eD2k
// engine writes into its own piece manager before the reader adapter can copy
// chunks, so without this hook the REST task would stay at bytesDone=0 until
// the whole transfer finished.
func (d *Goed2kDownloader) OpenWithProgress(ctx context.Context, r *core.Resource,
	report func(done int64)) (io.ReadSeekCloser, int64, error) {
	return d.open(ctx, r, report, nil)
}

// OpenWithProgressAndUpload adds the engine's upload counter. eD2k serves the
// parts it already holds while it downloads, so a task can be uploading long
// before it is finished; reporting it is what makes the console's upload column
// and the queue-priority story visible.
func (d *Goed2kDownloader) OpenWithProgressAndUpload(ctx context.Context, r *core.Resource,
	report func(done int64), upload func(uploaded int64)) (io.ReadSeekCloser, int64, error) {
	return d.open(ctx, r, report, upload)
}

func (d *Goed2kDownloader) open(ctx context.Context, r *core.Resource,
	report func(done int64), upload func(uploaded int64)) (io.ReadSeekCloser, int64, error) {
	if d == nil || d.factory == nil {
		return nil, 0, core.Err(core.E_CAPABILITY_UNAVAILABLE, "goed2k engine factory is not configured")
	}
	if d.cfg.Enabled != nil && !d.cfg.Enabled() {
		return nil, 0, core.Err(core.E_CAPABILITY_UNAVAILABLE, "eD2k is disabled in settings")
	}
	if d.cfg.OutputDir == "" {
		return nil, 0, core.Err(core.E_CAPABILITY_UNAVAILABLE, "goed2k output directory is not configured")
	}
	size, name, err := primaryFile(r)
	if err != nil {
		return nil, 0, err
	}
	// Resource file names come from the ed2k link and may still be URL-escaped
	// (e.g. "Blacked%20...mp4"). The engine unescapes the link name before it
	// writes the part file, so normalize here too: otherwise the stale-resume
	// check below stats the encoded name, declares the decoded file missing and
	// throws away a perfectly good bitmap.
	if decoded, uerr := url.QueryUnescape(name); uerr == nil {
		name = decoded
	}
	if len(r.Identity.ED2KFileHash) != 32 {
		return nil, 0, core.Err(core.E_INVALID_INPUT, "ed2k resource has no valid MD4 file hash")
	}
	link := buildFileLink(name, size, r.Identity.ED2KFileHash)

	eng, release, err := d.acquireEngine(ctx)
	if err != nil {
		return nil, 0, core.Err(core.E_TRANSIENT_NETWORK, "goed2k engine init failed: %v", err)
	}
	hashHex := strings.ToLower(r.Identity.ED2KFileHash)
	// Bootstrap files and Start belong to the ENGINE, not to a task. Replaying
	// them for every task on a shared Client would reconnect to server.met and
	// re-read nodes.dat once per download. The injected-factory tests keep the
	// original per-Open path because each Open gets a fresh engine there.
	if !d.shared {
		if err := d.prepareEngine(eng); err != nil {
			release(hashHex)
			return nil, 0, err
		}
	}
	// Restore the engine's own progress before registering the link. The resume
	// file only carries the piece bitmap of this transfer; the task state and
	// the chunk ledger stay in ud (ADR-0002). Loading before AddLink makes
	// AddLink return the already-restored transfer instead of a fresh one.
	if d.cfg.StateDir != "" {
		if se, ok := eng.(statefulEngine); ok {
			fileHash, herr := protocol.HashFromString(r.Identity.ED2KFileHash)
			statePath := resumeStatePath(d.cfg, hashHex)
			if d.shared {
				statePath = resumeStatePath(d.cfg, "")
			}
			partPath := filepath.Join(d.cfg.OutputDir, name)
			// Serialize the whole read-modify-write of the shared resume file.
			// Scheduler starts tasks concurrently; without this the second
			// task's self-heal can overwrite the first one's recovered bitmap.
			d.resumeMu.Lock()
			// A piece bitmap is only meaningful for the file it was written
			// into. A task recreated with another output dir (or after the
			// file was removed) would "resume" as complete against an empty
			// file and fail with "ed2k read truncated at 0".
			dropStaleTransferResume(statePath, r.Identity.ED2KFileHash, partPath, size, d.cfg.Logger)
			// Self-heal: if a bug/crash left the resume bitmap empty while the .part
			// file still holds downloaded bytes, rebuild the index from the data
			// BEFORE LoadState reads it. A healthy bitmap is left untouched, so a
			// normal launch never pays a disk scan. The link's full size and hash
			// make rebuild possible even when the whole transfer record was lost.
			if missing, merr := ResumeBitmapMissing(statePath, partPath, fileHash); merr != nil {
				if d.cfg.Logger != nil {
					d.cfg.Logger.Warn("ed2k resume bitmap check failed", "path", statePath, "error", merr)
				}
			} else if missing && herr == nil {
				if repaired, rerr := RebuildResumeFromDisk(statePath, partPath, size,
					fileHash, true, d.cfg.Logger); rerr != nil {
					if d.cfg.Logger != nil {
						d.cfg.Logger.Warn("ed2k resume self-heal failed; starting from zero",
							"path", statePath, "error", rerr)
					}
				} else if d.cfg.Logger != nil && repaired.Changed {
					d.cfg.Logger.Info("ed2k resume self-healed from disk",
						"file", name, "pieces", repaired.Matched, "bytes", repaired.BytesRecovered)
				}
			}
			se.SetStatePath(statePath)
			if lerr := se.LoadState(""); lerr != nil && d.cfg.Logger != nil {
				d.cfg.Logger.Warn("ed2k resume state load failed; starting from zero",
					"path", statePath, "error", lerr)
			}
			d.resumeMu.Unlock()
		}
	}
	// Search results embed their observed peers in the link; the resolver
	// preserved them on the Resource. Hand them to the engine before its own
	// source query so the first bytes do not depend on server/KAD round trips.
	handle, _, err := eng.AddLink(link, d.cfg.OutputDir, r.Identity.ED2KSources)
	if err != nil {
		release(hashHex)
		return nil, 0, core.Err(core.E_TRANSIENT_NETWORK, "goed2k AddLink failed: %v", err)
	}
	// A resumed engine state may persist pause=true from a previous session
	// (the engine autosaves its transfer state every 10s). Reaching open() means
	// ud's scheduler has dispatched this task as active, so a paused engine
	// transfer is a stale snapshot, not a user intent: its connection pump stays
	// stopped while the task shows Running and never resumes. Clear it here so
	// the transfer starts pulling sources again.
	if ph, ok := handle.(pauseHandle); ok && ph.IsPaused() {
		ph.Resume()
		if d.cfg.Logger != nil {
			d.cfg.Logger.Info("ed2k resumed transfer was paused in engine state; unpaused",
				"file", name)
		}
	}

	lastProgress, _ := reportEngineProgress(report, handle)
	lastUploaded, _ := reportEngineUpload(upload, handle)
	// Say out loud where the transfer starts. Without this line a resume and a
	// from-scratch run look identical in the log, which is exactly the ambiguity
	// that made "progress went backwards" hard to pin down.
	if d.cfg.Logger != nil {
		d.cfg.Logger.Info("ed2k transfer started", "file", name,
			"resumedBytes", lastProgress, "size", size)
	}
	// Log the first sample even when it is 0: that line distinguishes "engine
	// started, no bytes yet" from "engine never reached the sampling loop" when
	// a task looks stuck at 0 bytes.
	logged := false

	// Shared engine: Wait() means "ALL transfers finished", which would never
	// fire while any other task is still running. Poll this transfer's handle
	// instead. The injected-factory path keeps the original Wait() semantics.
	var waitErr <-chan error
	if !d.shared {
		ch := make(chan error, 1)
		waitErr = ch
		go func() { ch <- eng.Wait() }()
	}

	// Sample the engine while it runs: this byte counter is the only progress
	// signal available before the whole file completes, so it feeds both the
	// scheduler overlay (report) and the debug log (change-only, 1s cadence).
	var tickCh <-chan time.Time
	if d.shared || report != nil || upload != nil || d.cfg.Logger != nil {
		interval := time.Second
		if d.shared {
			interval = 250 * time.Millisecond // completion polling on the shared engine
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		tickCh = ticker.C
	}
waitLoop:
	for {
		select {
		case <-ctx.Done():
			release(hashHex)
			return nil, 0, ctx.Err()
		case err := <-waitErr:
			if err != nil {
				release(hashHex)
				return nil, 0, core.Err(core.E_TRANSIENT_NETWORK, "goed2k wait failed: %v", err)
			}
			break waitLoop
		case <-tickCh:
			if served, ok := reportEngineUpload(upload, handle); ok && served != lastUploaded {
				lastUploaded = served
				if d.cfg.Logger != nil {
					d.cfg.Logger.Debug("ed2k engine upload", "bytesUploaded", served)
				}
			}
			done, ok := reportEngineProgress(report, handle)
			if ok && (!logged || done != lastProgress) {
				logged, lastProgress = true, done
				if d.cfg.Logger != nil {
					d.cfg.Logger.Debug("ed2k engine progress", "bytesDone", done)
				}
			}
			if d.shared && handle.IsFinished() {
				break waitLoop
			}
		}
	}
	reportEngineProgress(report, handle)
	reportEngineUpload(upload, handle)

	if !handle.IsFinished() {
		release(hashHex)
		return nil, 0, core.Err(core.E_TRANSIENT_NETWORK, "goed2k transfer not finished after Wait")
	}
	f := handle.GetFile()
	if f == nil {
		release(hashHex)
		return nil, 0, core.Err(core.E_TRANSIENT_NETWORK, "goed2k completed file has no reader")
	}
	// The completed file stays on disk; reopen by path so the reader is
	// independent of the engine handle's own *os.File lifecycle.
	path := f.Name()
	release(hashHex)
	rf, err := os.Open(path)
	if err != nil {
		return nil, 0, core.Err(core.E_TRANSIENT_NETWORK, "reopen completed eD2k file failed: %v", err)
	}
	return rf, size, nil
}

// buildFileLink assembles a canonical ed2k://|file|name|size|hash|/ link from
// the frozen Resource fields. QueryEscape protects the name delimiter.
func buildFileLink(name string, size int64, md4hex string) string {
	return "ed2k://|file|" + url.QueryEscape(strings.TrimSpace(name)) +
		"|" + strconv.FormatInt(size, 10) + "|" + strings.ToLower(md4hex) + "|/"
}

var _ Downloader = (*Goed2kDownloader)(nil)
