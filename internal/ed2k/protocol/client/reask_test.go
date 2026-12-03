package client

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

func TestUDPReaskFilePing(t *testing.T) {
	hash := protocol.MustHashFromString("86C5B709D0FC796297824BF534F19245")
	got := UDPReaskFilePing(hash)
	if len(got) != 18 {
		t.Fatalf("reask ping length = %d, want 18", len(got))
	}
	if got[0] != protocol.EdonkeyHeader || got[1] != OpReaskFilePing {
		t.Fatalf("reask header = %x %x", got[0], got[1])
	}
	var body bytes.Buffer
	_ = protocol.WriteHash(&body, hash)
	if !bytes.Equal(got[2:], body.Bytes()) {
		t.Fatalf("reask body = %x, want %x", got[2:], body.Bytes())
	}
}

func TestParseUDPReaskAck(t *testing.T) {
	ack := []byte{protocol.EdonkeyHeader, OpReaskAck, 0x00, 0x00, 0x07, 0x00}
	rank, ok := ParseUDPReaskAck(ack)
	if !ok || rank != 7 {
		t.Fatalf("rank = %d ok=%t, want 7 true", rank, ok)
	}
	// UDPVer>3 peers prefix a part-status bitmap; the rank remains last.
	withStatus := []byte{protocol.EdonkeyHeader, OpReaskAck, 0x01, 0x02, 0x03, 0x04, 0x2a, 0x01}
	rank, ok = ParseUDPReaskAck(withStatus)
	if !ok || rank != 298 {
		t.Fatalf("rank with status = %d ok=%t, want 298 true", rank, ok)
	}
	if _, ok := ParseUDPReaskAck([]byte{protocol.EdonkeyHeader, 0x99, 0x01, 0x00}); ok {
		t.Fatal("non-ACK opcode must not parse as a reask ack")
	}
	if !IsUDPQueueFull([]byte{protocol.EdonkeyHeader, OpQueueFull}) {
		t.Fatal("OP_QUEUEFULL not recognised")
	}
}

func TestUDPReaskAckLittleEndian(t *testing.T) {
	ack := make([]byte, 4)
	ack[0], ack[1] = protocol.EdonkeyHeader, OpReaskAck
	binary.LittleEndian.PutUint16(ack[2:], 512)
	if rank, ok := ParseUDPReaskAck(ack); !ok || rank != 512 {
		t.Fatalf("rank = %d ok=%t, want 512", rank, ok)
	}
}
