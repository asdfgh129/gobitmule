package ed2ktransport

import (
	"testing"

	goed2k "github.com/asdfgh129/gobitmule/internal/ed2k"
)

func TestReportEngineProgress(t *testing.T) {
	// Nil handle and handles without status are skipped.
	if v, ok := reportEngineProgress(nil, nil); ok || v != 0 {
		t.Fatalf("nil handle = %d, %v", v, ok)
	}
	if v, ok := reportEngineProgress(nil, &fakeHandle{}); ok || v != 0 {
		t.Fatalf("plain handle = %d, %v", v, ok)
	}

	// statusFakeHandle exposes only TotalDone; the defensive fallback uses it
	// when TotalReceived is behind.
	h := &statusFakeHandle{fakeHandle: &fakeHandle{}}
	h.done.Store(500)
	if v, ok := reportEngineProgress(nil, h); !ok || v != 500 {
		t.Fatalf("done fallback = %d, %v", v, ok)
	}

	// TotalReceived is preferred when it leads (smooth per-fragment updates).
	lead := &progressStatusHandle{received: 800, done: 500}
	if v, ok := reportEngineProgress(nil, lead); !ok || v != 800 {
		t.Fatalf("received counter = %d, %v", v, ok)
	}

	// Report callback receives the sampled value.
	var got int64
	if v, ok := reportEngineProgress(func(n int64) { got = n }, h); !ok || v != 500 || got != 500 {
		t.Fatalf("callback = %d (got=%d), %v", v, got, ok)
	}
}

func TestReportEngineUpload(t *testing.T) {
	// Nil callback or nil handle: skipped.
	if v, ok := reportEngineUpload(nil, &statusFakeHandle{}); ok || v != 0 {
		t.Fatalf("nil callback = %d, %v", v, ok)
	}
	if v, ok := reportEngineUpload(func(int64) {}, nil); ok || v != 0 {
		t.Fatalf("nil handle = %d, %v", v, ok)
	}
	if v, ok := reportEngineUpload(func(int64) {}, &fakeHandle{}); ok || v != 0 {
		t.Fatalf("plain handle = %d, %v", v, ok)
	}

	var got int64
	up := func(n int64) { got = n }
	h := &statusFakeHandle{fakeHandle: &fakeHandle{}}
	if v, ok := reportEngineUpload(up, h); !ok || v != 0 || got != 0 {
		t.Fatalf("zero upload = %d, %v (got=%d)", v, ok, got)
	}
	// A custom handle with a positive Upload value is forwarded verbatim.
	ph := &uploadStatusHandle{upload: 4096}
	if v, ok := reportEngineUpload(up, ph); !ok || v != 4096 || got != 4096 {
		t.Fatalf("upload = %d, %v (got=%d)", v, ok, got)
	}
	// Negative counters clamp to zero.
	ph.upload = -10
	if v, ok := reportEngineUpload(up, ph); !ok || v != 0 || got != 0 {
		t.Fatalf("negative upload = %d, %v (got=%d)", v, ok, got)
	}
}

type uploadStatusHandle struct {
	*fakeHandle
	upload int64
}

func (h *uploadStatusHandle) GetStatus() goed2k.TransferStatus {
	return goed2k.TransferStatus{Upload: h.upload}
}

type progressStatusHandle struct {
	*fakeHandle
	received, done int64
}

func (h *progressStatusHandle) GetStatus() goed2k.TransferStatus {
	return goed2k.TransferStatus{TotalReceived: h.received, TotalDone: h.done}
}
