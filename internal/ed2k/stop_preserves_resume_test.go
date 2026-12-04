package goed2k

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

// TestStopPersistsBitmapBeforeAbort pins the 2026-12-03 "progress reset to
// zero" regression. Client.Stop() aborts every transfer and then SaveState;
// snapshotState() used to skip ALL aborted transfers, so the final write
// replaced a good autosaved bitmap with an empty transfer list. Any SIGINT
// (Ctrl+C) or Pause therefore made the next launch restart from byte 0 even
// though the .part file still held every downloaded piece. The fix keeps
// aborted transfers that have progress and still drops empty cancelled ones.
func TestStopPersistsBitmapBeforeAbort(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "client-state.json")
	partPath := filepath.Join(dir, "ubuntu.iso")
	if err := os.WriteFile(partPath, make([]byte, 1024), 0o600); err != nil {
		t.Fatal(err)
	}

	hash := protocol.MustHashFromString("26DFB3060428ACECE9EC8864DE7126AE")
	bits := protocol.NewBitField(8)
	for _, i := range []int{0, 1, 2, 5} {
		bits.SetBit(i)
	}
	state := ClientState{
		Version: clientStateVersion,
		Transfers: []ClientTransferState{{
			Hash:       hash,
			Size:       8 * PieceSize,
			CreateTime: 1700000000,
			TargetPath: partPath,
			ResumeData: &protocol.TransferResumeData{Pieces: bits},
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
	c.SetStatePath(statePath)
	if err := c.LoadState(""); err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	// Precondition: the engine holds the transfer with its bitmap intact.
	if got := len(c.TransferSnapshots()); got != 1 {
		t.Fatalf("transfers before Stop = %d, want 1", got)
	}
	if err := c.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	onDisk, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read persisted state: %v", err)
	}
	var persisted ClientState
	if err := json.Unmarshal(onDisk, &persisted); err != nil {
		t.Fatalf("unmarshal persisted state: %v", err)
	}
	if len(persisted.Transfers) != 1 {
		t.Fatalf("transfers after Stop = %d, want 1 — bitmap was wiped by abort-before-save",
			len(persisted.Transfers))
	}
	got := persisted.Transfers[0]
	if got.CreateTime != 1700000000 {
		t.Fatalf("create_time = %d, want 1700000000", got.CreateTime)
	}
	if got.ResumeData == nil {
		t.Fatal("resume_data missing after Stop")
	}
	if got.ResumeData.Pieces.Len() != bits.Len() {
		t.Fatalf("piece bitmap len = %d, want %d", got.ResumeData.Pieces.Len(), bits.Len())
	}
	for i := 0; i < bits.Len(); i++ {
		if got.ResumeData.Pieces.GetBit(i) != bits.GetBit(i) {
			t.Fatalf("piece %d = %t, want %t", i, got.ResumeData.Pieces.GetBit(i), bits.GetBit(i))
		}
	}
}
