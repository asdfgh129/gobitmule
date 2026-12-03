package client

// Peer-to-peer UDP reask packets (eMule CClientUDPSocket). These opcodes are
// distinct from the server UDP opcodes even though eMule sends both through
// the same local UDP port: 0x90 means OP_REASKFILEPING from a peer and
// OP_GLOBSEARCHREQ3 from a server. The source address disambiguates them.

import (
	"bytes"
	"encoding/binary"

	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

const (
	OpReaskFilePing byte = 0x90
	OpReaskAck      byte = 0x91
	OpQueueFull     byte = 0x93
)

// UDPReaskFilePing packs OP_REASKFILEPING as <E3 90><hash16>. eMule reads the
// hash first and only reads the optional part-status/complete-source fields
// when the sender advertises UDPVer>2/3, so the 18-byte form is understood by
// every version and keeps the datagram small enough to avoid fragmentation.
func UDPReaskFilePing(hash protocol.Hash) []byte {
	body := new(bytes.Buffer)
	_ = protocol.WriteHash(body, hash)
	return append([]byte{protocol.EdonkeyHeader, OpReaskFilePing}, body.Bytes()...)
}

// ParseUDPReaskAck extracts the trailing uint16 queue rank from OP_REASKACK.
// UDPVer>3 uploaders prefix a part-status bitmap, but the rank is always the
// last field (CClientUDPSocket.cpp: ReadUInt16 after ProcessFileStatus).
func ParseUDPReaskAck(datagram []byte) (uint16, bool) {
	if len(datagram) < 4 || datagram[0] != protocol.EdonkeyHeader || datagram[1] != OpReaskAck {
		return 0, false
	}
	return binary.LittleEndian.Uint16(datagram[len(datagram)-2:]), true
}

// IsUDPQueueFull reports OP_QUEUEFULL, which eMule sends when its upload queue
// is full instead of a rank. We treat it as rank 0 plus a longer backoff.
func IsUDPQueueFull(datagram []byte) bool {
	return len(datagram) >= 2 && datagram[0] == protocol.EdonkeyHeader && datagram[1] == OpQueueFull
}
