package app

import (
	"io"
	"log/slog"
	"testing"
)

func TestBrowserURLMoreBranches(t *testing.T) {
	for _, tc := range []struct{ addr, want string }{
		{"127.0.0.1:", ""},                         // empty port
		{"host:port", "http://host:port/#/search"}, // SplitHostPort does not validate the port
		{"1.2.3.4:6800", "http://1.2.3.4:6800/#/search"},
		{"[::ffff:127.0.0.1]:6800", "http://[::ffff:127.0.0.1]:6800/#/search"},
	} {
		if got := browserURL(tc.addr); got != tc.want {
			t.Errorf("browserURL(%q) = %q, want %q", tc.addr, got, tc.want)
		}
	}
}

func TestMaybeOpenBrowserBranches(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	// Disabled option: no browser, no log path.
	maybeOpenBrowser(Options{OpenBrowser: false}, "127.0.0.1:6800", true, log)

	// Non-loopback listener: skip with a warning (no browser launched).
	maybeOpenBrowser(Options{OpenBrowser: true}, "0.0.0.0:6800", false, log)

	// UD_NO_BROWSER opt-out: returns before any URL handling.
	t.Setenv("UD_NO_BROWSER", "1")
	maybeOpenBrowser(Options{OpenBrowser: true}, "127.0.0.1:6800", true, log)
}

// TestMaybeOpenBrowserLaunchFailure covers the openBrowser error path: an
// empty PATH makes exec.LookPath fail, so cmd.Start returns an error and the
// warning is logged. No real browser is ever launched.
func TestMaybeOpenBrowserLaunchFailure(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t.Setenv("PATH", "")
	t.Setenv("UD_NO_BROWSER", "")
	maybeOpenBrowser(Options{OpenBrowser: true}, "127.0.0.1:6800", true, log)
}
