package goed2k

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/asdfgh129/gobitmule/internal/ed2k/disk"
	"github.com/asdfgh129/gobitmule/internal/ed2k/internal/logx"
	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
	kadproto "github.com/asdfgh129/gobitmule/internal/ed2k/protocol/kad"
	serverproto "github.com/asdfgh129/gobitmule/internal/ed2k/protocol/server"
)

var ErrClientStopped = errors.New("client stopped")

var remoteResourceHTTPClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("stopped after %d redirects", len(via))
		}
		return nil
	},
}

type Client struct {
	session           *Session
	tickInterval      time.Duration
	statusInterval    time.Duration
	autoSaveTick      time.Duration
	stopCh            chan struct{}
	doneCh            chan struct{}
	startOnce         sync.Once
	closeOnce         sync.Once
	started           bool
	serverAddr        string
	stateStore        ClientStateStore
	listenersMu       sync.Mutex
	listeners         map[int]chan ClientStatusEvent
	nextListenerID    int
	progressMu        sync.Mutex
	progressListeners map[int]chan TransferProgressEvent
	nextProgressID    int
	lastProgress      map[protocol.Hash]TransferProgressSnapshot
}

func NewClient(settings Settings) *Client {
	if settings.Logger != nil {
		logx.SetLogger(settings.Logger)
	}
	client := &Client{
		session:        NewSession(settings),
		tickInterval:   100 * time.Millisecond,
		statusInterval: time.Second,
		autoSaveTick:   5 * time.Second,
		stopCh:         make(chan struct{}),
		doneCh:         make(chan struct{}),
	}
	// #10 / #11: the peer block list and the search spam keywords are plain
	// files; load them at construction so the first dial and the first search
	// already honour them. A missing file is not fatal.
	if settings.IPFilterPath != "" {
		if n, err := client.session.LoadIPFilter(settings.IPFilterPath); err != nil {
			logx.Debug("load ipfilter failed", "path", settings.IPFilterPath, "err", err)
		} else {
			client.session.IPFilter().SetLevel(settings.IPFilterLevel)
			logx.Debug("ipfilter loaded", "path", settings.IPFilterPath, "ranges", n, "level", settings.IPFilterLevel)
		}
	}
	if settings.SpamFilterPath != "" {
		if n, err := client.session.LoadSearchFilterWords(settings.SpamFilterPath); err != nil {
			logx.Debug("load spam filter failed", "path", settings.SpamFilterPath, "err", err)
		} else {
			logx.Debug("spam filter words loaded", "path", settings.SpamFilterPath, "words", n)
		}
	}
	return client
}

func (c *Client) Session() *Session {
	return c.session
}

func (c *Client) SetDHTTracker(tracker *DHTTracker) {
	c.session.SetDHTTracker(tracker)
}

func (c *Client) GetDHTTracker() *DHTTracker {
	return c.session.GetDHTTracker()
}

func (c *Client) EnableDHT() *DHTTracker {
	if tracker := c.GetDHTTracker(); tracker != nil {
		return tracker
	}
	timeout := time.Duration(c.session.settings.DHTSearchTimeout) * time.Second
	tracker := NewDHTTracker(c.session.settings.UDPPort, timeout)
	c.SetDHTTracker(tracker)
	return tracker
}

