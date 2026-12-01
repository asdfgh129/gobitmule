// Package store is the single source of truth for tasks, resources and chunks.
// It implements docs/06 §3 DDL v1, §5 crash recovery and ADR-0015 invariants.
package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // pure Go SQLite driver: CGO_ENABLED=0 friendly

	"github.com/asdfgh129/gobitmule/internal/core"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store wraps one SQLite database. All writes are serialized by writeMu so the
// "single writer" rule of docs/06 §7 holds even with a connection pool.
type Store struct {
	db          *sql.DB
	path        string
	writeMu     sync.Mutex
	bus         *core.EventBus
	now         func() int64
	meta        *metaBatcher
	journalMode string
	journalWarn error
}

// JournalMode reports the journal mode the database actually uses: "wal" when
// the switch succeeded, otherwise the rollback mode we degraded to.
func (s *Store) JournalMode() string { return s.journalMode }

// JournalWarn reports why WAL could not be enabled, or nil when it was. Callers
// should surface it as a warning: the store works either way, but WAL is the
// faster and more concurrent of the two.
func (s *Store) JournalWarn() error { return s.journalWarn }

func Open(path string, bus *core.EventBus) (*Store, error) {
	if path == "" {
		path = "ud.db"
	}
	if bus == nil {
		bus = core.NewEventBus(256)
	}
	// _pragma applies to EVERY pooled connection, so only per-connection
	// settings belong here (foreign_keys / busy_timeout / synchronous).
	// journal_mode(WAL) is a database-file-level persistent setting and needs
	// exclusive access: re-issuing it on each lazily opened connection made
	// concurrent Pause/Cancel calls fail with "database is locked (SQLITE_BUSY)".
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)" +
		"&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Set WAL exactly once, on the only connection in the pool, before any
	// concurrent access can start.
	db.SetMaxOpenConns(1)
	journalMode, journalWarn, err := applyJournalMode(context.Background(), sqlPragmaRunner{db: db})
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("sqlite cannot use any journal mode in %s: %w; "+
			"the filesystem is refusing journal-file operations — point --db at a "+
			"writable volume, or remove a stale -journal file next to the database",
			filepath.Dir(path), err)
	}
	// A journal mode that switched is not proof that a commit works: a host can
	// accept the switch and then refuse the journal write, which surfaced
	// mid-run as "task failed: disk I/O error (2570)". Prove one real commit
	// here, while the cause can still be reported as a startup error.
	if err := verifyCommit(context.Background(), db); err != nil {
		db.Close()
		return nil, fmt.Errorf("sqlite cannot commit in %s (journal mode %s): %w; "+
			"the filesystem is refusing journal-file operations, so point --db at a "+
			"writable volume or remove a stale -journal file next to the database",
			filepath.Dir(path), journalMode, err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	s := &Store{db: db, path: path, bus: bus, now: func() int64 { return time.Now().UnixMilli() },
		journalMode: journalMode, journalWarn: journalWarn}
	s.meta = newMetaBatcher(s)
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// pragmaRunner runs a PRAGMA that returns a single text value. It exists so the
// journal-mode ladder can be tested against a filesystem that refuses WAL
// without having to provoke a real unlink failure.
type pragmaRunner interface {
	pragmaValue(ctx context.Context, stmt string) (string, error)
}

type sqlPragmaRunner struct{ db *sql.DB }

func (r sqlPragmaRunner) pragmaValue(ctx context.Context, stmt string) (string, error) {
	var v string
	err := r.db.QueryRowContext(ctx, stmt).Scan(&v)
	return v, err
}

// applyJournalMode switches the database to WAL and reports the mode actually
// in use. WAL is a throughput optimisation, not a correctness requirement: the
// single-writer rule of docs/06 §7 is enforced by writeMu, not by the journal.
// Switching to WAL needs to unlink the rollback journal, and some filesystems
// and sandboxes refuse that, surfacing as SQLITE_IOERR_DELETE (2570). Failing
// the whole open on such a host made the daemon unable to start at all, so a
// refused switch now degrades to a rollback mode and returns a warning instead.
//
// The fallback ladder tries PERSIST before TRUNCATE and DELETE because the
// hosts that refuse WAL are usually refusing the journal unlink that both of
// those also perform at commit time — TRUNCATE additionally needs ftruncate.
// PERSIST only zeroes the journal header, so it commits on a host where the
// others leave a non-empty journal behind, which readers then mistake for a hot
// journal and try (and fail) to delete.
func applyJournalMode(ctx context.Context, r pragmaRunner) (mode string, warn error, err error) {
	wal, qerr := r.pragmaValue(ctx, `PRAGMA journal_mode(WAL)`)
	switch {
	case qerr != nil:
		warn = qerr
	case strings.EqualFold(wal, "wal"):
		return "wal", nil, nil
	default:
		warn = fmt.Errorf("journal_mode stayed %q", wal)
	}
	for _, fallback := range []string{"PERSIST", "TRUNCATE", "DELETE"} {
		got, ferr := r.pragmaValue(ctx, `PRAGMA journal_mode(`+fallback+`)`)
		if ferr != nil {
			continue
		}
		return strings.ToLower(got), warn, nil
	}
	return "", warn, fmt.Errorf("no usable journal mode: %w", warn)
}

// verifyCommit runs one throwaway transaction and requires it to commit. The
// table is created and dropped inside the transaction, so nothing survives a
// success.
func verifyCommit(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS journal_probe(x INTEGER)`,
		`INSERT INTO journal_probe(x) VALUES(1)`,
		`DROP TABLE journal_probe`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) migrate() error {
	ctx := context.Background()
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && len(e.Name()) > 4 && e.Name()[len(e.Name())-4:] == ".sql" {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	// v2 runner (ADR-0027): applied migrations are recorded in
	// schema_migrations so NON-IDEMPOTENT statements (ALTER TABLE ADD COLUMN)
	// run exactly once. The v1 runner re-executed every file on each open and
	// therefore only accepted idempotent SQL; existing v1 databases record
	// all filenames on their first v2-runner open (v1 SQL was idempotent, so
	// skipping the re-run is safe).
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		name       TEXT PRIMARY KEY,
		applied_at INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("migration bookkeeping: %w", err)
	}
	applied := map[string]bool{}
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM schema_migrations`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		applied[name] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, name := range names {
		if applied[name] {
			continue
		}
		body, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, string(body)); err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO schema_migrations(name,applied_at) VALUES(?,?)`, name, s.now()); err != nil {
			return fmt.Errorf("record migration %s: %w", name, err)
		}
	}
	version := fmt.Sprint(len(names))
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO app_meta(key,value) VALUES('schema_version',?) 
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, version)
	if err != nil {
		return fmt.Errorf("set schema_version: %w", err)
	}
	return nil
}

// maxBusyRetries caps how often a write transaction is replayed after a
// transient SQLite lock. Six attempts with a short back-off is far below the
// 5s busy_timeout already set in the DSN, so a healthy database converges
// quickly while a genuinely stuck database still fails instead of hanging.
const maxBusyRetries = 6

// isBusy recognises SQLITE_BUSY / SQLITE_LOCKED. This matters even with
// busy_timeout(5000): under WAL a write-write race can return
// SQLITE_BUSY_SNAPSHOT, for which SQLite deliberately does NOT invoke the busy
// handler. CI observed exactly this once in scheduler.TestLifecycleErrors
// ("database is locked (5) (SQLITE_BUSY)"), while local -race and cover runs
// stayed green. The error text is the only portable signal from the pure-Go
// driver; modernc.org/sqlite does not expose a typed error code here.
func isBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "sqlite_busy")
}

// withTx serializes every write and rolls back on error. State transitions and
// chunk progress MUST share one transaction (docs/05 §4 invariant ②).
//
// A transient lock replays the whole callback: withTx owns the single write
// mutex, and every callback is a self-contained unit of work whose previous
// attempt was rolled back, so a replay cannot duplicate committed rows.
func (s *Store) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var err error
	for attempt := 0; attempt <= maxBusyRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt*5) * time.Millisecond):
			}
		}
		err = s.runTx(ctx, fn)
		if !isBusy(err) {
			return err
		}
	}
	return err
}

func (s *Store) runTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) Bus() *core.EventBus { return s.bus }

func (s *Store) Now() int64 { return s.now() }

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM app_meta WHERE key='schema_version'`).Scan(&v); err != nil {
		return 0, err
	}
	var n int
	_, err := fmt.Sscan(v, &n)
	return n, err
}

func (s *Store) Meta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_meta WHERE key=?`, key).Scan(&v)
	return v, err
}

func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO app_meta(key,value) VALUES(?,?) 
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
		return err
	})
}

// Backup produces a consistent single-file copy after a WAL checkpoint
// (docs/06 §9 / udctl backup).
func (s *Store) Backup(ctx context.Context, dest string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, dest)
	return err
}

func (s *Store) Close() error {
	if s.meta != nil {
		s.meta.close()
	}
	return s.db.Close()
}
