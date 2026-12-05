package ed2ktransport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	goed2k "github.com/asdfgh129/gobitmule/internal/ed2k"
	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

func writeTestState(t *testing.T, path string, transfers ...goed2k.ClientTransferState) {
	t.Helper()
	store := goed2k.NewFileClientStateStore(path)
	if err := store.Save(&goed2k.ClientState{Version: 2, Transfers: transfers}); err != nil {
		t.Fatal(err)
	}
}

// TestRebuildFromDiskMarksOnlyCompletePieces covers the startup self-heal for
// a resume whose transfer record was wiped: the first full piece is recovered,
// the trailing partial one is not.
func TestRebuildFromDiskMarksOnlyCompletePieces(t *testing.T) {
	dir := t.TempDir()
	// Real resume files are named after the lower-case file hash; the rebuild
	// path needs that name to recreate a transfer record when it was wiped.
	hash := protocol.MustHashFromString("26DFB3060428ACECE9EC8864DE7126AE")
	statePath := filepath.Join(dir, strings.ToLower(hash.String())+".json")
	partPath := filepath.Join(dir, "movie.part")

	// One full piece plus a small tail. The full file is larger than the part
	// file, so the fail-closed whole-file hash check does not apply here.
	onDisk := int(goed2k.PieceSize) + 100
	full := 3 * int(goed2k.PieceSize)
	data := make([]byte, onDisk)
	for i := 0; i < int(goed2k.PieceSize); i++ {
		data[i] = 'A'
	}
	for i := int(goed2k.PieceSize); i < onDisk; i++ {
		data[i] = 'B'
	}
	if err := os.WriteFile(partPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Empty transfer list: exactly the state left by the Stop()-clears bug.
	writeTestState(t, statePath)

	res, err := RebuildResumeFromDisk(statePath, partPath, int64(full), hash, true, nil)
	if err != nil {
		t.Fatalf("RebuildResumeFromDisk: %v", err)
	}
	if res.Mode != "rebuild-from-disk" {
		t.Fatalf("mode = %s, want rebuild-from-disk", res.Mode)
	}
	if res.Pieces != 3 {
		t.Fatalf("pieces = %d, want 3", res.Pieces)
	}
	if res.Matched != 1 {
		t.Fatalf("matched = %d, want 1 (only the complete piece)", res.Matched)
	}
	if res.BytesRecovered != goed2k.PieceSize {
		t.Fatalf("bytesRecovered = %d, want %d", res.BytesRecovered, goed2k.PieceSize)
	}
	if !res.Changed {
		t.Fatal("changed = false, want true")
	}

	state, err := goed2k.NewFileClientStateStore(statePath).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Transfers) != 1 {
		t.Fatalf("transfers = %d, want 1", len(state.Transfers))
	}
	tr := state.Transfers[0]
	if tr.Size != int64(full) {
		t.Fatalf("size = %d, want %d", tr.Size, full)
	}
	if tr.ResumeData == nil || tr.ResumeData.Pieces.Len() != 3 {
		t.Fatalf("resume bitmap missing or wrong size: %+v", tr.ResumeData)
	}
	if !tr.ResumeData.Pieces.GetBit(0) {
		t.Fatal("complete piece 0 not marked")
	}
	if tr.ResumeData.Pieces.GetBit(1) {
		t.Fatal("partial piece 1 must not be marked")
	}
	// Hashes are intentionally left empty in rebuild mode: a partial hash set
	// would make every not-yet-downloaded piece look corrupt. The engine asks a
	// peer for the authoritative full set at handshake instead.
	if len(tr.ResumeData.Hashes) != 0 {
		t.Fatalf("rebuild mode must not persist partial hashes, got %d", len(tr.ResumeData.Hashes))
	}
}

// TestResumeBitmapMissingLeavesHealthyBitmapAlone ensures a normal launch
// never rescans a valid resume file.
func TestResumeBitmapMissingLeavesHealthyBitmapAlone(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	target := filepath.Join(dir, "movie.part")

	bits := protocol.NewBitField(4)
	bits.SetBit(0)
	bits.SetBit(2)
	writeTestState(t, statePath, goed2k.ClientTransferState{
		TargetPath: target,
		Size:       4 * goed2k.PieceSize,
		ResumeData: &protocol.TransferResumeData{Pieces: bits},
	})

	missing, err := ResumeBitmapMissing(statePath, target)
	if err != nil {
		t.Fatal(err)
	}
	if missing {
		t.Fatal("healthy bitmap reported missing")
	}
}

// TestRebuildRejectsCorruptFullFile fails closed when a fully-present part
// file's reconstructed hash set disagrees with the authoritative ed2k hash.
func TestRebuildRejectsCorruptFullFile(t *testing.T) {
	dir := t.TempDir()
	// A deliberately wrong file hash, also used as the resume file name so
	// the failure comes from the hash check rather than name derivation.
	wrong := protocol.MustHashFromString("00000000000000000000000000000001")
	statePath := filepath.Join(dir, strings.ToLower(wrong.String())+".json")
	partPath := filepath.Join(dir, "movie.part")

	data := make([]byte, goed2k.PieceSize)
	for i := range data {
		data[i] = 'A'
	}
	if err := os.WriteFile(partPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestState(t, statePath)

	if _, err := RebuildResumeFromDisk(statePath, partPath, goed2k.PieceSize, wrong, true, nil); err == nil {
		t.Fatal("expected rebuild to reject mismatched file hash")
	}
}

// The shared engine stores every transfer in engine-state.json. Recovery must
// use the hash from the ed2k link instead of trying to parse "engine-state"
// as a hash, otherwise the transfer record is never recreated and the task
// restarts from zero even though the part file still holds its bytes.
func TestRebuildAggregateStateUsesLinkHash(t *testing.T) {
	dir := t.TempDir()
	hash := protocol.MustHashFromString("86C5B709D0FC796297824BF534F19245")
	statePath := filepath.Join(dir, "engine-state.json")
	partPath := filepath.Join(dir, "movie.bin")

	onDisk := int(goed2k.PieceSize) + 100
	full := 3 * int(goed2k.PieceSize)
	data := make([]byte, onDisk)
	for i := 0; i < int(goed2k.PieceSize); i++ {
		data[i] = 'A'
	}
	for i := int(goed2k.PieceSize); i < onDisk; i++ {
		data[i] = 'B'
	}
	if err := os.WriteFile(partPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestState(t, statePath)

	res, err := RebuildResumeFromDisk(statePath, partPath, int64(full), hash, true, nil)
	if err != nil {
		t.Fatalf("RebuildResumeFromDisk on aggregate state: %v", err)
	}
	if res.Matched != 1 {
		t.Fatalf("matched = %d, want 1", res.Matched)
	}
	state, err := goed2k.NewFileClientStateStore(statePath).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Transfers) != 1 || !state.Transfers[0].Hash.Equal(hash) {
		t.Fatalf("recreated transfer = %+v, want hash %s", state.Transfers, hash.String())
	}
}