func (c *Client) LoadDHTNodesDat(path ...string) error {
	if len(path) == 0 {
		return errors.New("nodes.dat path is empty")
	}
	var errs []error
	loaded := false
	for _, source := range path {
		for _, part := range strings.Split(source, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			nodes, err := c.loadDHTNodesDat(part)
			if err != nil {
				logx.Debug("load nodes.dat failed", "source", part, "err", err)
				errs = append(errs, fmt.Errorf("%s: %w", part, err))
				continue
			}
			if err := c.EnableDHT().ApplyNodesDat(nodes); err != nil {
				logx.Debug("apply nodes.dat failed", "source", part, "err", err)
				errs = append(errs, fmt.Errorf("%s: %w", part, err))
				continue
			}
			logx.Debug("nodes.dat loaded", "source", part, "entries", len(nodes.Contacts))
			loaded = true
		}
	}
	if loaded {
		return nil
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return errors.New("nodes.dat path is empty")
}

func (c *Client) AddDHTBootstrapNodes(nodes ...string) error {
	tracker := c.EnableDHT()
	for _, item := range nodes {
		for _, part := range strings.Split(item, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			addr, err := net.ResolveUDPAddr("udp", part)
			if err != nil {
				return err
			}
			tracker.AddNode(addr)
			tracker.ProbeNode(addr)
		}
	}
	return nil
}

// #6: friend list and chat API.
func (c *Client) AddFriend(friend Friend) bool         { return c.session.AddFriend(friend) }
func (c *Client) RemoveFriend(hash protocol.Hash) bool { return c.session.RemoveFriend(hash) }
func (c *Client) Friends() []Friend                    { return c.session.Friends() }
func (c *Client) SetChatMessageHandler(fn func(protocol.Hash, string)) {
	c.session.SetChatMessageHandler(fn)
}
func (c *Client) SendChatMessage(hash protocol.Hash, text string) bool {
	return c.session.SendChatMessage(hash, text)
}

// PreviewTransfer materialises the complete leading parts of a transfer so a
// local player can open it while the download continues (#8). dir may be empty
// to use the system temporary directory.
func (c *Client) PreviewTransfer(hash protocol.Hash, dir string) (PreviewInfo, error) {
	return c.session.CreatePreview(hash, dir)
}

// LoadIPFilter loads an eMule ipfilter.dat-style file (#10) and returns the
// number of ranges. Filtering applies to new outbound dials and incoming peers.
func (c *Client) LoadIPFilter(path string) (int, error) {
	return c.session.LoadIPFilter(path)
}

// IPFilterCount reports how many blocked ranges are active.
func (c *Client) IPFilterCount() int { return c.session.IPFilter().Count() }

// SetIPFilterLevel sets which range levels are blocked (0..255).
func (c *Client) SetIPFilterLevel(level int) { c.session.IPFilter().SetLevel(level) }

// LoadSearchSpamWords loads extra spam keywords for search result rating (#11).
func (c *Client) LoadSearchSpamWords(path string) (int, error) {
	return c.session.LoadSearchFilterWords(path)
}

// SetSearchSpamEnabled toggles dropping low rated search results.
func (c *Client) SetSearchSpamEnabled(enabled bool) {
	c.session.SearchFilter().SetEnabled(enabled)
}

// SetSearchSpamRating sets the minimum acceptable rating (0..5).
func (c *Client) SetSearchSpamRating(rating int) {
	c.session.SetSearchFilterRating(rating)
}

// AddCollection parses a .emulecollection file and enqueues every entry into
// outputDir (#9). Entries that fail to parse are skipped so one broken link
// does not abort the batch; the returned hashes are the ones that were added.
func (c *Client) AddCollection(path, outputDir string) ([]protocol.Hash, error) {
	collection, err := ParseCollectionFile(path)
	if err != nil {
		return nil, err
	}
	if outputDir == "" {
		outputDir = os.TempDir()
	}
	added := make([]protocol.Hash, 0, len(collection.Files))
	for _, file := range collection.Files {
		if _, _, err := c.AddLink(file.Link(), outputDir); err != nil {
			continue
		}
		added = append(added, file.Hash)
	}
	return added, nil
}

func (c *Client) PublishDHTSource(hash protocol.Hash, endpoint protocol.Endpoint, size int64) bool {
	return c.EnableDHT().PublishSource(hash, endpoint, size)
}

func (c *Client) PublishDHTKeyword(keywordHash protocol.Hash, entries ...kadproto.SearchEntry) bool {
	return c.EnableDHT().PublishKeyword(keywordHash, entries...)
}

func (c *Client) PublishDHTNotes(fileHash protocol.Hash, entries ...kadproto.SearchEntry) bool {
	return c.EnableDHT().PublishNotes(fileHash, entries...)
}

func (c *Client) SearchDHTKeywords(keywordHash protocol.Hash, cb func([]kadproto.SearchEntry)) bool {
	return c.EnableDHT().SearchKeywords(keywordHash, cb)
}

func (c *Client) StartSearch(params SearchParams) (SearchHandle, error) {
	return c.session.StartSearch(params)
}

func (c *Client) StopSearch() error {
	return c.session.StopSearch(0)
}

func (c *Client) SearchSnapshot() SearchSnapshot {
	return c.session.SearchSnapshot()
}

func (c *Client) SetDHTStoragePoint(address string) error {
	if strings.TrimSpace(address) == "" {
		c.EnableDHT().SetStoragePoint(nil)
		return nil
	}
	addr, err := net.ResolveUDPAddr("udp", address)
	if err != nil {
		return err
	}
	c.EnableDHT().SetStoragePoint(addr)
	return nil
}

func (c *Client) DHTStatus() DHTStatus {
	if tracker := c.GetDHTTracker(); tracker != nil {
		return tracker.Status()
	}
	return DHTStatus{}
}

func (c *Client) Start() error {
	var err error
	c.startOnce.Do(func() {
		if c.session.settings.EnableDHT && c.GetDHTTracker() == nil {
			c.EnableDHT()
		}
		err = c.session.Listen()
		if err != nil {
			return
		}
		if tracker := c.GetDHTTracker(); tracker != nil && c.session.settings.UDPPort > 0 {
			// eMule multiplexes peer UDP and KAD2 on CClientUDPSocket
			// (GetUDPPort) with one socket. Server UDP is a separate socket
			// on ServerUDPPort and must not carry KAD datagrams.
			if u := c.session.clientUDP; u != nil {
				if conn := u.Conn(); conn != nil && tracker.ListenPort() > 0 {
					if err := tracker.AttachUDPConn(conn); err != nil {
						debugPeerf("kad shared udp attach failed: %v", err)
					} else {
						u.SetKadHandler(tracker.HandleDatagram)
						debugPeerf("kad shares client udp port=%d", tracker.ListenPort())
					}
				}
			}
			if startErr := tracker.Start(); startErr != nil {
				err = startErr
				c.session.CloseListener()
				return
			}
			c.session.SyncDHTListenPort()
			if c.session.settings.EnableUPnP {
				c.session.RefreshUPnPMapping()
			}
		} else if c.GetDHTTracker() != nil {
			// eMule treats UDPPort=0 as "UDP disabled"; KAD cannot run without
			// CClientUDPSocket, so do not silently fall back to an ephemeral
			// port that peers would never be told about.
			debugPeerf("kad disabled: UDPPort=0")
		}
		c.started = true
		go c.loop()
		go c.statusLoop()
		c.emitStatusUpdate()
		c.emitTransferProgressUpdate(true)
	})
	return err
}

func (c *Client) Wait() error {
	if !c.started {
		return nil
	}
	ticker := time.NewTicker(c.tickInterval)
	defer ticker.Stop()
	for {
		handles := c.session.GetTransfers()
		if len(handles) == 0 {
			return nil
		}
		allFinished := true
		for _, handle := range handles {
			if !handle.IsFinished() {
				allFinished = false
				break
			}
		}
		if allFinished {
			return nil
		}
		select {
		case <-c.doneCh:
			return ErrClientStopped
		case <-ticker.C:
		}
	}
}

func (c *Client) Stop() error {
	var err error
	c.closeOnce.Do(func() {
		// Stop() is also the scheduler's cancel path. Abort every live
		// transfer BEFORE the session's listener/disk pump is torn down:
		// otherwise a block already requested can still land after the task
		// was cancelled, leaving a phantom progress sample behind (docs/27
		// §8.9 "core 与引擎取消语义不同步").
		for _, h := range c.session.GetTransfers() {
			if h.transfer != nil && !h.transfer.IsAborted() {
				_ = h.transfer.Abort(false)
			}
		}
		// snapshotState() deliberately drops aborted transfers that carry no
		// resumable bytes (a cancelled empty task must not resurrect), but
		// keeps aborted transfers that still hold a piece bitmap. Saving here
		// therefore preserves progress on Ctrl+C without reviving cancelled
		// downloads (docs/27 §14). The write must happen after Abort so a
		// transfer aborted in flight is reflected in the state.
		if c.stateStore != nil {
			err = c.SaveState("")
		}
		if c.started {
			close(c.stopCh)
			if tracker := c.GetDHTTracker(); tracker != nil {
				tracker.Close()
			}
			c.session.DisconnectFrom()
			c.session.CloseListener()
			select {
			case <-c.doneCh:
			case <-time.After(2 * time.Second):
			}
		} else {
			if tracker := c.GetDHTTracker(); tracker != nil {
				tracker.Close()
			}
			c.session.DisconnectFrom()
			c.session.CloseListener()
		}
	})
	return err
}

func (c *Client) Close() {
	_ = c.Stop()
}

func (c *Client) Connect(serverAddr string) error {
	logx.Debug("connect server", "server", serverAddr)
	c.serverAddr = serverAddr
	addr, err := net.ResolveTCPAddr("tcp", serverAddr)
	if err != nil {
		return err
	}
	return c.session.ConnectTo(serverAddr, addr)
}

func (c *Client) ConnectServers(serverAddrs ...string) error {
	normalized := make([]string, 0, len(serverAddrs))
	seen := make(map[string]struct{}, len(serverAddrs))
	for _, item := range serverAddrs {
		for _, part := range strings.Split(item, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if _, ok := seen[part]; ok {
				continue
			}
			seen[part] = struct{}{}
			normalized = append(normalized, part)
		}
	}
	if len(normalized) == 0 {
		return errors.New("no server address provided")
	}
	c.serverAddr = strings.Join(normalized, ",")
	// A server.met is a list of candidates, not a single endpoint. One reachable
	// server is enough for source discovery. Try them in order and return as
	// soon as one connects: waiting for all 40 entries means waiting for every
	// dead server's TCP timeout, which stalls search and download startup for
	// minutes. Surface the last error only when every candidate failed.
	var lastErr error
	for _, serverAddr := range normalized {
		addr, err := net.ResolveTCPAddr("tcp", serverAddr)
		if err != nil {
			lastErr = err
			continue
		}
		if err := c.session.ConnectTo(serverAddr, addr); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	return serverConnectFailure(lastErr)
}

// serverConnectFailure keeps the "no candidate reachable" branch testable
// without touching the network.
func serverConnectFailure(lastErr error) error {
	if lastErr != nil {
		return lastErr
	}
	return errors.New("no server address provided")
}

func (c *Client) LoadServerMet(path string) ([]serverproto.ServerMetEntry, error) {
	met, err := c.loadServerMet(path)
	if err != nil {
		return nil, err
	}
	logx.Debug("server.met loaded", "source", path, "servers", len(met.Servers))
	entries := make([]serverproto.ServerMetEntry, len(met.Servers))
	copy(entries, met.Servers)
	// Keep the UDP capability bits the file carries; they let the first search
	// or source request after startup pick the right datagram opcode.
	c.session.SeedServerCapabilities(entries)
	return entries, nil
}

func (c *Client) ConnectServerMet(path string) error {
	met, err := c.loadServerMet(path)
	if err != nil {
		return err
	}
	c.session.SeedServerCapabilities(met.Servers)
	return c.ConnectServers(met.Addresses()...)
}

func (c *Client) ConnectServerLink(linkValue string) error {
	link, err := ParseEMuleLink(linkValue)
	if err != nil {
		return err
	}
	switch link.Type {
	case LinkServer:
		return c.ConnectServers(net.JoinHostPort(link.StringValue, fmt.Sprintf("%d", link.NumberValue)))
	case LinkServers:
		return c.ConnectServerMet(link.StringValue)
	default:
		return errors.New("unsupported server link type")
	}
}

func (c *Client) SetAutoSaveInterval(interval time.Duration) {
	c.autoSaveTick = interval
}

func (c *Client) ServerAddress() string {
	return c.serverAddr
}

func (c *Client) ConnectSavedServer() error {
	if c.serverAddr == "" {
		return errors.New("saved server address is empty")
	}
	return c.ConnectServers(c.serverAddr)
}

func (c *Client) AddLink(linkValue, outputDir string) (TransferHandle, string, error) {
	return c.AddLinkWithSources(linkValue, outputDir, nil)
}

// AddLinkWithSources adds a transfer and seeds it with the peers observed by
// the search that produced the link. Normal downloads pass no hints and only
// get RequestSourcesNow; a search-originated task gets a direct head start so
// it does not have to wait for a server/KAD round trip before its first block.
func (c *Client) AddLinkWithSources(linkValue, outputDir string, initialPeers []string) (TransferHandle, string, error) {
	link, err := ParseEMuleLink(linkValue)
	if err != nil {
		return TransferHandle{}, "", err
	}
	if link.Type != LinkFile {
		return TransferHandle{}, "", errors.New("unsupported link type")
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return TransferHandle{}, "", err
	}
	targetPath := filepath.Join(outputDir, link.StringValue)
	handler := disk.NewDesktopFileHandler(targetPath)
	// #4: carry the AICH master hash from the link into the engine so a
	// corrupted piece can be recovered with per-block SHA-1 hashes.
	atp := NewAddTransferParamsFromHandler(link.Hash, CurrentTimeMillis(), link.NumberValue, handler, false)
	atp.AICHRoot = link.AICHRoot
	handle, err := c.session.AddTransferParams(atp)
	if err == nil {
		logx.Debug("transfer added", "file", link.StringValue, "hash", link.Hash.String(), "size", link.NumberValue, "path", targetPath)
		if handle.transfer != nil {
			requested := c.session.RequestSourcesNow(handle.transfer)
			seeded := seedTransferPeers(handle.transfer, initialPeers)
			logx.Debug("initial source discovery requested", "hash", link.Hash.String(),
				"requested", requested, "seeded", seeded)
		}
		_ = c.saveStateIfConfigured()
		c.emitStatusUpdate()
		c.emitTransferProgressUpdate(true)
	}
	return handle, targetPath, err
}

// seedTransferPeers injects the search-observed high-ID peers into a freshly
// added transfer. Hints are validated like any other network input: only
// IPv4:port pairs with a routable (non-LowID) client ID reach the peer policy.
// Bad hints are ignored so a stale search result cannot fail the download.
func seedTransferPeers(t *Transfer, peers []string) int {
	if t == nil || len(peers) == 0 {
		return 0
	}
	added, seen := 0, make(map[string]struct{}, len(peers))
	for _, raw := range peers {
		host, portText, err := net.SplitHostPort(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		port, err := strconv.Atoi(portText)
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		ip := net.ParseIP(host)
		if ip == nil || ip.To4() == nil {
			continue
		}
		// Endpoint.IP() stores the address little-endian for String(), while
		// IsLowID expects the eMule client ID (network byte order, big-endian).
		clientID := int32(binary.BigEndian.Uint32(ip.To4()))
		if IsLowID(clientID) {
			continue
		}
		ep, err := protocol.EndpointFromString(host, port)
		if err != nil || !ep.Defined() {
			continue
		}
		key := ep.String()
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if err := t.AddPeer(ep, int(PeerDHT)); err == nil {
			added++
		}
	}
	return added
}

func (c *Client) loadServerMet(source string) (*serverproto.ServerMet, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, errors.New("server.met source is empty")
	}
	if strings.HasPrefix(strings.ToLower(source), "ed2k://") {
		link, err := ParseEMuleLink(source)
		if err != nil {
			return nil, err
		}
		if link.Type != LinkServers {
			return nil, errors.New("ed2k link is not a serverlist link")
		}
		source = link.StringValue
	}

	parsedURL, err := url.Parse(source)
	if err == nil && parsedURL.Scheme != "" {
		switch parsedURL.Scheme {
		case "file":
			return serverproto.LoadServerMet(parsedURL.Path)
		case "http", "https":
			data, err := fetchRemoteResource(source)
			if err != nil {
				return nil, err
			}
			return serverproto.ParseServerMet(data)
		}
	}

	return serverproto.LoadServerMet(source)
}

func (c *Client) loadDHTNodesDat(source string) (*kadproto.NodesDat, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, errors.New("nodes.dat source is empty")
	}
	parsedURL, err := url.Parse(source)
	if err == nil && parsedURL.Scheme != "" {
		switch parsedURL.Scheme {
		case "file":
			return kadproto.LoadNodesDat(parsedURL.Path)
		case "http", "https":
			data, err := fetchRemoteResource(source)
			if err != nil {
				return nil, err
			}
			return kadproto.ParseNodesDat(data)
		}
	}
	return kadproto.LoadNodesDat(source)
}

func fetchRemoteResource(source string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, source, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "goed2k/1.0")
	resp, err := remoteResourceHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	logx.Debug("fetched remote resource", "source", source, "status", resp.StatusCode, "final_url", resp.Request.URL.String())
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("download failed: %s", resp.Status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (c *Client) AddTransfer(atp AddTransferParams) (TransferHandle, error) {
	handle, err := c.session.AddTransferParams(atp)
	if err == nil {
		_ = c.saveStateIfConfigured()
		c.emitStatusUpdate()
		c.emitTransferProgressUpdate(true)
	}
	return handle, err
}

func (c *Client) FindTransfer(hash protocol.Hash) TransferHandle {
	return c.session.FindTransfer(hash)
}

func (c *Client) Transfers() []TransferHandle {
	return c.session.GetTransfers()
}

func (c *Client) PauseTransfer(hash protocol.Hash) error {
	handle := c.FindTransfer(hash)
	if !handle.IsValid() {
		return errors.New("transfer not found")
	}
	handle.Pause()
	if err := c.saveStateIfConfigured(); err != nil {
		return err
	}
	c.emitStatusUpdate()
	c.emitTransferProgressUpdate(true)
	return nil
}

func (c *Client) ResumeTransfer(hash protocol.Hash) error {
	handle := c.FindTransfer(hash)
	if !handle.IsValid() {
		return errors.New("transfer not found")
	}
	handle.Resume()
	if err := c.saveStateIfConfigured(); err != nil {
		return err
	}
	c.emitStatusUpdate()
	c.emitTransferProgressUpdate(true)
	return nil
}

func (c *Client) RemoveTransfer(hash protocol.Hash, deleteFile bool) error {
	if err := c.session.RemoveTransfer(hash, deleteFile); err != nil {
		return err
	}
	if err := c.saveStateIfConfigured(); err != nil {
		return err
	}
	c.emitStatusUpdate()
	c.emitTransferProgressUpdate(true)
	return nil
}

func (c *Client) SetTransferUploadPriority(hash protocol.Hash, priority UploadPriority) error {
	handle := c.FindTransfer(hash)
	if !handle.IsValid() {
		return errors.New("transfer not found")
	}
	handle.transfer.SetUploadPriority(priority)
	return c.saveStateIfConfigured()
}

func (c *Client) SuspendUpload(hash protocol.Hash, terminate bool) uint16 {
	removed := c.session.UploadQueue().SuspendUpload(hash, terminate)
	_ = c.saveStateIfConfigured()
	return removed
}

func (c *Client) ResumeUpload(hash protocol.Hash) {
	c.session.UploadQueue().ResumeUpload(hash)
	_ = c.saveStateIfConfigured()
}

func (c *Client) SetFriendSlot(hash protocol.Hash, enabled bool) {
	c.session.SetFriendSlot(hash, enabled)
	_ = c.saveStateIfConfigured()
}

func (c *Client) loop() {
	defer close(c.doneCh)
	ticker := time.NewTicker(c.tickInterval)
	defer ticker.Stop()
	lastTick := time.Now()
	lastSave := lastTick
	for {
		select {
		case now := <-ticker.C:
			elapsed := now.Sub(lastTick)
			lastTick = now
			UpdateCachedTime()
			c.session.SecondTick(CurrentTime(), elapsed.Milliseconds())
			if c.stateStore != nil && c.autoSaveTick > 0 && now.Sub(lastSave) >= c.autoSaveTick {
				_ = c.SaveState("")
				lastSave = now
			}
		case <-c.stopCh:
			return
		}
	}
}

func (c *Client) statusLoop() {
	ticker := time.NewTicker(c.statusInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			c.emitStatusUpdate()
			c.emitTransferProgressUpdate(false)
		case <-c.stopCh:
			return
		}
	}
}

func (c *Client) saveStateIfConfigured() error {
	if c.stateStore == nil {
		return nil
	}
	return c.SaveState("")
}

// UserHash returns the eD2k user hash sent in client hello/login packets.
// In eMule this value backs SecureIdent; it must survive process restarts.
func (c *Client) UserHash() protocol.Hash {
	if c == nil || c.session == nil {
		return protocol.Invalid
	}
	return c.session.GetUserAgent()
}

// SetUserHash overrides the eD2k user hash. Configure it before Start, then
// persist the client state to keep the same identity across restarts.
func (c *Client) SetUserHash(hash protocol.Hash) error {
	if hash.Equal(protocol.Invalid) {
		return errors.New("user hash is invalid")
	}
	if c == nil || c.session == nil {
		return errors.New("client session is not available")
	}
	c.session.SetUserAgent(hash)
	return nil
}

// SecureIdent reports whether the client is configured to use a stable
// identity. Persistence itself is handled by the client state store.
func (c *Client) SecureIdent() bool {
	if c == nil || c.session == nil {
		return false
	}
	return c.session.GetSecureIdent()
}

// SetSecureIdent enables or disables the stable-identity mode.
func (c *Client) SetSecureIdent(enabled bool) {
	if c == nil || c.session == nil {
		return
	}
	c.session.SetSecureIdent(enabled)
}

// CryptLayerSupported reports whether this fork implements eMule basic
// obfuscation (CryptLayer/RC4 handshake). The protocol layer is now present
// in internal/ed2k/protocol/obfuscation (RC4, key derivation, A/B handshake
// frame codec) with self-consistent round-trip tests, so this returns true.
//
// IMPORTANT: this reports protocol-layer capability only. The obfuscated
// handshake is not yet wired into the live TCP peer connection, and no
// obfuscation-only peer interop test has been executed. ED-05 therefore stays
// PARTIAL — this flag must NOT be read as "obfuscated connection verified".
func CryptLayerSupported() bool {
	return true
}

// CryptLayerWired reports whether the obfuscation handshake is wired into the
// live TCP peer connection path. It is now true: protocol/obfuscation.Stream
// performs the blocking A/B handshake at socket setup and transparently
// encrypts Connection reads/writes. Scope and remaining limits:
//   - Incoming peer sockets negotiate obfuscation when Settings.EnableObfuscation
//     is set, with automatic plaintext fallback.
//   - Outgoing negotiation is available via Connection.SetObfuscationPeerHash,
//     but the fork's Peer model does not carry a target user hash yet, so the
//     normal download path does not enable it automatically.
//   - No obfuscation-only live peer interop has been executed, so ED-05 stays
//     PARTIAL; this flag must NOT be read as "obfuscated connection verified".
func CryptLayerWired() bool {
	return true
}

// SetDebugLog enables or disables internal goed2k debug logging. It is a
// fork-local helper used by lab probes; pass a non-nil writer to enable.
func SetDebugLog(w io.Writer) {
	if w == nil {
		logx.SetLogger(nil)
		return
	}
	logx.SetLogger(slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})))
}
