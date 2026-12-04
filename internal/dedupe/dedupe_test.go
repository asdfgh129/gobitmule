package dedupe

import (
	"strings"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/core"
)

func TestMagnetKeyIgnoresTrackersAndDisplayName(t *testing.T) {
	base := "magnet:?xt=urn:btih:342c684e7e01a970cf2026a80e6884fd9da13e57"
	variants := []string{
		base,
		base + "&dn=first",
		base + "&tr=udp%3A%2F%2Ftracker.one%3A1337%2Fannounce",
		"magnet:?dn=other&tr=udp%3A%2F%2Ftracker.two%3A80%2Fannounce&xt=urn:btih:342C684E7E01A970CF2026A80E6884FD9DA13E57",
	}
	want := Key(core.Input{Raw: base, Kind: core.InputMagnet})
	if !strings.HasPrefix(want, "bt:") {
		t.Fatalf("key=%q, want bt: prefix", want)
	}
	for _, raw := range variants {
		if got := Key(core.Input{Raw: raw, Kind: core.InputMagnet}); got != want {
			t.Fatalf("Key(%q)=%q, want %q", raw, got, want)
		}
	}
	other := Key(core.Input{Raw: "magnet:?xt=urn:btih:0000000000000000000000000000000000000000", Kind: core.InputMagnet})
	if other == want {
		t.Fatal("different infohash produced the same key")
	}
}

func TestMagnetBase32MatchesHex(t *testing.T) {
	hexKey := Key(core.Input{Raw: "magnet:?xt=urn:btih:342c684e7e01a970cf2026a80e6884fd9da13e57", Kind: core.InputMagnet})
	base32Key := Key(core.Input{Raw: "magnet:?xt=urn:btih:GQWGQTT6AGUXBTZAE2UA42EE7WO2CPSX", Kind: core.InputMagnet})
	if hexKey != base32Key {
		t.Fatalf("base32=%q hex=%q", base32Key, hexKey)
	}
}

func TestED2KKeyIgnoresDisplayName(t *testing.T) {
	a := Key(core.Input{Raw: "ed2k://|file|one.mp4|123|0123456789ABCDEF0123456789ABCDEF|/", Kind: core.InputED2K})
	b := Key(core.Input{Raw: "ed2k://|file|renamed.mp4|123|0123456789abcdef0123456789abcdef|/", Kind: core.InputED2K})
	if a != b || !strings.HasPrefix(a, "ed2k:") {
		t.Fatalf("ed2k keys differ or have wrong prefix: %q %q", a, b)
	}
}

func TestURLCanonicalisationAndNoSecretLeak(t *testing.T) {
	a := Key(core.Input{Raw: "https://EXAMPLE.com:443/a/b?#frag", Kind: core.InputURL})
	b := Key(core.Input{Raw: "https://example.com/a/b", Kind: core.InputURL})
	if a != b {
		t.Fatalf("canonical URLs differ: %q %q", a, b)
	}
	secret := Key(core.Input{Raw: "https://example.com/a?passkey=SUPERSECRET123", Kind: core.InputURL})
	if strings.Contains(secret, "SUPERSECRET") || strings.Contains(secret, "passkey") {
		t.Fatalf("secret leaked into dedupe key: %q", secret)
	}
	if secret == Key(core.Input{Raw: "https://example.com/b?passkey=SUPERSECRET123", Kind: core.InputURL}) {
		t.Fatal("different paths produced the same key")
	}
}

func TestWrapperUsesInnerURL(t *testing.T) {
	inner := "https://example.com/movie.iso"
	wrapped := "thunder://QUFodHRwczovL2V4YW1wbGUuY29tL21vdmllLmlzb1pa"
	if got, want := Key(core.Input{Raw: wrapped, Kind: core.InputThunder}),
		Key(core.Input{Raw: inner, Kind: core.InputURL}); got != want {
		t.Fatalf("wrapper key=%q inner key=%q", got, want)
	}
}
