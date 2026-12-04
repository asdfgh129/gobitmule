package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/asdfgh129/gobitmule/internal/core"
	"github.com/asdfgh129/gobitmule/internal/dedupe"
)

const dedupeTestMagnet = "magnet:?xt=urn:btih:342c684e7e01a970cf2026a80e6884fd9da13e57"

func TestCreateRejectsDuplicateSource(t *testing.T) {
	h := newHarness(t, 1<<10)
	ctx := context.Background()
	in := core.Input{Raw: dedupeTestMagnet + "&dn=first&tr=udp%3A%2F%2Fone%3A1337", Kind: core.InputMagnet}
	id, err := h.s.Create(ctx, in, core.TaskOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// Same infohash with a different display name and tracker is one download.
	again := core.Input{Raw: dedupeTestMagnet + "&dn=renamed&tr=udp%3A%2F%2Ftwo%3A80", Kind: core.InputMagnet}
	_, err = h.s.Create(ctx, again, core.TaskOptions{})
	existing, ok := core.DuplicateTaskID(err)
	if !ok || existing != id {
		t.Fatalf("duplicate error=%v, want existing id %s", err, id)
	}

	found, ok, err := h.st.FindTaskByDedupeKey(ctx, dedupe.Key(in))
	if err != nil || !ok || found != id {
		t.Fatalf("persisted key lookup: id=%s ok=%v err=%v", found, ok, err)
	}

	// An explicit force is the escape hatch for intentional parallel downloads.
	forced, err := h.s.Create(ctx, core.Input{Raw: again.Raw, Kind: core.InputMagnet, Force: true}, core.TaskOptions{})
	if err != nil || forced == id || forced == "" {
		t.Fatalf("forced create: id=%s err=%v", forced, err)
	}
}

func TestCanceledTaskCanBeReadded(t *testing.T) {
	h := newHarness(t, 1<<10)
	ctx := context.Background()
	in := core.Input{Raw: dedupeTestMagnet, Kind: core.InputMagnet}
	id, err := h.s.Create(ctx, in, core.TaskOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.s.Cancel(ctx, id); err != nil {
		t.Fatal(err)
	}
	fresh, err := h.s.Create(ctx, in, core.TaskOptions{})
	if err != nil || fresh == id || fresh == "" {
		t.Fatalf("re-add after cancel: id=%s err=%v", fresh, err)
	}
}

func TestRecoverBackfillsExistingTasks(t *testing.T) {
	h := newHarness(t, 1<<10)
	ctx := context.Background()
	now := time.Now().UnixMilli()
	old := &core.Task{
		ID: core.NewID(), State: core.StateFailed,
		Input: dedupeTestMagnet, InputKind: core.InputMagnet,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := h.st.InsertTask(ctx, old); err != nil {
		t.Fatal(err)
	}
	h.s.backfillDedupeKeys(ctx)

	_, err := h.s.Create(ctx, core.Input{Raw: dedupeTestMagnet + "&dn=new", Kind: core.InputMagnet}, core.TaskOptions{})
	existing, ok := core.DuplicateTaskID(err)
	if !ok || existing != old.ID {
		t.Fatalf("backfilled row not recognised: err=%v", err)
	}
}
