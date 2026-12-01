package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLoadExpandsEveryPathField pins the fix for the 2026-12-01 macOS run:
// only DownloadDir used to be expanded, so `ed2k.outputDir: "~/..."` reached
// the engine verbatim and the bytes were written into a literal "~" directory
// under the daemon's working directory (docs/28).
func TestLoadExpandsEveryPathField(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || home == "/" {
		t.Skip("no usable home directory")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	body := strings.Join([]string{
		`downloadDir: "~/dl"`,
		`plugins:`,
		`  dir: "~/plugins"`,
		`ed2k:`,
		`  enabled: true`,
		`  outputDir: "~/dl/ed2k"`,
		`  nodesDat: "~/nodes.dat"`,
		`  serverMet: "~/server.met"`,
		`  ipFilter: "~/ipfilter.dat"`,
		`  spamFilter: "~/spam.txt"`,
		`postProcess:`,
		`  ffmpegBinary: "~/bin/ffmpeg"`,
		`sources:`,
		`  ytdlp:`,
		`    binary: "~/bin/yt-dlp"`,
	}, "\n")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"downloadDir":           cfg.DownloadDir,
		"plugins.dir":           cfg.Plugins.Dir,
		"ed2k.outputDir":        cfg.ED2K.OutputDir,
		"ed2k.nodesDat":         cfg.ED2K.NodesDat,
		"ed2k.serverMet":        cfg.ED2K.ServerMet,
		"ed2k.ipFilter":         cfg.ED2K.IPFilter,
		"ed2k.spamFilter":       cfg.ED2K.SpamFilter,
		"postProcess.ffmpegBin": cfg.PostProcess.FFmpegBinary,
		"sources.ytdlp.binary":  cfg.Sources.YTDLP.Binary,
	}
	for name, got := range cases {
		if strings.HasPrefix(got, "~") {
			t.Errorf("%s still starts with ~: %q", name, got)
		}
		if !strings.HasPrefix(got, home) {
			t.Errorf("%s = %q, want a path under %q", name, got, home)
		}
	}
	if cfg.ED2K.OutputDir != filepath.Join(home, "dl", "ed2k") {
		t.Errorf("ed2k.outputDir = %q", cfg.ED2K.OutputDir)
	}
}

// A bare binary name must survive untouched: "ffmpeg" is a PATH lookup, not a
// path we own.
func TestLoadKeepsBareBinaryNames(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("postProcess:\n  ffmpegBinary: \"ffmpeg\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PostProcess.FFmpegBinary != "ffmpeg" {
		t.Fatalf("ffmpegBinary = %q, want ffmpeg", cfg.PostProcess.FFmpegBinary)
	}
}
