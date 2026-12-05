package goed2k

// Peer-to-peer UDP reask. eMule (CUpDownClient::UDPReaskForDownload) keeps a
// queued source's position warm with OP_REASKFILEPING when the TCP connection
// is closed: the uploader answers with OP_REASKACK carrying the current rank.
// Without it our only option after an idle TCP close was a full Hello / Secure
// Ident / FileRequest / FileStatus / HashSet round trip, which put the task at
// the back of the remote queue and looked like a connect/disconnect loop.

import (
	"net"

	clientproto "github.com/asdfgh129/gobitmule/internal/ed2k/protocol/client"
)

// eMule reasks at most once per source per 30-60s window. 60s stays well
// inside its queue lifetime while avoiding a datagram storm on large source
// pools.
const udpReaskIntervalMS = int64(60000)

// reaskMu guards Peer.QueueRank / Peer.LastReask, which are read on the UDP
// receive loop and written from the transfer tick.
func (s *Session) initUDPReask() {
	// eMule receives peer reask acks on CClientUDPSocket (GetUDPPort), not
	// on the server UDP socket.
	if s.clientUDP == nil {
		return
	}
	s.clientUDP.SetReaskAckHandler(s.onUDPReaskAck)
}

func (s *Session) onUDPReaskAck(addr string, rank uint16) {
	s.reaskMu.Lock()
	defer s.reaskMu.Unlock()
	for _, t := range s.snapshotTransfers() {
		if t == nil {
			continue
		}
		for i := range t.policy.peers {
			p := &t.policy.peers[i]
			if p.Endpoint.String() != addr {
				continue
			}
			p.QueueRank = rank
			// A rank near the front means a slot may open soon. Make the
			// source connectable on the next tick instead of waiting for the
			// exponential backoff left over from the previous TCP close.
			if rank > 0 && rank <= 20 {
				p.NextConnection = CurrentTime()
			}
			debugPeerf("udp reask <- %s rank=%d hash=%s", addr, rank, t.hash.String())
			return
		}
	}
}

func (t *Transfer) maybeUDPReask(now int64) {
	if t == nil || t.session == nil || t.session.clientUDP == nil {
		return
	}
	s := t.session
	s.reaskMu.Lock()
	defer s.reaskMu.Unlock()
	for i := range t.policy.peers {
		p := &t.policy.peers[i]
		// eMule only reasks a client whose TCP socket is closed. A live
		// connection already delivers QueueRanking updates; duplicating them
		// over UDP would waste datagrams and could confuse the uploader.
		if p.Connection != nil || p.QueueRank == 0 || p.UDPPort == 0 || p.UDPVer == 0 {
			continue
		}
		if p.LastReask > 0 && now-p.LastReask < udpReaskIntervalMS {
			continue
		}
		p.LastReask = now
		ip := net.ParseIP(IP2String(p.Endpoint.IP())).To4()
		if ip == nil {
			continue
		}
		addr := &net.UDPAddr{IP: ip, Port: int(p.UDPPort)}
		if s.clientUDP.SendToPeer(addr, clientproto.UDPReaskFilePing(t.hash)) {
			debugPeerf("udp reask -> %s rank=%d hash=%s", addr.String(), p.QueueRank, t.hash.String())
		}
	}
}
