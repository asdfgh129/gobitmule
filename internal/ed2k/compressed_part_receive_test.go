package goed2k

import (
	"bytes"
	"math/rand"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/ed2k/data"
	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
	clientproto "github.com/asdfgh129/gobitmule/internal/ed2k/protocol/client"
)

// A real eMule peer compresses a whole 190KiB block into one CompressedPart
// frame and lets TCP split it: the frame header arrives first, then the
// compressed payload over several reads. The receiver must reconstruct the
// compressed payload from the leftover stream bytes, decompress it, and hand the
// raw block to the writer. This is the exact shape observed on the wire
// ("<- CompressedPart32 0 len=25888") that used to end in "disconnect code=11".
func TestCompressedPartCompletesBlockAcrossReads(t *testing.T) {
	const totalSize = 190 * 1024
	session := NewSession(NewSettings())
	transfer, err := NewTransfer(session, AddTransferParams{
		Hash:       protocol.MustHashFromString("26DFB3060428ACECE9EC8864DE7126AE"),
		CreateTime: CurrentTime(),
		Size:       totalSize,
	})
	if err != nil {
		t.Fatalf("NewTransfer: %v", err)
	}

	pc := NewPeerConnection(session, protocol.Endpoint{}, transfer, nil)
	block := data.NewPieceBlock(0, 0)
	pc.downloadQueue = append(pc.downloadQueue, NewPendingBlock(block, totalSize))
	transfer.picker.DownloadPiece(0)
	transfer.picker.MarkAsDownloading(block, nil)

	raw := bytes.Repeat([]byte{0x2C}, totalSize)
	zipped := compressForTest(t, raw)

	part := clientproto.CompressedPart32{
		Hash:             transfer.GetHash(),
		BeginOffset:      0,
		CompressedLength: uint32(len(zipped)),
	}
	frame, _, err := pc.combiner.PackPayload("client.CompressedPart32", &part, zipped)
	if err != nil {
		t.Fatalf("pack compressed part: %v", err)
	}

	// Feed the frame in 16KiB reads, exactly like Connection.DoRead.
	for off := 0; off < len(frame); off += 16 * 1024 {
		end := off + 16*1024
		if end > len(frame) {
			end = len(frame)
		}
		pc.AppendIncoming(frame[off:end])
		if pc.transferringData {
			pc.ReceivePendingData()
		} else if err := pc.ProcessIncoming(); err != nil {
			t.Fatalf("ProcessIncoming at %d: %v", off, err)
		}
	}

	if code := pc.DisconnectCode(); code == IOException {
		t.Fatalf("compressed block was rejected with IOException (received=%d want=%d)",
			pc.downloadQueue[0].Received, pc.downloadQueue[0].DataSize)
	}
	if n := len(session.diskTasks); n != 1 {
		t.Fatalf("disk write tasks = %d, want 1 (compressed block never reached the writer)", n)
	}
	task := session.diskTasks[0]
	if task.transfer != transfer {
		t.Fatal("disk task was queued for the wrong transfer")
	}
}

// A block that does not compress into one frame is split by the sender into
// <=10 KiB compressed frames, each repeating the same total compressed length
// (eMule CUpDownClient::CreatePackedPackets). The receiver used to skip the
// "wait for the rest" branch for compressed blocks, so the first frame ended in
// CompleteBlock -> "block commit incomplete" -> Close(IOException). Every real
// source therefore died after ~10 KiB, which is what the wire log showed as
// "disconnect code=11" right after each compressed part.
func TestCompressedPartWaitsForAllFrames(t *testing.T) {
	const totalSize = 190 * 1024
	session := NewSession(NewSettings())
	transfer, err := NewTransfer(session, AddTransferParams{
		Hash:       protocol.MustHashFromString("26DFB3060428ACECE9EC8864DE7126AE"),
		CreateTime: CurrentTime(),
		Size:       totalSize,
	})
	if err != nil {
		t.Fatalf("NewTransfer: %v", err)
	}
	pc := NewPeerConnection(session, protocol.Endpoint{}, transfer, nil)
	block := data.NewPieceBlock(0, 0)
	pc.downloadQueue = append(pc.downloadQueue, NewPendingBlock(block, totalSize))
	transfer.picker.DownloadPiece(0)
	transfer.picker.MarkAsDownloading(block, nil)

	// ISO-like payload: repetitive enough to compress well below the block size,
	// but not so repetitive that it fits one 10 KiB frame. eMule only switches
	// to CompressedPart when the result is smaller than the block, so the
	// fixture must keep that invariant too.
	raw := make([]byte, totalSize)
	rnd := rand.New(rand.NewSource(7))
	if _, err := rnd.Read(raw); err != nil {
		t.Fatalf("fill payload: %v", err)
	}
	for i := 0; i < len(raw); i++ {
		if i%1024 < 512 {
			raw[i] = 0
		}
	}
	zipped := compressForTest(t, raw)
	if len(zipped) <= 10240 {
		t.Fatalf("fixture compressed to %d bytes, need > 10240 to force two frames", len(zipped))
	}
	first, rest := zipped[:10240], zipped[10240:]

	// eMule never puts more than 10240 compressed bytes in one frame, so drive
	// the receiver the way the wire does: one frame per fragment.
	send := func(payload []byte) {
		part := clientproto.CompressedPart32{
			Hash:             transfer.GetHash(),
			BeginOffset:      0,
			CompressedLength: uint32(len(zipped)),
		}
		frame, _, err := pc.combiner.PackPayload("client.CompressedPart32", &part, payload)
		if err != nil {
			t.Fatalf("pack frame: %v", err)
		}
		pc.AppendIncoming(frame)
		pc.ProcessIncoming() //nolint:errcheck // disconnect code is asserted below
		if pc.transferringData {
			pc.ReceivePendingData()
		}
	}

	send(first)
	if code := pc.DisconnectCode(); code == IOException {
		t.Fatal("connection dropped after the first compressed frame (block commit incomplete)")
	}
	if n := len(session.diskTasks); n != 0 {
		t.Fatalf("disk writes after one frame = %d, want 0", n)
	}

	for off := 0; off < len(rest); off += 10240 {
		end := off + 10240
		if end > len(rest) {
			end = len(rest)
		}
		send(rest[off:end])
	}
	if code := pc.DisconnectCode(); code == IOException {
		t.Fatal("connection dropped while reassembling compressed frames")
	}
	if n := len(session.diskTasks); n != 1 {
		t.Fatalf("disk write tasks = %d, want 1 (compressed block never reached the writer)", n)
	}
}
