package goed2k

import (
	"net"
	"testing"
	"time"

	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
	kadproto "github.com/asdfgh129/gobitmule/internal/ed2k/protocol/kad"
)

// eMule multiplexes KAD2 and peer UDP on CClientUDPSocket; server UDP uses a
// separate socket. The demux is shared by both socket modes, so verify that a
// KAD marker is routed to KAD and a server packet stays on the server path.
func TestServerUDPDispatchesKadDatagrams(t *testing.T) {
	u := NewServerUDP()
	if err := u.Start(0); err != nil {
		t.Fatalf("start server udp: %v", err)
	}
	defer u.Close()
	conn := u.Conn()
	if conn == nil {
		t.Fatal("server udp socket is nil")
	}
	peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("peer socket: %v", err)
	}
	defer peer.Close()
	target := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: u.UDPPort()}

	got := make(chan byte, 4)
	u.SetKadHandler(func(datagram []byte, _ *net.UDPAddr) { got <- datagram[0] })
	for _, marker := range []byte{protocol.KademliaHeader, 0x00, 0x02} {
		if _, err := peer.WriteToUDP([]byte{marker, 0x01, 0x02}, target); err != nil {
			t.Fatalf("send kad marker 0x%02x: %v", marker, err)
		}
	}
	for i := 0; i < 3; i++ {
		select {
		case marker := <-got:
			if marker != protocol.KademliaHeader && marker != 0x00 && marker != 0x02 {
				t.Fatalf("unexpected kad marker 0x%02x", marker)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("kad datagram %d not dispatched", i+1)
		}
	}

	// A server datagram must stay on the server path, not reach KAD2.
	if _, err := peer.WriteToUDP([]byte{protocol.EdonkeyHeader, 0x99}, target); err != nil {
		t.Fatalf("send server datagram: %v", err)
	}
	select {
	case marker := <-got:
		t.Fatalf("server datagram leaked to kad handler: 0x%02x", marker)
	case <-time.After(150 * time.Millisecond):
	}
	if stats := u.TrafficStats(); len(stats.AnswerOpcodes) == 0 {
		t.Fatal("server datagram was not parsed by the server receive path")
	}
}

func TestDHTTrackerSharesServerUDPSocket(t *testing.T) {
	u := NewServerUDP()
	if err := u.Start(0); err != nil {
		t.Fatalf("start server udp: %v", err)
	}
	defer u.Close()
	port := u.UDPPort()
	conn := u.Conn()

	tracker := NewDHTTracker(port, time.Second)
	if err := tracker.AttachUDPConn(conn); err != nil {
		t.Fatalf("attach shared socket: %v", err)
	}
	if err := tracker.Start(); err != nil {
		t.Fatalf("start attached tracker: %v", err)
	}
	if got := tracker.ListenPort(); got != port {
		t.Fatalf("kad listen port = %d, want shared port %d", got, port)
	}
	tracker.Close()
	if got := u.UDPPort(); got != port {
		t.Fatalf("tracker closed the shared socket: port now %d", got)
	}
}

// End-to-end: a KAD request arriving on the shared eD2k UDP port must be
// decoded and answered by the tracker over that same socket.
func TestDHTTrackerProcessesDatagramsFromSharedSocket(t *testing.T) {
	u := NewServerUDP()
	if err := u.Start(0); err != nil {
		t.Fatalf("start server udp: %v", err)
	}
	defer u.Close()
	tracker := NewDHTTracker(u.UDPPort(), time.Second)
	if err := tracker.AttachUDPConn(u.Conn()); err != nil {
		t.Fatalf("attach shared socket: %v", err)
	}
	u.SetKadHandler(tracker.HandleDatagram)
	if err := tracker.Start(); err != nil {
		t.Fatalf("start attached tracker: %v", err)
	}
	defer tracker.Close()

	peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("peer socket: %v", err)
	}
	defer peer.Close()
	request, err := tracker.combiner.Pack(kadproto.BootstrapReq{})
	if err != nil {
		t.Fatalf("pack bootstrap request: %v", err)
	}
	target := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: u.UDPPort()}
	if _, err := peer.WriteToUDP(request, target); err != nil {
		t.Fatalf("send bootstrap request: %v", err)
	}
	buf := make([]byte, 2048)
	_ = peer.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, _, err := peer.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("no kad answer on shared socket: %v", err)
	}
	opcode, _, err := tracker.combiner.Unpack(buf[:n])
	if err != nil {
		t.Fatalf("decode kad answer: %v", err)
	}
	if opcode != kadproto.BootstrapResOp {
		t.Fatalf("kad answer opcode = 0x%02x, want bootstrap response", opcode)
	}
}

// eMule CClientUDPSocket (GetUDPPort) and CUDPSocket (ServerUDPPort) are
// distinct sockets. The project must not collapse them onto one port: server
// answers go to the server socket's source port, while peers and KAD expect
// the advertised UDP port.
func TestSessionBindsSeparateServerAndClientUDPPorts(t *testing.T) {
	st := NewSettings()
	st.ListenPort = 0 // ephemeral TCP listener; this test only cares about UDP
	st.UDPPort = 0
	st.ServerUDPPort = 0 // eMule default: random server UDP port
	s := NewSession(st)
	defer s.CloseListener()

	// Reserve a free port for the advertised client UDP socket. The server
	// socket stays on a random port, exactly like eMule INI -1/0xFFFF.
	probe, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("reserve udp port: %v", err)
	}
	clientPort := probe.LocalAddr().(*net.UDPAddr).Port
	_ = probe.Close()

	s.settings.UDPPort = clientPort
	if err := s.Listen(); err != nil {
		t.Fatalf("session listen: %v", err)
	}
	serverPort := s.serverUDP.UDPPort()
	gotClientPort := s.clientUDP.UDPPort()
	if serverPort == 0 || gotClientPort == 0 {
		t.Fatalf("udp sockets not bound: server=%d client=%d", serverPort, gotClientPort)
	}
	if serverPort == gotClientPort {
		t.Fatalf("server and client UDP share port %d; eMule uses two sockets", serverPort)
	}
	if gotClientPort != clientPort {
		t.Fatalf("client udp port = %d, want configured %d", gotClientPort, clientPort)
	}
}
