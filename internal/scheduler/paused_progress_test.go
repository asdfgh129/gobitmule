package scheduler

import (
	"testing"

	"github.com/asdfgh129/gobitmule/internal/core"
)

func newProgressTestScheduler() *Scheduler {
	return &Scheduler{
		liveProgress:   make(map[core.TaskID]int64),
		liveUploaded:   make(map[core.TaskID]int64),
		pausedProgress: make(map[core.TaskID]int64),
		pausedUploaded: make(map[core.TaskID]int64),
	}
}

// TestPausedTaskKeepsFrozenProgress pins the 2026-12-01 macOS finding: after
// Pause the API reported bytesDone=0 for an eD2k task that had already pulled
// 26 MiB, because run() drops the live overlay and bytes_done only counts
// committed chunks (which an engine-owned transfer has none of). The frozen
// sample must survive the pause and be thawed back into the live overlay on
// resume (docs/28).
func TestPausedTaskKeepsFrozenProgress(t *testing.T) {
	s := newProgressTestScheduler()
	const pulled = int64(26_611_274)

	s.setLiveProgress("t1", pulled)
	s.freezeLiveProgress("t1")
	// What run()'s deferred cleanup does once the pause cancels its context.
	s.clearLiveProgress("t1")

	paused := &core.Task{ID: "t1", State: core.StatePaused, BytesTotal: 6_518_974_464}
	s.applyLiveProgress(paused)
	if paused.BytesDone != pulled {
		t.Fatalf("paused bytesDone = %d, want %d", paused.BytesDone, pulled)
	}

	// Resume: run() thaws the frozen sample so the reported bytes never dip.
	s.thawLiveProgress("t1")
	running := &core.Task{ID: "t1", State: core.StateRunning, BytesTotal: 6_518_974_464}
	s.applyLiveProgress(running)
	if running.BytesDone != pulled {
		t.Fatalf("resumed bytesDone = %d, want %d", running.BytesDone, pulled)
	}

	// After thaw the frozen copy is gone: a task with no live sample reports
	// the committed count again instead of resurrecting the old value.
	s.clearLiveProgress("t1")
	after := &core.Task{ID: "t1", State: core.StateRunning, BytesTotal: 6_518_974_464}
	s.applyLiveProgress(after)
	if after.BytesDone != 0 {
		t.Fatalf("stale frozen progress leaked: %d", after.BytesDone)
	}
}

// A non-paused task must never read the frozen map: only Paused rows are
// allowed to fall back to it.
func TestFrozenProgressOnlyAppliesToPausedTasks(t *testing.T) {
	s := newProgressTestScheduler()
	s.setLiveProgress("t2", 4096)
	s.freezeLiveProgress("t2")
	s.clearLiveProgress("t2")

	for _, state := range []core.TaskState{core.StateRunning, core.StateReady, core.StateFailed, core.StateCanceled} {
		task := &core.Task{ID: "t2", State: state, BytesTotal: 1 << 20}
		s.applyLiveProgress(task)
		if task.BytesDone != 0 {
			t.Fatalf("state %s picked up frozen progress: %d", state, task.BytesDone)
		}
	}
}
