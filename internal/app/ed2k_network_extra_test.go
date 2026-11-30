package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/api"
	"github.com/asdfgh129/gobitmule/internal/config"
	"github.com/asdfgh129/gobitmule/internal/core"
	goed2k "github.com/asdfgh129/gobitmule/internal/ed2k"
	serverproto "github.com/asdfgh129/gobitmule/internal/ed2k/protocol/server"
)

func errCode(err error) string {
	if e, ok := err.(*core.Error); ok {
		return e.Code
	}
	return ""
}

func testED2KAdapter(t *testing.T, enabled bool, met string) *ed2kSearchAdapter {
	t.Helper()
	cfg := config.Defaults()
	cfg.ED2K.Enabled = enabled
	cfg.ED2K.ServerMet = met
	mgr := config.NewManager(cfg, nil)
	return newED2KSearchAdapter(mgr, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
}

func TestMetEntriesBranches(t *testing.T) {
	// Empty path -> nil, nil (no file access).
	entries, err := metEntries("  ")
	if err != nil || entries != nil {
		t.Fatalf("empty path = %v, %v", entries, err)
	}
	// Remote path is rejected with a clear message.
	_, err = metEntries("http://example.org/server.met")
	if err == nil || !strings.Contains(err.Error(), "远程地址") {
		t.Fatalf("remote path error = %v", err)
	}
	// Missing file surfaces the underlying error.
	_, err = metEntries(filepath.Join(t.TempDir(), "missing.met"))
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file error = %v", err)
	}
	// Valid file returns its entries.
	path := filepath.Join(t.TempDir(), "server.met")
	met := serverproto.NewServerMet()
	e, err := serverproto.NewServerMetEntryFromHost("1.2.3.4", 4661, "One", "d")
	if err != nil {
		t.Fatal(err)
	}
	met.AddServer(e)
	if err := writeServerMet(path, &met); err != nil {
		t.Fatal(err)
	}
	entries, err = metEntries(path)
	if err != nil || len(entries) != 1 || entries[0].Address() != "1.2.3.4:4661" {
		t.Fatalf("entries = %v, %v", entries, err)
	}
}

func TestWriteServerMetRejectsRemoteAndCreatesDir(t *testing.T) {
	met := serverproto.NewServerMet()
	if err := writeServerMet("sftp://host/met", &met); err == nil ||
		!strings.Contains(err.Error(), "远程地址") {
		t.Fatalf("remote write error = %v", err)
	}
	path := filepath.Join(t.TempDir(), "nested", "dir", "server.met")
	if err := writeServerMet(path, &met); err != nil {
		t.Fatalf("write nested: %v", err)
	}
	// On Windows Chmod(0600) does not clear group/other bits the way POSIX does;
	// the atomic-write contract is what matters here (file exists, content loads).
	if st, err := os.Stat(path); err != nil || st.Size() == 0 {
		t.Fatalf("server.met written: st=%v err=%v", st, err)
	}
	if _, err := metEntries(path); err != nil {
		t.Fatalf("written server.met must reload: %v", err)
	}
}

func TestRequireEnabledAndDisabledStatuses(t *testing.T) {
	disabled := testED2KAdapter(t, false, "")
	if err := disabled.requireEnabled(); err == nil ||
		!strings.Contains(err.Error(), "未启用") {
		t.Fatalf("disabled requireEnabled = %v", err)
	}
	enabled := testED2KAdapter(t, true, "")
	if err := enabled.requireEnabled(); err != nil {
		t.Fatalf("enabled requireEnabled = %v", err)
	}

	ctx := context.Background()
	servers, err := disabled.Servers(ctx)
	if err != nil || servers.Available || servers.Message == "" {
		t.Fatalf("disabled servers = %+v, %v", servers, err)
	}
	kad, err := disabled.Kad(ctx)
	if err != nil || kad.Available || kad.Message == "" {
		t.Fatalf("disabled kad = %+v, %v", kad, err)
	}
}

