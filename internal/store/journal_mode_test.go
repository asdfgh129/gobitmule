package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/core"
)

// fakePragmas answers journal_mode statements from a table and records the
// order in which they were asked.
type fakePragmas struct {
	replies map[string]string // statement -> value, or "" to answer with an error
	asked   []string
}

func (f *fakePragmas) pragmaValue(_ context.Context, stmt string) (string, error) {
	f.asked = append(f.asked, stmt)
	reply, ok := f.replies[stmt]
	if !ok || reply == "" {
		return "", errors.New("disk I/O error (2570)")
	}
	return reply, nil
}

// The macOS symptom was `enable WAL: disk I/O error (2570)`: the switch could
// not unlink the rollback journal. That must degrade, not abort the open.
func TestApplyJournalModeFallsBackWhenWALIsRefused(t *testing.T) {
	f := &fakePragmas{replies: map[string]string{
		"PRAGMA journal_mode(WAL)":     "",
		"PRAGMA journal_mode(PERSIST)": "persist",
	}}
	mode, warn, err := applyJournalMode(context.Background(), f)
	if err != nil {
		t.Fatalf("WAL refusal must not be fatal, got %v", err)
	}
	if mode != "persist" {
		t.Fatalf("mode = %q, want persist", mode)
	}
	if warn == nil || !strings.Contains(warn.Error(), "disk I/O error") {
		t.Fatalf("warn = %v, want the WAL failure", warn)
	}
	// PERSIST is the first fallback precisely because it is the only rollback
	// mode that neither unlinks nor truncates the journal, and a host that
	// refuses WAL is usually refusing exactly those operations.
	if len(f.asked) != 2 || f.asked[1] != "PRAGMA journal_mode(PERSIST)" {
		t.Fatalf("asked = %v, want WAL then PERSIST", f.asked)
	}
}

// A server that reports success but stays in another mode must also degrade.
func TestApplyJournalModeFallsBackWhenWALIsIgnored(t *testing.T) {
	f := &fakePragmas{replies: map[string]string{
		"PRAGMA journal_mode(WAL)":     "delete",
		"PRAGMA journal_mode(PERSIST)": "persist",
	}}
	mode, warn, err := applyJournalMode(context.Background(), f)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if mode != "persist" {
		t.Fatalf("mode = %q, want persist", mode)
	}
	if warn == nil || !strings.Contains(warn.Error(), `stayed "delete"`) {
		t.Fatalf("warn = %v, want a stayed-in-delete warning", warn)
	}
}

// When no journal mode can be set at all the open still has to fail loudly.
func TestApplyJournalModeFailsWhenNothingWorks(t *testing.T) {
	f := &fakePragmas{replies: map[string]string{}}
	if _, _, err := applyJournalMode(context.Background(), f); err == nil {
		t.Fatal("want an error when no journal mode is usable")
	}
}

// The happy path on a writable filesystem: WAL, no warning.
func TestOpenUsesWALOnAWritableFilesystem(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "state.db"), core.NewEventBus(8))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	if got := st.JournalMode(); got != "wal" {
		t.Fatalf("JournalMode = %q, want wal (warn=%v)", got, st.JournalWarn())
	}
	if st.JournalWarn() != nil {
		t.Fatalf("JournalWarn = %v, want nil", st.JournalWarn())
	}
}

// verifyCommit is the guard that turns a mid-run "disk I/O error (2570)" into a
// startup failure, so it has to fail on a database it cannot write.
func TestVerifyCommitRejectsAReadOnlyDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ro.db")
	st, err := Open(path, core.NewEventBus(8))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	st.Close()

	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatalf("open ro: %v", err)
	}
	defer db.Close()
	if err := verifyCommit(context.Background(), db); err == nil {
		t.Fatal("verifyCommit accepted a read-only database")
	}
}

// A successful probe must leave no table behind.
func TestVerifyCommitLeavesNoTrace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	st, err := Open(path, core.NewEventBus(8))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	var n int
	if err := st.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='journal_probe'`).Scan(&n); err != nil {
		t.Fatalf("query: %v", err)
	}
	if n != 0 {
		t.Fatalf("journal_probe left behind (%d rows in sqlite_master)", n)
	}
}
