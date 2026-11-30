package security

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"testing"
	"time"
)

// A resolver that always fails deterministically covers Check's DNS-error
// branch without depending on the machine's real DNS or internet access.
func failingResolver() *net.Resolver {
	return &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("forced DNS failure")
	}}
}

func TestSSRFCheckDNSFailure(t *testing.T) {
	g := NewDevGuard()
	g.res = failingResolver()
	err := g.Check(context.Background(), "http://does-not-exist.example/x")
	if err == nil {
		t.Fatal("DNS lookup failure must be reported")
	}
}

func TestSSRFDialContextBranches(t *testing.T) {
	g := NewDevGuard()
	ctx := context.Background()

	// Malformed address: SplitHostPort fails before any pin lookup.
	if _, err := g.DialContext(ctx, "tcp", "no-colon-address"); err == nil {
		t.Fatal("malformed address must fail")
	}

	// Unpinned address triggers the retry-Check path. The public IP with a
	// non-allowlisted port fails Check, so the retry returns that error.
	if _, err := g.DialContext(ctx, "tcp", "8.8.8.8:65000"); err == nil {
		t.Fatal("unpinned address with failing Check must fail")
	}

	// A pinned address whose dial fails reaches the lastErr path.
	port := "1" // privileged port with no listener on normal machines
	g.mu.Lock()
	g.pinned[net.JoinHostPort("127.0.0.1", port)] = []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	g.mu.Unlock()
	if _, err := g.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", port)); err == nil {
		t.Fatal("pinned but unreachable address must fail")
	}
}

func TestSSRFCheckRedirectBranches(t *testing.T) {
	g := NewDevGuard()
	client := g.NewHTTPClient(2 * time.Second)
	if client.CheckRedirect == nil {
		t.Fatal("CheckRedirect must be wired")
	}
	req, err := http.NewRequest(http.MethodGet, "http://example.com/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Redirect limit reached: len(via) >= MaxRedirects.
	via := make([]*http.Request, g.MaxRedirects())
	for i := range via {
		via[i] = req
	}
	if err := client.CheckRedirect(req, via); err == nil {
		t.Fatal("redirect limit must be enforced")
	}

	// Cross-host redirect strips credentials and validates the target.
	via = []*http.Request{{URL: mustURL("http://origin.example/")}}
	req = mustRequest("http://target.example/")
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Cookie", "session=abc")
	_ = client.CheckRedirect(req, via) // DNS/check result is irrelevant here
	if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
		t.Fatalf("cross-host redirect must strip auth headers: %v", req.Header)
	}
}

func mustURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	return u
}

func mustRequest(raw string) *http.Request {
	r, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		panic(err)
	}
	return r
}
