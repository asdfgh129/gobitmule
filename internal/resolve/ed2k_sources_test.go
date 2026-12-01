package resolve

import (
	"testing"

	"github.com/asdfgh129/gobitmule/internal/core"
)

// Source hints are embedded in the ED2KLink produced by a search result. The
// resolver must carry only valid IPv4:port pairs onto the Resource: a stale
// hint must never reject an otherwise valid file link.
func TestED2KLinkSourceHintsReachResource(t *testing.T) {
	raw := "ed2k://|file|a.bin|512|" + testMD4 +
		"|/sources/192.168.1.2:4662/10.0.0.9:4711/not-an-endpoint/1.2.3.4:99999/|/"
	name, size, hash, _, sources, err := ParseED2KLinkWithSources(raw)
	if err != nil {
		t.Fatalf("ParseED2KLinkWithSources: %v", err)
	}
	if name != "a.bin" || size != 512 || hash != testMD4 {
		t.Fatalf("bad parse: %q %d %q", name, size, hash)
	}
	if len(sources) != 2 || sources[0] != "192.168.1.2:4662" || sources[1] != "10.0.0.9:4711" {
		t.Fatalf("sources = %v, want two valid endpoints", sources)
	}

	res, err := NewED2KResolver().Resolve(core.ResolveContext{}, core.Input{Kind: core.InputED2K, Raw: raw})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(res.Identity.ED2KSources) != 2 {
		t.Fatalf("resource sources = %v, want 2", res.Identity.ED2KSources)
	}
}
