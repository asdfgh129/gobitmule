package app

import (
	"log/slog"
	"testing"

	goed2k "github.com/asdfgh129/gobitmule/internal/ed2k"
)

func TestClassifyStructuredSourceDiscovery(t *testing.T) {
	a := classifyED2KActivity(goed2k.ActivityRecord{
		Level:   slog.LevelDebug,
		Message: "source discovery triggered",
		Args: []any{
			"hash", "7221BFD00304905F4C282A1FBB5E9586",
			"server", 1, "dht", 1, "active_peers", 2, "known_peers", 5,
		},
	})
	if a.skip || a.op != "source.query" || a.phase != "request" {
		t.Fatalf("classification wrong: %+v", a)
	}
	if a.hash != "7221BFD00304905F4C282A1FBB5E9586" {
		t.Fatalf("hash = %q", a.hash)
	}
}

func TestClassifyWireSourceOperations(t *testing.T) {
	const hash = "7221BFD00304905F4C282A1FBB5E9586"
	query := classifyED2KActivity(goed2k.ActivityRecord{
		Level:   slog.LevelDebug,
		Message: "server server.example:4662 -> GetFileSources " + hash + " size=12345",
	})
	if query.op != "source.query" || query.hash != hash || query.endpoint != "server.example:4662" {
		t.Fatalf("query classification wrong: %+v", query)
	}
	answer := classifyED2KActivity(goed2k.ActivityRecord{
		Level:   slog.LevelDebug,
		Message: "server server.example:4662 <- FoundFileSources hash=" + hash + " count=7",
	})
	if answer.op != "source.answer" || answer.count != 7 || answer.level != "success" {
		t.Fatalf("answer classification wrong: %+v", answer)
	}
}

func TestClassifySkipsByteLevelNoise(t *testing.T) {
	a := classifyED2KActivity(goed2k.ActivityRecord{
		Level:   slog.LevelDebug,
		Message: "socket read endpoint=1.2.3.4:4662 bytes=512",
	})
	if !a.skip {
		t.Fatalf("byte-level log must not become an event: %+v", a)
	}
}
