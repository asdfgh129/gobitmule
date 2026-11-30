package security

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/core"
)

func TestPathGuardCleanRejectsInvalid(t *testing.T) {
	root := t.TempDir()
	g := PathGuard{}
	for _, tc := range []struct {
		name string
		rel  string
		msg  string
	}{
		{"null byte", "a\x00b", "invalid output path"},
		{"too long", strings.Repeat("a", 4097), "too long"},
		{"absolute slash", "/etc/passwd", "absolute"},
		{"absolute backslash", `\windows\system32`, "absolute"},
		{"traversal", "../escape", "escapes"},
		{"reserved CON", "sub/con.txt", "E_RESOLVE_FAILED"},
		{"reserved LPT9", "LPT9.log", "E_RESOLVE_FAILED"},
		{"reserved with extension", "dir/NUL.txt", "E_RESOLVE_FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := g.Clean(root, tc.rel)
			if err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("Clean(%q) error = %v, want containing %q", tc.rel, err, tc.msg)
			}
		})
	}
}

func TestPathGuardCleanAcceptsValid(t *testing.T) {
	root := t.TempDir()
	g := PathGuard{}
	for _, rel := range []string{"file.txt", "sub/dir/file.bin", "multi..dots.txt", "CONSOLE.txt"} {
		got, err := g.Clean(root, rel)
		if err != nil {
			t.Errorf("Clean(%q) = %v", rel, err)
			continue
		}
		relToRoot, rerr := filepath.Rel(root, got)
		if rerr != nil || relToRoot == ".." || strings.HasPrefix(relToRoot, ".."+string(filepath.Separator)) {
			t.Errorf("Clean(%q) = %q, outside root (%v)", rel, got, rerr)
		}
	}
}

func TestPathGuardCleanSymlinkEscape(t *testing.T) {
	if os.Getenv("OS") == "Windows_NT" {
		t.Skip("symlink creation needs elevated privileges on Windows")
	}
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	g := PathGuard{}
	_, err := g.Clean(root, "link/file.txt")
	if err == nil || !strings.Contains(err.Error(), "symlink escape") {
		t.Fatalf("symlink escape error = %v", err)
	}
}

func TestEnsureDirAndTempPathBranches(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	if err := EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		t.Fatalf("EnsureDir stat = %v, %v", st, err)
	}
	if got := TempPath("out.bin", ""); got != "out.bin.part" {
		t.Errorf("TempPath default = %q", got)
	}
	if got := TempPath("out.bin", ".tmp"); got != "out.bin.tmp" {
		t.Errorf("TempPath custom = %q", got)
	}
}

func TestPathGuardErrorCode(t *testing.T) {
	_, err := PathGuard{}.Clean(t.TempDir(), "")
	if err == nil {
		t.Fatal("expected error")
	}
	if e, ok := err.(*core.Error); ok {
		if e.Code != core.E_RESOLVE_FAILED {
			t.Errorf("code = %v", e.Code)
		}
	}
}
