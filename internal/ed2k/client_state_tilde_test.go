package goed2k

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

// TestLoadStateExpandsTildeTargetPath covers the migration path for resume
// files written before the config layer expanded "~". Without it the engine
// recreates a literal "~" directory under the daemon's working directory
// (reproduced on macOS 2026-12-01, docs/28).
func TestLoadStateExpandsTildeTargetPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// os.UserHomeDir() reads USERPROFILE on Windows and HOME elsewhere.
	// Set both so the test exercises the same path on every platform.
	t.Setenv("USERPROFILE", home)

	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	state := ClientState{
		Version: clientStateVersion,
		Transfers: []ClientTransferState{{
			Hash:       protocol.MustHashFromString("26DFB3060428ACECE9EC8864DE7126AE"),
			Size:       1024,
			CreateTime: 1,
			TargetPath: "~/ed2k-migrated/ubuntu.iso",
		}},
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	c := NewClient(NewSettings())
	defer func() { _ = c.Stop() }()
	if err := c.LoadState(statePath); err != nil {
		t.Fatal(err)
	}

	snapshots := c.TransferSnapshots()
	if len(snapshots) != 1 {
		t.Fatalf("transfers = %d, want 1", len(snapshots))
	}
	want := filepath.Join(home, "ed2k-migrated", "ubuntu.iso")
	if snapshots[0].FilePath != want {
		t.Fatalf("FilePath = %q, want %q", snapshots[0].FilePath, want)
	}
}

// An absolute target path must be preserved byte for byte.
func TestExpandUserPathKeepsAbsolutePaths(t *testing.T) {
	in := "/var/tmp/ud/file.iso"
	if got := expandUserPath(in); got != in {
		t.Fatalf("expandUserPath(%q) = %q", in, got)
	}
	if got := expandUserPath("relative/file.iso"); got != "relative/file.iso" {
		t.Fatalf("relative path was rewritten: %q", got)
	}
}
