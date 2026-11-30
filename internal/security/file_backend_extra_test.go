package security

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestFileBackendDirectLifecycle(t *testing.T) {
	stateDir := t.TempDir()
	b, err := newFileBackend(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if b.kind() != BackendFile || b.scheme() != schemeFile {
		t.Fatalf("kind/scheme = %q/%q", b.kind(), b.scheme())
	}
	ctx := context.Background()

	// Missing credential.
	if _, err := b.get(ctx, "missing"); err == nil {
		t.Fatal("missing credential must error")
	}
	// Delete missing is idempotent.
	if err := b.delete(ctx, "missing"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}

	if err := b.put(ctx, "cred-1", "s3cret"); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := b.get(ctx, "cred-1")
	if err != nil || got != "s3cret" {
		t.Fatalf("get = %q, %v", got, err)
	}
	// No leftover temp file after a successful publish.
	if _, err := os.Stat(filepath.Join(stateDir, "credentials", "cred-1.tmp")); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}

	if err := b.put(ctx, "cred-1", "replaced"); err != nil {
		t.Fatalf("replace: %v", err)
	}
	got, err = b.get(ctx, "cred-1")
	if err != nil || got != "replaced" {
		t.Fatalf("after replace = %q, %v", got, err)
	}

	if err := b.delete(ctx, "cred-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := b.get(ctx, "cred-1"); err == nil {
		t.Fatal("deleted credential must not be readable")
	}
}

func TestFileBackendRejectsEmptyStateDir(t *testing.T) {
	if _, err := newFileBackend(""); err == nil {
		t.Fatal("empty state dir must fail")
	}
}
