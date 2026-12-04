package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseRateAndSize(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"8MiB/s", 8 << 20}, {"512KiB/s", 512 << 10}, {"1MB/s", 1e6},
		{"0", 0}, {"unlimited", 0}, {"1024/s", 1024},
	}
	for _, c := range cases {
		got, err := ParseRate(c.in)
		if err != nil || got != c.want {
			t.Errorf("ParseRate(%q)=%d,%v want %d", c.in, got, err, c.want)
		}
	}
	sizes := []struct {
		in   string
		want int64
	}{
		{"4MiB", 4 << 20}, {"64KiB", 64 << 10}, {"1024", 1024}, {"1GiB", 1 << 30},
	}
	for _, c := range sizes {
		got, err := ParseSize(c.in)
		if err != nil || got != c.want {
			t.Errorf("ParseSize(%q)=%d,%v want %d", c.in, got, err, c.want)
		}
	}
	if _, err := ParseRate("garbageX/s"); err == nil {
		t.Fatal("invalid rate accepted")
	}
}

func TestLoadDefaultsAndOverlay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("listen: \"127.0.0.1:9999\"\nglobal:\n  maxDownloadRate: \"2MiB/s\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:9999" || cfg.Global.MaxDownloadRate != "2MiB/s" {
		t.Fatalf("overlay failed: %+v", cfg)
	}
	if cfg.Global.MaxConnectionsPerTask != 16 || cfg.TempSuffix != ".part" {
		t.Fatal("defaults were lost during overlay")
	}
	if len(cfg.BT.DefaultTrackers) == 0 {
		t.Fatal("trackerless magnets need a bootstrap tracker default")
	}
}

func TestBTDefaultTrackersEnvOverride(t *testing.T) {
	t.Setenv("UD_BT_DEFAULT_TRACKERS", " udp://one.example/announce , udp://two.example/announce ")
	c := Defaults()
	applyEnv(&c)
	if len(c.BT.DefaultTrackers) != 2 ||
		c.BT.DefaultTrackers[0] != "udp://one.example/announce" ||
		c.BT.DefaultTrackers[1] != "udp://two.example/announce" {
		t.Fatalf("default trackers override = %v", c.BT.DefaultTrackers)
	}
}

// docs/07 §1 / ADR-0016: remote control plane must be explicitly authenticated.
func TestRemoteListenRequiresToken(t *testing.T) {
	base := Defaults()
	cases := []struct {
		name    string
		listen  string
		token   string
		devMode bool
		wantErr bool
	}{
		{"loopback without token", "127.0.0.1:0", "", false, false},
		{"wildcard without token", "0.0.0.0:6800", "", false, true},
		{"wildcard with token", "0.0.0.0:6800", "s3cret", false, false},
		{"wildcard with token and dev mode", "0.0.0.0:6800", "s3cret", true, true},
		{"loopback dev mode", "127.0.0.1:0", "", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := base
			c.Listen, c.RemoteToken = tc.listen, tc.token
			c.Security.AllowLoopbackForDev = tc.devMode
			err := c.Validate()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate()=%v wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestManagerPatchValidationAndCallback(t *testing.T) {
	calls := 0
	m := NewManager(Defaults(), func(Config) { calls++ })
	if _, err := m.Patch(map[string]any{"global.maxDownloadRate": "1MiB/s"}); err != nil {
		t.Fatal(err)
	}
	if m.Get().Global.MaxDownloadRate != "1MiB/s" || calls != 1 {
		t.Fatalf("patch not applied: %+v calls=%d", m.Get().Global, calls)
	}
	for _, bad := range []map[string]any{
		{"global.maxDownloadRate": "not-a-rate"},
		{"global.maxConcurrentTasks": "0"},
		{"unknown.key": "x"},
	} {
		if _, err := m.Patch(bad); err == nil {
			t.Errorf("invalid patch accepted: %v", bad)
		}
	}
	if calls != 1 {
		t.Fatal("onChange must not fire for a rejected patch")
	}
}

// WBS 12: the sidecar stays off by default; enabling it fails closed on a
// missing binary, bad duration or impossible JSON budget.
func TestYTDLPSourcesConfig(t *testing.T) {
	cfg := Defaults()
	if cfg.Sources.YTDLP.Enabled || cfg.Sources.YTDLP.Binary != "yt-dlp" {
		t.Fatalf("default ytdlp config = %+v", cfg.Sources.YTDLP)
	}
	if cfg.Sources.YTDLP.EffectiveTimeout().Minutes() != 2 || cfg.Sources.YTDLP.EffectiveMaxBytes() != 16<<20 {
		t.Fatalf("defaults = %v / %d", cfg.Sources.YTDLP.EffectiveTimeout(), cfg.Sources.YTDLP.EffectiveMaxBytes())
	}
	cfg.Sources.YTDLP.Enabled = true
	cfg.Sources.YTDLP.Binary = "  "
	if err := cfg.Validate(); err == nil {
		t.Fatal("enabled sidecar without binary must be rejected")
	}
	cfg.Sources.YTDLP.Binary = "yt-dlp"
	cfg.Sources.YTDLP.Timeout = "0s"
	if err := cfg.Validate(); err == nil {
		t.Fatal("zero timeout must be rejected")
	}
	cfg.Sources.YTDLP.Timeout = "30s"
	cfg.Sources.YTDLP.MaxBytes = 1 << 31
	if err := cfg.Validate(); err == nil {
		t.Fatal("oversized JSON budget must be rejected")
	}

	t.Setenv("UD_YTDLP_ENABLED", "true")
	t.Setenv("UD_YTDLP_BINARY", "/opt/bin/yt-dlp")
	t.Setenv("UD_YTDLP_TIMEOUT", "45s")
	loaded, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Sources.YTDLP.Enabled || loaded.Sources.YTDLP.Binary != "/opt/bin/yt-dlp" {
		t.Fatalf("env overrides not applied: %+v", loaded.Sources.YTDLP)
	}
	if loaded.Sources.YTDLP.EffectiveTimeout().Seconds() != 45 {
		t.Fatalf("timeout = %v", loaded.Sources.YTDLP.EffectiveTimeout())
	}
}