func TestED2KAdapterCanceledContext(t *testing.T) {
	a := testED2KAdapter(t, true, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	want := context.Canceled
	if _, err := a.Servers(ctx); !errors.Is(err, want) {
		t.Errorf("Servers canceled = %v", err)
	}
	if _, err := a.Kad(ctx); !errors.Is(err, want) {
		t.Errorf("Kad canceled = %v", err)
	}
	if _, err := a.AddServer(ctx, api.ED2KServerInput{Address: "a:1"}); !errors.Is(err, want) {
		t.Errorf("AddServer canceled = %v", err)
	}
	if _, err := a.RemoveServer(ctx, "a:1"); !errors.Is(err, want) {
		t.Errorf("RemoveServer canceled = %v", err)
	}
	if _, err := a.ConnectServer(ctx, "a:1"); !errors.Is(err, want) {
		t.Errorf("ConnectServer canceled = %v", err)
	}
	if _, err := a.DisconnectServers(ctx); !errors.Is(err, want) {
		t.Errorf("DisconnectServers canceled = %v", err)
	}
	if _, err := a.AddKadNode(ctx, "a:1"); !errors.Is(err, want) {
		t.Errorf("AddKadNode canceled = %v", err)
	}
	if _, err := a.UpdateServersFromPeers(ctx); !errors.Is(err, want) {
		t.Errorf("UpdateServersFromPeers canceled = %v", err)
	}
	if _, err := a.BootstrapKadFromPeers(ctx); !errors.Is(err, want) {
		t.Errorf("BootstrapKadFromPeers canceled = %v", err)
	}
	if _, err := a.TaskSources(ctx, "hash"); !errors.Is(err, want) {
		t.Errorf("TaskSources canceled = %v", err)
	}
}

func TestED2KAdapterValidationPaths(t *testing.T) {
	ctx := context.Background()
	disabled := testED2KAdapter(t, false, "")

	// requireEnabled failure for mutating actions.
	for name, fn := range map[string]func() error{
		"AddServer":              func() error { _, e := disabled.AddServer(ctx, api.ED2KServerInput{Address: "a:1"}); return e },
		"RemoveServer":           func() error { _, e := disabled.RemoveServer(ctx, "a:1"); return e },
		"DisconnectServers":      func() error { _, e := disabled.DisconnectServers(ctx); return e },
		"UpdateServersFromPeers": func() error { _, e := disabled.UpdateServersFromPeers(ctx); return e },
	} {
		err := fn()
		if err == nil || errCode(err) != core.E_CAPABILITY_UNAVAILABLE {
			t.Errorf("%s disabled error = %v", name, err)
		}
	}

	enabled := testED2KAdapter(t, true, "")
	// Address validation does not need an engine.
	if _, err := enabled.AddServer(ctx, api.ED2KServerInput{Address: "not-an-address"}); err == nil ||
		errCode(err) != core.E_INVALID_INPUT {
		t.Errorf("AddServer bad address = %v", err)
	}
	if _, err := enabled.RemoveServer(ctx, "not-an-address"); err == nil ||
		errCode(err) != core.E_INVALID_INPUT {
		t.Errorf("RemoveServer bad address = %v", err)
	}
	if _, err := enabled.ConnectServer(ctx, "not-an-address"); err == nil ||
		errCode(err) != core.E_INVALID_INPUT {
		t.Errorf("ConnectServer bad address = %v", err)
	}
	if _, err := enabled.AddKadNode(ctx, "not-an-address"); err == nil ||
		errCode(err) != core.E_INVALID_INPUT {
		t.Errorf("AddKadNode bad address = %v", err)
	}

	// Missing serverMet path is reported before touching the engine.
	noMet := testED2KAdapter(t, true, "")
	if _, err := noMet.AddServer(ctx, api.ED2KServerInput{Address: "a:1"}); err == nil {
		t.Error("AddServer with empty serverMet should fail")
	}
	if _, err := noMet.RemoveServer(ctx, "a:1"); err == nil {
		t.Error("RemoveServer with empty serverMet should fail")
	}
}

func TestEnrichServerRowsAllFields(t *testing.T) {
	rows := []api.ED2KServerEntry{{Address: "1.2.3.4:4661", Name: "old", Source: "server.met"}}
	runtime := []goed2k.ServerConnectionInfo{{
		Identifier: "1.2.3.4:4661", Address: "1.2.3.4:4661", Connected: true,
		HandshakeComplete: true, ClientID: 42, LastMessage: "now",
		UsersCount: 100, FilesCount: 200, UDPFlags: 0x73b, Name: "live name",
	}}
	got := enrichServerRows(rows, runtime)
	if len(got) != 1 {
		t.Fatalf("rows = %d", len(got))
	}
	r := got[0]
	if r.Name != "live name" || !r.Connected || !r.HandshakeComplete || r.ClientID != 42 ||
		r.LastMessage != "now" || r.UsersCount != 100 || r.FilesCount != 200 || r.UDPFlags != 0x73b {
		t.Fatalf("row not fully enriched: %+v", r)
	}
	// Empty runtime leaves rows untouched (early return). Use a fresh slice:
	// the first call intentionally mutates its input in place.
	fresh := []api.ED2KServerEntry{{Address: "1.2.3.4:4661", Name: "old", Source: "server.met"}}
	again := enrichServerRows(fresh, nil)
	if len(again) != 1 || again[0].Name != "old" {
		t.Fatalf("empty runtime mutated rows: %+v", again)
	}
}

func TestNormalizeServerHostPortEdgeCases(t *testing.T) {
	for _, tc := range []struct {
		in   string
		host string
		port int
	}{
		{"  127.0.0.1:4661  ", "127.0.0.1", 4661},
		{"[::1]:4661", "::1", 4661},
		{"example.org:1", "example.org", 1},
		{"example.org:65535", "example.org", 65535},
	} {
		host, port, err := normalizeServerHostPort(tc.in)
		if err != nil || host != tc.host || port != tc.port {
			t.Errorf("normalize(%q) = (%q,%d,%v)", tc.in, host, port, err)
		}
	}
	for _, in := range []string{"host:abc", ":4661", "host:", "host:0", "host:-1", "host:65536"} {
		if _, _, err := normalizeServerHostPort(in); err == nil {
			t.Errorf("normalize(%q) should fail", in)
		}
	}
}

func TestServersEnabledWithServerMet(t *testing.T) {
	dir := t.TempDir()
	metPath := filepath.Join(dir, "server.met")
	met := serverproto.NewServerMet()
	for _, tc := range []struct {
		host string
		port int
		name string
	}{
		{"1.2.3.4", 4661, "Alpha"},
		{"5.6.7.8", 4662, "Beta"},
	} {
		e, err := serverproto.NewServerMetEntryFromHost(tc.host, tc.port, tc.name, "d")
		if err != nil {
			t.Fatal(err)
		}
		met.AddServer(e)
	}
	if err := writeServerMet(metPath, &met); err != nil {
		t.Fatal(err)
	}
	a := testED2KAdapter(t, true, metPath)
	status, err := a.Servers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !status.Available || len(status.Servers) != 2 {
		t.Fatalf("status = %+v", status)
	}
	if status.Servers[0].Name != "Alpha" && status.Servers[1].Name != "Alpha" {
		t.Fatalf("server names = %+v", status.Servers)
	}
	for _, s := range status.Servers {
		if s.Source != "server.met" || s.Address == "" {
			t.Errorf("row = %+v", s)
		}
	}
}

func TestServersEnabledWithBadMet(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "met", "server.met")
	if err := os.MkdirAll(filepath.Dir(bad), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("not a server.met"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := testED2KAdapter(t, true, bad)
	status, err := a.Servers(context.Background())
	if err != nil {
		t.Fatalf("Servers should still return status on met error, got %v", err)
	}
	if status.Message == "" || !strings.Contains(status.Message, "读取 server.met 失败") {
		t.Fatalf("message = %q", status.Message)
	}
	if status.Servers == nil {
		t.Error("Servers should be an initialized slice")
	}
}

// TestED2KSearchAdapterLifecycle exercises ensureClient with a real (but fully
// offline) engine: ports 0 bind ephemeral listeners, no bootstrap files are
// loaded, so no network peer is contacted. This covers the Start/Snapshot/Stop/
// Close paths that the pure-function tests above cannot reach.
func TestED2KSearchAdapterLifecycle(t *testing.T) {
	cfg := config.Defaults()
	cfg.ED2K.Enabled = true
	cfg.ED2K.TCPPort = 0
	cfg.ED2K.UDPPort = 0
	cfg.ED2K.NodesDat = ""
	cfg.ED2K.ServerMet = ""
	mgr := config.NewManager(cfg, nil)
	a := newED2KSearchAdapter(mgr, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	defer a.Close()

	ctx := context.Background()
	// Snapshot before any engine exists returns the idle status (no listener).
	st, err := a.Snapshot(ctx)
	if err != nil || !st.Available || st.Snapshot.State != api.ED2KSearchIdle {
		t.Fatalf("initial snapshot = %+v, %v", st, err)
	}
	// Stop before start is a no-op.
	st, err = a.Stop(ctx)
	if err != nil || st.Snapshot.State != api.ED2KSearchIdle {
		t.Fatalf("stop before start = %+v, %v", st, err)
	}

	// Starting a search boots the dedicated engine (offline).
	search, err := a.Start(ctx, api.ED2KSearchParams{Query: "offline", Scope: api.ED2KScopeServer})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !search.Available {
		t.Fatalf("search not available: %+v", search)
	}
	if a.liveClient() == nil {
		t.Fatal("engine must be live after Start")
	}
	// Snapshot now reads the engine's search state.
	if _, err := a.Snapshot(ctx); err != nil {
		t.Fatalf("live snapshot: %v", err)
	}
	// Stop ends the search but keeps the final state visible.
	stopped, err := a.Stop(ctx)
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if stopped.Snapshot.State != api.ED2KSearchStopped {
		t.Fatalf("stopped state = %q", stopped.Snapshot.State)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if a.liveClient() != nil {
		t.Fatal("engine must be released after Close")
	}
}

func TestED2KAdapterEnsureClientDisabled(t *testing.T) {
	a := testED2KAdapter(t, false, "")
	if _, err := a.ensureClient(); errCode(err) != core.E_CAPABILITY_UNAVAILABLE {
		t.Fatalf("ensureClient disabled = %v", err)
	}
	if _, err := a.Start(context.Background(), api.ED2KSearchParams{}); errCode(err) != core.E_CAPABILITY_UNAVAILABLE {
		t.Fatalf("Start disabled = %v", err)
	}
}

// TestED2KAdapterWithActiveEngine registers an offline engine (no listener, no
// tracker.Start) in the global registry and verifies the Web-console adapters
// read its server/KAD state. This covers the ActiveNetworkStatus branches that
// only appear once per-task download engines are running.
func TestED2KAdapterWithActiveEngine(t *testing.T) {
	st := goed2k.NewSettings()
	st.ListenPort = -1 // no TCP listener
	st.UDPPort = 0
	st.EnableDHT = false
	client := goed2k.NewClient(st)
	tracker := client.EnableDHT() // creates tracker but does not bind/start it
	if tracker != nil {
		tracker.AddNodes(
			&net.UDPAddr{IP: net.ParseIP("10.1.2.3"), Port: 4672},
			&net.UDPAddr{IP: net.ParseIP("10.1.2.4"), Port: 4673},
		)
	}
	goed2k.RegisterActiveClient(client)
	defer goed2k.UnregisterActiveClient(client)

	a := testED2KAdapter(t, true, "")
	ctx := context.Background()

	servers, err := a.Servers(ctx)
	if err != nil {
		t.Fatalf("Servers with active engine: %v", err)
	}
	if servers.Servers == nil {
		t.Fatal("Servers slice must be initialized")
	}

	kad, err := a.Kad(ctx)
	if err != nil {
		t.Fatalf("Kad with active engine: %v", err)
	}
	if !kad.EngineStarted {
		t.Fatal("Kad EngineStarted should be true")
	}
	if tracker == nil {
		t.Fatal("EnableDHT must return a tracker")
	}
	if len(kad.Nodes) != 2 {
		t.Fatalf("Kad nodes = %d, want 2: %+v", len(kad.Nodes), kad.Nodes)
	}
	for _, node := range kad.Nodes {
		if node.Address == "" || node.TCPPort != 0 {
			t.Errorf("kad node = %+v", node)
		}
	}

	// TaskSources reads the global peer registry; with no transfers it is empty.
	sources, err := a.TaskSources(ctx, strings.Repeat("ab", 16))
	if err != nil || sources == nil {
		t.Fatalf("TaskSources = %v, %v", sources, err)
	}
}

func TestED2KServerMetMutations(t *testing.T) {
	dir := t.TempDir()
	metPath := filepath.Join(dir, "server.met")
	a := testED2KAdapter(t, true, metPath)
	ctx := context.Background()

	// Add to a missing file creates it.
	status, err := a.AddServer(ctx, api.ED2KServerInput{
		Address: "1.2.3.4:4661", Name: "Alpha", Description: "d",
	})
	if err != nil {
		t.Fatalf("AddServer: %v", err)
	}
	if len(status.Servers) != 1 || status.Servers[0].Name != "Alpha" {
		t.Fatalf("after add = %+v", status.Servers)
	}
	entries, err := metEntries(metPath)
	if err != nil || len(entries) != 1 {
		t.Fatalf("persisted entries = %v, %v", entries, err)
	}

	// Duplicate add is a no-op (early return via Servers).
	status, err = a.AddServer(ctx, api.ED2KServerInput{Address: "1.2.3.4:4661", Name: "Other"})
	if err != nil || len(status.Servers) != 1 {
		t.Fatalf("duplicate add = %+v, %v", status.Servers, err)
	}

	// Empty name falls back to the host.
	status, err = a.AddServer(ctx, api.ED2KServerInput{Address: "5.6.7.8:4662"})
	if err != nil || len(status.Servers) != 2 {
		t.Fatalf("add with empty name = %+v, %v", status.Servers, err)
	}
	found := false
	for _, row := range status.Servers {
		if row.Address == "5.6.7.8:4662" && row.Name == "5.6.7.8" {
			found = true
		}
	}
	if !found {
		t.Fatalf("host fallback name missing: %+v", status.Servers)
	}

	// Remove an existing server.
	status, err = a.RemoveServer(ctx, "1.2.3.4:4661")
	if err != nil || len(status.Servers) != 1 {
		t.Fatalf("after remove = %+v, %v", status.Servers, err)
	}
	// Removing a missing server is a no-op.
	status, err = a.RemoveServer(ctx, "9.9.9.9:9999")
	if err != nil || len(status.Servers) != 1 {
		t.Fatalf("remove missing = %+v, %v", status.Servers, err)
	}
}

func TestED2KServerMetWriteFailure(t *testing.T) {
	// A directory where server.met should be causes an atomic-write failure.
	dir := t.TempDir()
	metPath := filepath.Join(dir, "blocked.met")
	if err := os.Mkdir(metPath, 0o700); err != nil {
		t.Fatal(err)
	}
	a := testED2KAdapter(t, true, metPath)
	_, err := a.AddServer(context.Background(), api.ED2KServerInput{Address: "1.2.3.4:4661"})
	if errCode(err) != core.E_INTERNAL {
		t.Fatalf("write failure should be E_INTERNAL, got %v", err)
	}
}

// TestED2KAdapterActionBranches covers the Web-console action methods on both
// disabled and enabled adapters. With eD2k disabled the requireEnabled /
// ensureClient guards fail fast; no browser or network is involved.
func TestED2KAdapterActionBranches(t *testing.T) {
	ctx := context.Background()
	disabled := testED2KAdapter(t, false, "")

	// UpdateServersFromPeers: disabled guard.
	if _, err := disabled.UpdateServersFromPeers(ctx); errCode(err) != core.E_CAPABILITY_UNAVAILABLE {
		t.Fatalf("UpdateServersFromPeers disabled = %v", err)
	}
	// BootstrapKadFromPeers: ensureClient fails when disabled.
	if _, err := disabled.BootstrapKadFromPeers(ctx); errCode(err) != core.E_CAPABILITY_UNAVAILABLE {
		t.Fatalf("BootstrapKadFromPeers disabled = %v", err)
	}
	// AddKadNode: context and address validation happen before ensureClient.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := disabled.AddKadNode(canceled, "1.2.3.4:4672"); !errors.Is(err, context.Canceled) {
		t.Fatalf("AddKadNode canceled = %v", err)
	}
	if _, err := disabled.AddKadNode(ctx, "not-an-address"); errCode(err) != core.E_INVALID_INPUT {
		t.Fatalf("AddKadNode malformed = %v", err)
	}

	// Enabled adapter with no discovered peers: the actions still exercise the
	// ensureClient → Servers/Kad path and the "no nodes learned" branch.
	metPath := filepath.Join(t.TempDir(), "server.met")
	enabled := testED2KAdapter(t, true, metPath)
	defer enabled.Close()

	if _, err := enabled.AddKadNode(ctx, "bad-address"); errCode(err) != core.E_INVALID_INPUT {
		t.Fatalf("enabled AddKadNode malformed = %v", err)
	}
	if _, err := enabled.BootstrapKadFromPeers(ctx); err != nil {
		t.Fatalf("BootstrapKadFromPeers (no peers): %v", err)
	}
	status, err := enabled.UpdateServersFromPeers(ctx)
	if err != nil || !strings.Contains(status.Message, "从已连接节点发现") {
		t.Fatalf("UpdateServersFromPeers = %+v, %v", status, err)
	}
}

func TestED2KAdapterCanceledContexts(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	a := testED2KAdapter(t, true, filepath.Join(t.TempDir(), "server.met"))
	defer a.Close()
	for name, call := range map[string]func() error{
		"Servers": func() error { _, err := a.Servers(canceled); return err },
		"Kad":     func() error { _, err := a.Kad(canceled); return err },
		"AddServer": func() error {
			_, err := a.AddServer(canceled, api.ED2KServerInput{Address: "1.2.3.4:4661"})
			return err
		},
		"RemoveServer":  func() error { _, err := a.RemoveServer(canceled, "1.2.3.4:4661"); return err },
		"TaskSources":   func() error { _, err := a.TaskSources(canceled, "hash"); return err },
		"UpdateServers": func() error { _, err := a.UpdateServersFromPeers(canceled); return err },
		"BootstrapKad":  func() error { _, err := a.BootstrapKadFromPeers(canceled); return err },
	} {
		if err := call(); !errors.Is(err, context.Canceled) {
			t.Errorf("%s with canceled context = %v", name, err)
		}
	}
}

// TestED2KAdapterConfigChangeRestartsEngine exercises ensureClient's "settings
// changed" branch: a second call after a config patch must stop the old engine
// and build a new one. Ports stay at 0 so no listener is bound.
func TestED2KAdapterConfigChangeRestartsEngine(t *testing.T) {
	cfg := config.Defaults()
	cfg.ED2K.Enabled = true
	cfg.ED2K.TCPPort = 0
	cfg.ED2K.UDPPort = 0
	cfg.ED2K.NodesDat = ""
	cfg.ED2K.ServerMet = ""
	mgr := config.NewManager(cfg, nil)
	a := newED2KSearchAdapter(mgr, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
	defer a.Close()

	first, err := a.ensureClient()
	if err != nil {
		t.Fatalf("first ensureClient: %v", err)
	}
	if second, err := a.ensureClient(); err != nil || second != first {
		t.Fatalf("cached ensureClient must return the same client: %v", err)
	}

	// A config change forces a restart of the dedicated engine. Obfuscation
	// defaults to true, so flipping it to false yields a different snapshot
	// while the engine stays offline.
	if _, err := mgr.Patch(map[string]any{"ed2k.obfuscation": false}); err != nil {
		t.Fatalf("patch obfuscation: %v", err)
	}
	third, err := a.ensureClient()
	if err != nil {
		t.Fatalf("restart ensureClient: %v", err)
	}
	if third == first {
		t.Fatal("config change must produce a new client")
	}
}
