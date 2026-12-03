package goed2k

import (
	"testing"

	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

func reaskTestTransfer(t *testing.T, s *Session) (*Transfer, *Peer) {
	t.Helper()
	hash := protocol.MustHashFromString("86C5B709D0FC796297824BF534F19245")
	tr := &Transfer{hash: hash, session: s, policy: NewPolicy(nil)}
	tr.policy.transfer = tr
	// Endpoint stores IPv4 in little-endian int32: 127.0.0.1 is 0x0100007f.
	ep := protocol.NewEndpoint(0x0100007f, 4662)
	p := NewPeerWithSource(ep, true, 0)
	p.UDPPort = 4662
	p.UDPVer = 4
	p.QueueRank = 12
	tr.policy.peers = append(tr.policy.peers, p)
	s.transfers[hash] = tr
	return tr, &tr.policy.peers[0]
}

// eMule only reasks a client whose TCP socket is closed, and only when the
// HelloAnswer advertised a usable UDP port/version and a queue rank exists.
func TestMaybeUDPReaskStateGates(t *testing.T) {
	s := NewSession(NewSettings())
	tr, peer := reaskTestTransfer(t, s)
	now := CurrentTime()

	peer.Connection = &PeerConnection{}
	tr.maybeUDPReask(now)
	if peer.LastReask != 0 {
		t.Fatal("live TCP connection must not be reasked over UDP")
	}
	peer.Connection = nil

	peer.QueueRank = 0
	tr.maybeUDPReask(now)
	if peer.LastReask != 0 {
		t.Fatal("source that was never queued must not be reasked")
	}
	peer.QueueRank = 12

	peer.UDPPort = 0
	tr.maybeUDPReask(now)
	if peer.LastReask != 0 {
		t.Fatal("source without a client UDP port must not be reasked")
	}
	peer.UDPPort = 4662

	tr.maybeUDPReask(now)
	if peer.LastReask != now {
		t.Fatalf("LastReask = %d, want %d", peer.LastReask, now)
	}
	tr.maybeUDPReask(now + Seconds(30))
	if peer.LastReask != now {
		t.Fatal("reask interval must not be shortened by every tick")
	}
	tr.maybeUDPReask(now + udpReaskIntervalMS + 1)
	if peer.LastReask != now+udpReaskIntervalMS+1 {
		t.Fatal("reask must fire again after the interval")
	}
}

func TestUDPReaskAckUpdatesQueueRank(t *testing.T) {
	s := NewSession(NewSettings())
	_, peer := reaskTestTransfer(t, s)
	peer.QueueRank = 700
	peer.NextConnection = CurrentTime() + Seconds(3600)

	s.onUDPReaskAck("127.0.0.1:4662", 9)
	if peer.QueueRank != 9 {
		t.Fatalf("QueueRank = %d, want 9 (endpoint=%s transfers=%d)", peer.QueueRank, peer.Endpoint.String(), len(s.transfers))
	}
	if peer.NextConnection > CurrentTime() {
		t.Fatal("a rank near the front must make the source connectable immediately")
	}

	s.onUDPReaskAck("127.0.0.1:9999", 1)
	if peer.QueueRank != 9 {
		t.Fatal("unknown endpoint must not change queue rank")
	}
}
