package goed2k

import (
	"testing"

	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

// Regression for "the source pool dried up and only a daemon restart brought it
// back": once a quarantine fully elapsed, the next silent handshake failure must
// restart the escalation at one strike instead of stacking on the old count.
func TestDeadSourceCooldownDecaysAfterExpiry(t *testing.T) {
	peer := NewPeer(protocol.NewEndpoint(0x04030201, 4662))
	conn := &PeerConnection{peerInfo: &peer, connectStarted: CurrentTime() - Seconds(5)}

	conn.markDeadSourceIfNeeded(EndOfStream)
	if peer.DeadStrikes != 1 {
		t.Fatalf("first strike = %d, want 1", peer.DeadStrikes)
	}

	// Pretend the whole 2-minute quarantine elapsed and the source failed again.
	peer.DeadUntil = CurrentTime() - 1
	conn.connectStarted = CurrentTime() - Seconds(5)
	conn.markDeadSourceIfNeeded(EndOfStream)
	if peer.DeadStrikes != 1 {
		t.Fatalf("strikes stayed elevated across an expired quarantine: %d, want 1", peer.DeadStrikes)
	}
}

// The cooldown must be capped: 120s * N with unbounded N turns a multi-day
// download into hours of quarantine per source.
func TestDeadSourceCooldownStrikesAreCapped(t *testing.T) {
	peer := NewPeer(protocol.NewEndpoint(0x04030201, 4662))
	conn := &PeerConnection{peerInfo: &peer, connectStarted: CurrentTime() - Seconds(5)}
	peer.DeadStrikes = deadSourceMaxStrikes
	peer.DeadUntil = CurrentTime() + Seconds(3600) // not expired yet: no decay

	conn.markDeadSourceIfNeeded(EndOfStream)
	if peer.DeadStrikes != deadSourceMaxStrikes {
		t.Fatalf("strikes = %d, want cap %d", peer.DeadStrikes, deadSourceMaxStrikes)
	}
	if maxWait := Seconds(int64(deadSourceCooldownStep * deadSourceMaxStrikes)); peer.DeadUntil < CurrentTime()+maxWait-Seconds(1) {
		t.Fatalf("cooldown %d below capped step", peer.DeadUntil)
	}
}

// NextConnection is a future deadline. A stale past deadline (e.g. loaded from a
// resume file) must not remove the source from the rotation forever.
func TestPolicyKeepsSourceWhoseWaitDeadlinePassed(t *testing.T) {
	now := CurrentTime()
	peer := NewPeerWithSource(protocol.NewEndpoint(0x04030201, 4662), true, int(PeerDHT))
	peer.NextConnection = now - Seconds(60)
	p := &Policy{peers: []Peer{peer}}

	if got := p.FindConnectCandidate(now); got == nil {
		t.Fatal("source with an elapsed NextConnection deadline was skipped")
	}

	peer.NextConnection = now + Seconds(60)
	p = &Policy{peers: []Peer{peer}}
	if got := p.FindConnectCandidate(now); got != nil {
		t.Fatalf("source with a future NextConnection deadline was selected: %+v", got)
	}
}

// FailCount above the hard limit made a source permanently unconnectable until
// the process restarted. An expired quarantine must hand the strike budget back.
func TestPolicyReleasesFailCountAfterQuarantineExpires(t *testing.T) {
	now := CurrentTime()
	peer := NewPeerWithSource(protocol.NewEndpoint(0x04030201, 4662), true, int(PeerDHT))
	peer.FailCount = 12
	peer.DeadUntil = now - Seconds(1)
	p := &Policy{peers: []Peer{peer}}

	got := p.FindConnectCandidate(now)
	if got == nil {
		t.Fatal("source stayed excluded after its quarantine expired")
	}
	if got.FailCount != 0 {
		t.Fatalf("fail count = %d, want reset to 0", got.FailCount)
	}
}
