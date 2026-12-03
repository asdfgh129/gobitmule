package api

import (
	"context"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/core"
)

type fakeTaskRuntimeProvider struct {
	calledHash string
	snapshot   TaskRuntimeSnapshot
	ok         bool
}

func (f *fakeTaskRuntimeProvider) TaskRuntime(_ context.Context, hash string) (TaskRuntimeSnapshot, bool) {
	f.calledHash = hash
	return f.snapshot, f.ok
}

func TestEnrichRuntimeFromEngine(t *testing.T) {
	const hash = "7221BFD00304905F4C282A1FBB5E9586"
	p := &fakeTaskRuntimeProvider{snapshot: TaskRuntimeSnapshot{
		DownloadRate: 1234, UploadRate: 56, DownloadUsers: 2, UploadUsers: 1,
	}, ok: true}
	s := &Server{runtime: p}
	task := &core.Task{Input: "ed2k://|file|name|1234|" + hash + "|/"}
	s.enrichRuntime(context.Background(), task)
	if p.calledHash != hash {
		t.Fatalf("provider hash = %q, want %q", p.calledHash, hash)
	}
	if task.DownloadRate != 1234 || task.UploadRate != 56 || task.DownloadUsers != 2 || task.UploadUsers != 1 {
		t.Fatalf("task runtime not enriched: %+v", task)
	}
}

func TestNewWiresTaskRuntimeProvider(t *testing.T) {
	// Regression: daemon.go passes Options.Runtime, but New() used to drop it,
	// leaving s.runtime nil so every task list/detail had no live speed columns.
	const hash = "7221BFD00304905F4C282A1FBB5E9586"
	p := &fakeTaskRuntimeProvider{snapshot: TaskRuntimeSnapshot{
		DownloadRate: 4321, UploadRate: 65, DownloadUsers: 3, UploadUsers: 2,
	}, ok: true}
	s := New(Options{Runtime: p})
	if s.runtime == nil {
		t.Fatal("New(Options{Runtime: ...}) did not wire the runtime provider")
	}
	task := &core.Task{Input: "ed2k://|file|name|1234|" + hash + "|/"}
	s.enrichRuntime(context.Background(), task)
	if p.calledHash != hash || task.DownloadRate != 4321 || task.UploadUsers != 2 {
		t.Fatalf("constructor-wired runtime not used: providerHash=%q task=%+v", p.calledHash, task)
	}
}

func TestEnrichRuntimeKeepsZerosWithoutEngine(t *testing.T) {
	s := &Server{runtime: &fakeTaskRuntimeProvider{ok: false}}
	task := &core.Task{}
	s.enrichRuntime(context.Background(), task)
	if task.DownloadRate != 0 || task.UploadUsers != 0 {
		t.Fatalf("runtime should stay unset without an engine: %+v", task)
	}
}

func TestEnrichSourcesDerivesUploaders(t *testing.T) {
	const hash = "7221BFD00304905F4C282A1FBB5E9586"
	provider := &fakeTaskSourceProvider{sources: []core.TaskSource{
		{Endpoint: "1.2.3.4:4662", State: "downloading", DownloadSpeed: 100},
		{Endpoint: "5.6.7.8:4662", State: "connected", LocalUploadState: "uploading", UploadSpeed: 42, UploadedBytes: 2048},
		{Endpoint: "9.9.9.9:4662", State: "queued", LocalUploadState: "queued", QueueRank: 7},
	}}
	s := &Server{sources: provider}
	d := &core.TaskDetail{}
	d.Input = "ed2k://|file|name|1234|" + hash + "|/"
	s.enrichSources(context.Background(), d)
	if len(d.Uploaders) != 2 {
		t.Fatalf("uploaders = %+v, want the two local upload clients", d.Uploaders)
	}
	if d.Uploaders[0].Endpoint != "5.6.7.8:4662" || d.Uploaders[1].QueueRank != 7 {
		t.Fatalf("wrong uploaders derived: %+v", d.Uploaders)
	}
}
