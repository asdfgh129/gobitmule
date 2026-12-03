package api

import (
	"context"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/core"
)

type fakeLocalBitfieldProvider struct {
	calledHash string
	snapshot   LocalBitfieldSnapshot
	ok         bool
}

func (f *fakeLocalBitfieldProvider) TaskLocalBitfield(_ context.Context, hash string) (LocalBitfieldSnapshot, bool) {
	f.calledHash = hash
	return f.snapshot, f.ok
}

func TestEnrichLocalBitfieldFromEngine(t *testing.T) {
	const hash = "7221BFD00304905F4C282A1FBB5E9586"
	p := &fakeLocalBitfieldProvider{snapshot: LocalBitfieldSnapshot{
		Hex: "f0", ActiveHex: "30", Total: 8, Have: 4, PieceLength: 9728000,
	}, ok: true}
	s := &Server{bitfield: p}
	d := &core.TaskDetail{
		Task:        core.Task{Input: "ed2k://|file|name|1234|" + hash + "|/"},
		Bitfield:    "00",
		NumPieces:   1,
		PieceLength: 4194304,
	}
	s.enrichLocalBitfield(context.Background(), d)
	if p.calledHash != hash {
		t.Fatalf("provider hash = %q, want %q", p.calledHash, hash)
	}
	if d.Bitfield != "f0" || d.ActiveBitfield != "30" || d.NumPieces != 8 ||
		d.ChunksVerified != 4 || d.PieceLength != 9728000 {
		t.Fatalf("detail not enriched: %+v", d)
	}
}

func TestEnrichLocalBitfieldKeepsChunksWhenNoEngine(t *testing.T) {
	const hash = "7221BFD00304905F4C282A1FBB5E9586"
	p := &fakeLocalBitfieldProvider{ok: false}
	s := &Server{bitfield: p}
	d := &core.TaskDetail{
		Task:        core.Task{Input: "ed2k://|file|name|1234|" + hash + "|/"},
		Bitfield:    "00",
		NumPieces:   1,
		PieceLength: 4194304,
	}
	s.enrichLocalBitfield(context.Background(), d)
	if d.Bitfield != "00" || d.NumPieces != 1 || d.PieceLength != 4194304 {
		t.Fatalf("detail should keep chunk bitfield: %+v", d)
	}
}
