package security

import (
	"context"
	"net"
	"net/netip"
	"testing"
)

// DialDataContext's success path must actually dial the validated address.
// A local TCP listener gives a real endpoint without any external network.
func TestDialDataContextConnectsValidatedAddress(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skipf("no loopback TCP: %v", err)
	}
	defer ln.Close()
	addr := ln.Addr().(*net.TCPAddr)

	// The dev guard permits loopback; the control IP is pinned to the listener.
	cfg := productionGuard().cfg
	cfg.AllowLoopbackForDev = true
	g := NewSSRFGuard(cfg)
	conn, err := g.DialDataContext(context.Background(),
		net.JoinHostPort("127.0.0.1", itoa(addr.Port)), netip.MustParseAddr("127.0.0.1"))
	if err != nil {
		t.Fatalf("DialDataContext: %v", err)
	}
	_ = conn.Close()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
