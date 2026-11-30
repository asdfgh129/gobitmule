package app

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/core"
	"github.com/asdfgh129/gobitmule/internal/store"
	bttransport "github.com/asdfgh129/gobitmule/internal/transport/bt"
)

func TestSeedingObserverPersistsCountersAndDrivesState(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	id := core.TaskID("task-observer-1")
	if err := st.InsertTask(ctx, &core.Task{
		ID: id, State: core.StatePending, Input: "magnet:?xt=urn:btih:test",
		ResourceID: "res-observer-1", BytesTotal: 100,
	}); err != nil {
		t.Fatal(err)
	}
	// scheduler.Commit is the last DB write of a download; the observer must
	// only flip the state after that point.
	if err := st.Commit(ctx, id, "res-observer-1", 0, "out.bin"); err != nil {
		t.Fatal(err)
	}

	o := newSeedingObserver(st, nil)
	o.SeedingStarted(ctx, "res-observer-1")
	o.SeedingProgress(ctx, bttransport.SeedingStats{
		ResourceID: "res-observer-1", Uploaded: 2048, Downloaded: 100, Ratio: 20.48,
	})
	got, err := st.GetTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.BytesUploaded != 2048 || got.State != core.StateSeeding {
		t.Fatalf("after start: state=%q uploaded=%d", got.State, got.BytesUploaded)
	}

	o.SeedingProgress(ctx, bttransport.SeedingStats{
		ResourceID: "res-observer-1", Uploaded: 4096, Downloaded: 100,
	})
	got, _ = st.GetTask(ctx, id)
	if got.BytesUploaded != 4096 || got.State != core.StateSeeding {
		t.Fatalf("after progress: state=%q uploaded=%d", got.State, got.BytesUploaded)
	}

	o.SeedingStopped(ctx, "res-observer-1", "seed-ratio")
	got, _ = st.GetTask(ctx, id)
	if got.State != core.StateCompleted || got.BytesUploaded != 4096 {
		t.Fatalf("after stop: state=%q uploaded=%d", got.State, got.BytesUploaded)
	}
}

func TestSeedingObserverWithoutStoreIsSafe(t *testing.T) {
	o := newSeedingObserver(nil, nil)
	ctx := context.Background()
	o.SeedingStarted(ctx, "res-nil")
	o.SeedingProgress(ctx, bttransport.SeedingStats{ResourceID: "res-nil", Uploaded: 1})
	o.SeedingStopped(ctx, "res-nil", "context-canceled")
}

// TestSeedingObserverLoggingBranches drives the same lifecycle with a real
// logger attached so the Info/Warn branches (which are no-ops with a nil log)
// are exercised. A closed store forces the error/warn paths deterministically.
func TestSeedingObserverLoggingBranches(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id := core.TaskID("task-observer-log")
	if err := st.InsertTask(ctx, &core.Task{
		ID: id, State: core.StatePending, Input: "magnet:?xt=urn:btih:logtest",
		ResourceID: "res-observer-log", BytesTotal: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Commit(ctx, id, "res-observer-log", 0, "out.bin"); err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	o := newSeedingObserver(st, log)
	o.SeedingStarted(ctx, "res-observer-log")
	o.SeedingProgress(ctx, bttransport.SeedingStats{ResourceID: "res-observer-log", Uploaded: 100})
	// Both branches of `changed`: first call flips to Seeding, second is a no-op.
	o.SeedingProgress(ctx, bttransport.SeedingStats{ResourceID: "res-observer-log", Uploaded: 200})
	o.SeedingStopped(ctx, "res-observer-log", "done")
	st.Close()

	// With a closed store, persist/state writes fail and the Warn branches run.
	o2 := newSeedingObserver(st, log)
	o2.SeedingStarted(ctx, "res-closed")
	o2.SeedingProgress(ctx, bttransport.SeedingStats{ResourceID: "res-closed", Uploaded: 1})
	o2.SeedingStopped(ctx, "res-closed", "closed")
}
