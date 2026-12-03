package goed2k

import (
	"testing"

	"github.com/asdfgh129/gobitmule/internal/ed2k/data"
	clientproto "github.com/asdfgh129/gobitmule/internal/ed2k/protocol/client"
)

// eMule keeps a client socket for CONNECTION_TIMEOUT (40s) of receive silence,
// and 4x that once it is downloading. The old 5s generic timeout closed peers
// right after Secure Ident, before FileAnswer/QueueRanking could arrive.
func TestReceiveIdleTimeoutMatchesEMule(t *testing.T) {
	pc := &PeerConnection{session: NewSession(NewSettings()), transfer: &Transfer{}}
	if got := pc.receiveIdleTimeoutMS(); got != emuleConnectionTimeoutMS {
		t.Fatalf("idle timeout = %dms, want %dms", got, emuleConnectionTimeoutMS)
	}

	pc.HandleQueueRanking(&clientproto.QueueRanking{Rank: 262})
	if got := pc.receiveIdleTimeoutMS(); got != queuedSourceIdleTimeoutMS {
		t.Fatalf("queued idle timeout = %dms, want %dms", got, queuedSourceIdleTimeoutMS)
	}
	if got := pc.GetInfo().State; got != "queued" {
		t.Fatalf("queued source state = %q, want queued", got)
	}

	// Downloading raises the socket timeout to CONNECTION_TIMEOUT*4 in eMule.
	pc.transferringData = true
	if got := pc.receiveIdleTimeoutMS(); got != emuleDownloadTimeoutMS {
		t.Fatalf("active download idle timeout = %dms, want %dms", got, emuleDownloadTimeoutMS)
	}
}

// A queued source with no block in flight must not inherit the 40s handshake
// window; OP_ACCEPTUPLOAD can take minutes to arrive.
func TestQueuedSourceWithoutTransferKeepsLongWindow(t *testing.T) {
	pc := &PeerConnection{session: NewSession(NewSettings())}
	pc.remoteQueueRank = 1
	if got := pc.receiveIdleTimeoutMS(); got != queuedSourceIdleTimeoutMS {
		t.Fatalf("queued idle timeout = %dms, want %dms", got, queuedSourceIdleTimeoutMS)
	}
}

// eMule's CheckDownloadTimeout triggers at DOWNLOADTIMEOUT (100s) and only
// returns the client to DS_ONQUEUE. It must never be mistaken for a reason to
// drop the TCP connection.
func TestStalledBlockRequestUsesEMuleWindow(t *testing.T) {
	pc := &PeerConnection{
		session:  NewSession(NewSettings()),
		transfer: &Transfer{},
		downloadQueue: []PendingBlock{
			NewPendingBlock(data.NewPieceBlock(0, 0), 10240),
		},
	}
	now := CurrentTime()
	pc.downloadQueue[0].CreateTime = now - (emuleStalledBlockTimeoutMS - 1000)
	if pc.hasStalledDownloadRequest(now) {
		t.Fatal("block stalled for 99s must not be treated as stalled")
	}
	pc.downloadQueue[0].CreateTime = now - emuleStalledBlockTimeoutMS
	if !pc.hasStalledDownloadRequest(now) {
		t.Fatal("block stalled for 100s must be treated as stalled")
	}
}
