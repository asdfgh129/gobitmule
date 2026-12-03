package goed2k

import "testing"

func TestPiecePickerDownloadingBitField(t *testing.T) {
	picker := NewPiecePicker(4, 1)
	picker.WeHave(0)
	picker.DownloadPiece(2)

	bits := picker.DownloadingBitField()
	if got := bits.Len(); got != 4 {
		t.Fatalf("bit length = %d, want 4", got)
	}
	if got := bits.Count(); got != 1 {
		t.Fatalf("active count = %d, want 1", got)
	}
	if bits.GetBit(0) || !bits.GetBit(2) || bits.GetBit(1) || bits.GetBit(3) {
		t.Fatalf("active bitmap wrong: %s", bits.HexString())
	}
}
