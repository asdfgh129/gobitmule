package security

import (
	"context"
	"strings"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/config"
)

func TestSSRFGuardRejectsMalformedBeforeDNS(t *testing.T) {
	g := productionGuard()
	ctx := context.Background()
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"too long", "http://example.com/" + strings.Repeat("a", 9000), "maximum length"},
		{"no host", "http:///path", "no valid host"},
		{"garbage", "://not-a-url", "no valid host"},
		{"embedded credentials", "http://user:pass@example.com/x", "credentials embedded"},
		{"blocked scheme", "gopher://example.com/x", "not allowed"},
		{"ftp scheme allowed port", "ftp://example.com/x", ""}, // reaches DNS; no assertion below
	} {
		if tc.want == "" {
			continue
		}
		err := g.Check(ctx, tc.raw)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Check(%q) = %v, want containing %q", tc.name, tc.raw, err, tc.want)
		}
	}
}

func TestSSRFGuardAllowLoopbackFlag(t *testing.T) {
	blocked := productionGuard()
	if blocked.AllowLoopback() {
		t.Fatal("production guard must not allow loopback")
	}
	cfg := config.SecurityConfig{
		AllowedSchemes: []string{"http"}, AllowedPorts: []int{80},
		AllowLoopbackForDev: true,
	}
	allow := NewSSRFGuard(cfg)
	if !allow.AllowLoopback() {
		t.Fatal("dev guard must allow loopback")
	}
}
