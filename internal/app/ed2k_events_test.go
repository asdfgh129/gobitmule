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

func TestClassifyUploadOperations(t *testing.T) {
	const hash = "7221BFD00304905F4C282A1FBB5E9586"
	cases := []struct {
		msg     string
		op      string
		phase   string
		count   int
		deduped bool
	}{
		{"peer 1.2.3.4:4662 <- StartUpload hash=" + hash, "upload.request", "request", -1, false},
		{"peer 1.2.3.4:4662 <- RequestParts32 blocks=3 hash=" + hash, "upload.request", "parts", 3, true},
		{"peer 1.2.3.4:4662 -> QueueRanking rank=5 hash=" + hash, "upload.queue", "response", 5, true},
		{"peer 1.2.3.4:4662 -> AcceptUpload hash=" + hash, "upload.accept", "response", -1, true},
		{"peer 1.2.3.4:4662 -> SendingPart bytes=10240 hash=" + hash, "upload.transfer", "progress", 10240, true},
		{"peer 1.2.3.4:4662 upload finished bytes=9728000 hash=" + hash, "upload.session", "done", 9728000, false},
	}
	for _, tc := range cases {
		a := classifyED2KActivity(goed2k.ActivityRecord{Level: slog.LevelDebug, Message: tc.msg})
		if a.skip || a.op != tc.op || a.phase != tc.phase || a.count != tc.count {
			t.Errorf("classify(%q) = %+v; want op=%s phase=%s count=%d", tc.msg, a, tc.op, tc.phase, tc.count)
		}
		if a.endpoint != "1.2.3.4:4662" || a.hash != hash {
			t.Errorf("classify(%q) endpoint=%q hash=%q", tc.msg, a.endpoint, a.hash)
		}
		if tc.deduped && a.dedupe == "" {
			t.Errorf("classify(%q) missing dedupe key", tc.msg)
		}
	}
	// The download-side AcceptUpload must stay distinct from the upload-side one.
	download := classifyED2KActivity(goed2k.ActivityRecord{
		Level: slog.LevelDebug, Message: "peer 1.2.3.4:4662 <- AcceptUpload",
	})
	if download.op != "peer.transfer" {
		t.Fatalf("download-side AcceptUpload op = %q", download.op)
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
