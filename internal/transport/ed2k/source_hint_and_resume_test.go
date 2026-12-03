package ed2ktransport

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	goed2k "github.com/asdfgh129/gobitmule/internal/ed2k"
	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

// Search-originated resources carry their observed peers; the adapter must
// forward them to the engine before AddLink's own source discovery.
func TestOpenPassesSourceHintsToEngine(t *testing.T) {
	h, _ := completedHandle(t, []byte("0123456789abcdef"))
	eng := &fakeEngine{handle: h}
	dl := newGoed2kDownloaderWithFactory(
		Goed2kConfig{OutputDir: t.TempDir()},
		func() (engine, error) { return eng, nil },
	)
	r := resumeResource(strings.Repeat("ab", 16))
	r.Identity.ED2KSources = []string{"117.1.0.1:4662", "117.1.0.2:4662"}
	reader, _, err := dl.Open(context.Background(), r)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = reader.Close()
	if len(eng.addedPeers) != 2 || eng.addedPeers[0] != "117.1.0.1:4662" {
		t.Fatalf("engine got peers %v, want the two search hints", eng.addedPeers)
	}
}

// A bitmap from another output directory (or a deleted file) must not be
// replayed as "complete" over a fresh empty file — that is the
// "ed2k read truncated at 0" failure seen when re-adding a completed task.
func TestDropStaleTransferResumeKeepsIdentity(t *testing.T) {
	hashHex := strings.Repeat("AB", 16)
	hash := protocol.MustHashFromString(hashHex)
	otherHash := protocol.MustHashFromString("11111111111111111111111111111111")
	userHash := protocol.MustHashFromString("0123456789ABCDEF0123456789ABCDEF")
	bits := protocol.NewBitField(2)
	bits.SetAll()
	wantPath := filepath.Join(t.TempDir(), "resume.bin")
	statePath := filepath.Join(t.TempDir(), strings.ToLower(hashHex)+".json")
	store := goed2k.NewFileClientStateStore(statePath)
	state := &goed2k.ClientState{
		UserHash: userHash,
		Transfers: []goed2k.ClientTransferState{
			{Hash: hash, Size: 16, TargetPath: filepath.Join(t.TempDir(), "old", "resume.bin"),
				ResumeData: &protocol.TransferResumeData{Pieces: bits}},
			{Hash: otherHash, Size: 16, TargetPath: filepath.Join(t.TempDir(), "other.bin")},
		},
	}
	if err := store.Save(state); err != nil {
		t.Fatalf("Save: %v", err)
	}
	dropStaleTransferResume(statePath, hashHex, wantPath, 16, nil)

	got, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !got.UserHash.Equal(userHash) {
		t.Fatalf("user hash changed after cleanup: %s", got.UserHash)
	}
	if len(got.Transfers) != 1 || !got.Transfers[0].Hash.Equal(otherHash) {
		t.Fatalf("remaining transfers = %+v, want only the unrelated one", got.Transfers)
	}
}

func TestDropStaleTransferResumeKeepsMatchingFile(t *testing.T) {
	hashHex := strings.Repeat("CD", 16)
	hash := protocol.MustHashFromString(hashHex)
	wantPath := filepath.Join(t.TempDir(), "resume.bin")
	if err := os.WriteFile(wantPath, make([]byte, 16), 0o644); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(t.TempDir(), strings.ToLower(hashHex)+".json")
	store := goed2k.NewFileClientStateStore(statePath)
	if err := store.Save(&goed2k.ClientState{
		Transfers: []goed2k.ClientTransferState{{Hash: hash, Size: 16, TargetPath: wantPath}},
	}); err != nil {
		t.Fatal(err)
	}
	dropStaleTransferResume(statePath, hashHex, wantPath, 16, nil)
	got, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Transfers) != 1 {
		t.Fatalf("matching resume was dropped: %+v", got.Transfers)
	}
}

// The Resource still carries the escaped ed2k:// name, while the engine wrote
// the decoded one. Stat'ing the escaped spelling must not discard the bitmap.
func TestDropStaleTransferResumeAcceptsEscapedName(t *testing.T) {
	hashHex := strings.Repeat("EF", 16)
	hash := protocol.MustHashFromString(hashHex)
	dir := t.TempDir()
	decodedPath := filepath.Join(dir, "resume file.bin")
	if err := os.WriteFile(decodedPath, make([]byte, 16), 0o644); err != nil {
		t.Fatal(err)
	}
	escapedPath := filepath.Join(dir, "resume%20file.bin")
	statePath := filepath.Join(dir, strings.ToLower(hashHex)+".json")
	store := goed2k.NewFileClientStateStore(statePath)
	if err := store.Save(&goed2k.ClientState{
		Transfers: []goed2k.ClientTransferState{{Hash: hash, Size: 16, TargetPath: decodedPath}},
	}); err != nil {
		t.Fatal(err)
	}
	dropStaleTransferResume(statePath, hashHex, escapedPath, 16, nil)
	got, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Transfers) != 1 {
		t.Fatalf("resume dropped because of URL-escaped name: %+v", got.Transfers)
	}
}
