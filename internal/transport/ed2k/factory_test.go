package ed2ktransport

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// defaultEngineFactory only constructs and configures a Client: no listener is
// bound and no peer is contacted until Start. Calling it exercises the entire
// production factory path (settings, identity restore, auto-save, registration).
func TestDefaultEngineFactoryOffline(t *testing.T) {
	dir := t.TempDir()
	cfg := Goed2kConfig{
		ListenPort:     0,
		UDPPort:        0,
		OutputDir:      dir,
		NodesDat:       "nodes.dat",
		ServerMet:      "server.met",
		Obfuscation:    true,
		EnableUPnP:     false,
		IPFilterPath:   "ipfilter.dat",
		IPFilterLevel:  127,
		SpamFilterPath: "spam.txt",
		Logger:         slog.New(slog.NewTextHandler(os.Stderr, nil)),
		StateDir:       dir,
	}
	factory := defaultEngineFactory(cfg)
	e, err := factory()
	if err != nil {
		t.Fatalf("factory: %v", err)
	}
	re, ok := e.(*realEngine)
	if !ok || re.c == nil {
		t.Fatalf("factory returned %T, want *realEngine with a client", e)
	}

	// Stateful engine methods operate on local state only. A missing state
	// file is tolerated (fresh start); missing bootstrap files may be skipped
	// with a warning rather than an error. The point is that the delegates are
	// wired and never touch the network.
	re.SetStatePath(filepath.Join(dir, "state.json"))
	_ = re.LoadState(filepath.Join(dir, "missing.json"))
	_ = re.LoadDHTNodesDat(filepath.Join(dir, "missing.dat"))
	_ = re.ConnectServerMet(filepath.Join(dir, "missing.met"))

	// Stop unregisters the client; it is safe even before Start.
	if err := re.Stop(); err != nil {
		t.Fatalf("Stop before Start: %v", err)
	}
}

func TestDefaultEngineFactoryNoStateDir(t *testing.T) {
	// Empty StateDir takes the SetAutoSaveInterval(0) branch.
	e, err := defaultEngineFactory(Goed2kConfig{ListenPort: -1, UDPPort: 0})()
	if err != nil {
		t.Fatalf("factory: %v", err)
	}
	if err := e.(*realEngine).Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	_ = time.Second // keep time import used if branch edits need it
}
