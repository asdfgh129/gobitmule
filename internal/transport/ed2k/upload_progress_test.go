package ed2ktransport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/core"
)

// uploadFakeDownloader implements uploadProgressDownloader, the richest seam
// the eD2k transport recognises. It must win over progressDownloader so the
// engine's upload counter reaches the scheduler's UploadSink.
type uploadFakeDownloader struct {
	*fakeDownloader
	progressed int
	uploaded   int
	gotProg    bool
	gotUpload  bool
}

func (d *uploadFakeDownloader) OpenWithProgressAndUpload(ctx context.Context, r *core.Resource,
	report func(int64), upload func(int64)) (io.ReadSeekCloser, int64, error) {
	d.progressed++
	d.gotProg = report != nil
	d.gotUpload = upload != nil
	if report != nil {
		report(4)
	}
	if upload != nil {
		upload(2)
	}
	return d.fakeDownloader.Open(ctx, r)
}

// uploadTestWriter exposes both optional sinks so Run takes the full branch.
type uploadTestWriter struct {
	*testChunkWriter
	progress []int64
	uploaded []int64
}

func (w *uploadTestWriter) ReportProgress(done int64) { w.progress = append(w.progress, done) }
func (w *uploadTestWriter) ReportUploaded(up int64)   { w.uploaded = append(w.uploaded, up) }

func TestRunForwardsUploadProgress(t *testing.T) {
	body := []byte("0123456789abcdef")
	dl := &uploadFakeDownloader{fakeDownloader: &fakeDownloader{body: body, size: 16}}
	w := &uploadTestWriter{testChunkWriter: newTestChunkWriter(16, 4)}
	if err := New(dl).Run(context.Background(), ed2kResource(16), w, &countingBudget{}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if dl.progressed != 1 || !dl.gotProg || !dl.gotUpload {
		t.Fatalf("upload-aware Open not used: calls=%d progress=%v upload=%v",
			dl.progressed, dl.gotProg, dl.gotUpload)
	}
	if len(w.progress) != 1 || w.progress[0] != 4 {
		t.Errorf("progress not forwarded: %v", w.progress)
	}
	if len(w.uploaded) != 1 || w.uploaded[0] != 2 {
		t.Errorf("upload not forwarded: %v", w.uploaded)
	}
	if !bytes.Equal(w.concat(), body) {
		t.Fatalf("committed bytes changed: %q", w.concat())
	}
}

func TestRunUploadSinkWithoutUploadOpen(t *testing.T) {
	// A plain progress downloader + UploadSink writer must still complete:
	// reportUpload is wired to the sink but never invoked by the seam.
	body := []byte("0123456789abcdef")
	dl := &progressFakeDownloader{fakeDownloader: &fakeDownloader{body: body, size: 16}}
	w := &uploadTestWriter{testChunkWriter: newTestChunkWriter(16, 4)}
	if err := New(dl).Run(context.Background(), ed2kResource(16), w, &countingBudget{}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(w.uploaded) != 0 {
		t.Errorf("plain downloader must not report uploads: %v", w.uploaded)
	}
	if !bytes.Equal(w.concat(), body) {
		t.Fatalf("committed bytes changed: %q", w.concat())
	}
}

type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, errors.New("device read error") }

type errReadCloser struct{ errorReader }

func (errReadCloser) Seek(int64, int) (int64, error) { return 0, nil }
func (errReadCloser) Close() error                   { return nil }

type errReadDownloader struct{}

func (errReadDownloader) Open(context.Context, *core.Resource) (io.ReadSeekCloser, int64, error) {
	return errReadCloser{}, 10, nil
}

type nextFailWriter struct{ *testChunkWriter }

func (w *nextFailWriter) Next(context.Context) (core.Chunk, bool, error) {
	return core.Chunk{}, false, errors.New("next failed")
}

func TestRunNextAndReadErrorBranches(t *testing.T) {
	// Next() error surfaces directly.
	w := &nextFailWriter{testChunkWriter: newTestChunkWriter(10, 4)}
	if err := New(&fakeDownloader{body: make([]byte, 10)}).Run(context.Background(),
		ed2kResource(10), w, nil); err == nil || !strings.Contains(err.Error(), "next failed") {
		t.Fatalf("Next error = %v", err)
	}
	// A non-EOF read error is classified as a transient network read error.
	err := New(errReadDownloader{}).Run(context.Background(), ed2kResource(10),
		newTestChunkWriter(10, 4), nil)
	if err == nil || !strings.Contains(err.Error(), "read error") {
		t.Fatalf("read error = %v", err)
	}
}
