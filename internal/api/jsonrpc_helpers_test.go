package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/core"
)

func TestGIDMapRoundTrip(t *testing.T) {
	m := newGIDMap()
	id := core.TaskID("01JTEST0000000000000000000")
	g1 := m.put(id)
	if len(g1) != rpcGIDBytes*2 {
		t.Fatalf("gid length = %d", len(g1))
	}
	if g2 := m.put(id); g2 != g1 {
		t.Fatalf("gid not stable: %q vs %q", g1, g2)
	}
	if got, ok := m.task(g1); !ok || got != id {
		t.Fatalf("task(%q) = %q, %v", g1, got, ok)
	}
	if _, ok := m.task("missing"); ok {
		t.Fatal("unknown gid must not resolve")
	}
	if newGID(id) != g1 {
		t.Fatal("newGID must be deterministic")
	}
}

func TestExtractRPCParams(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		wantN  int
		wantTK string
	}{
		{`[]`, 0, ""},
		{`[1,2]`, 2, ""},
		{`["token:secret",1]`, 1, "secret"},
		{`"token:secret"`, 1, ""}, // non-array is a single positional param, no token
		{``, 0, ""},
		{`{"a":1}`, 1, ""},
	} {
		params, tok := extractRPCParams(json.RawMessage(tc.raw))
		if len(params) != tc.wantN || tok != tc.wantTK {
			t.Errorf("extractRPCParams(%q) = %d params, token %q", tc.raw, len(params), tok)
		}
	}
}

func TestRPCAuthorized(t *testing.T) {
	open := &Server{}
	if !open.rpcAuthorized("anything") {
		t.Fatal("no-auth server must authorize")
	}
	secured := &Server{requireAuth: true, authToken: "s3cret"}
	if !secured.rpcAuthorized("s3cret") || secured.rpcAuthorized("wrong") || secured.rpcAuthorized("") {
		t.Fatal("token comparison must be exact")
	}
}

func TestAria2Helpers(t *testing.T) {
	for _, tc := range []struct {
		state core.TaskState
		want  string
	}{
		{core.StateCompleted, "complete"},
		{core.StateSeeding, "complete"},
		{core.StatePaused, "paused"},
		{core.StateFailed, "error"},
		{core.StateCanceled, "removed"},
		{core.StatePending, "waiting"},
		{core.StateResolving, "waiting"},
		{core.StateReady, "waiting"},
		{core.StateRunning, "active"},
		{core.StatePostProcessing, "active"},
	} {
		if got := aria2Status(tc.state); got != tc.want {
			t.Errorf("aria2Status(%v) = %q, want %q", tc.state, got, tc.want)
		}
	}

	id := core.TaskID("01NOTIFY00000000000000000")
	for _, tc := range []struct {
		event core.Event
		want  string
	}{
		{core.Event{Type: core.EventTaskCreated, TaskID: id}, "aria2.onDownloadStart"},
		{core.Event{Type: core.EventTaskState, TaskID: id, Payload: map[string]any{"state": core.StatePaused}}, "aria2.onDownloadPause"},
		{core.Event{Type: core.EventTaskState, TaskID: id, Payload: map[string]any{"state": core.StateCompleted}}, "aria2.onDownloadComplete"},
		{core.Event{Type: core.EventTaskState, TaskID: id, Payload: map[string]any{"state": core.StateSeeding}}, "aria2.onDownloadComplete"},
		{core.Event{Type: core.EventTaskState, TaskID: id, Payload: map[string]any{"state": core.StateFailed}}, "aria2.onDownloadError"},
		{core.Event{Type: core.EventTaskState, TaskID: id, Payload: map[string]any{"state": core.StateCanceled}}, "aria2.onDownloadStop"},
		{core.Event{Type: core.EventTaskState, TaskID: id}, ""},
		{core.Event{Type: "unrelated", TaskID: id}, ""},
	} {
		method, gid := aria2Notification(tc.event)
		if method != tc.want {
			t.Errorf("aria2Notification(%v) method = %q, want %q", tc.event.Type, method, tc.want)
		}
		if tc.want != "" && gid != newGID(id) {
			t.Errorf("aria2Notification gid = %q", gid)
		}
	}
}

func TestApplyRPCOptionsBranches(t *testing.T) {
	opt := &core.TaskOptions{}
	applyRPCOptions(opt, json.RawMessage(`{"dir":"/tmp","out":"a.bin","max-download-limit":"1MiB/s","split":8,"bt-max-peers":99}`))
	if opt.Dir != "/tmp" || opt.Out != "a.bin" || opt.MaxDownloadLimit != "1MiB/s" || opt.MaxConnections != 8 {
		t.Fatalf("options = %+v", opt)
	}
	// Malformed JSON and non-positive split leave options untouched.
	applyRPCOptions(opt, json.RawMessage(`not json`))
	applyRPCOptions(opt, json.RawMessage(`{"split":-1}`))
	if opt.Dir != "/tmp" || opt.Out != "a.bin" || opt.MaxDownloadLimit != "1MiB/s" || opt.MaxConnections != 8 {
		t.Fatalf("invalid options mutated state: %+v", opt)
	}
}

func TestJSONRPCDisabledAndPreflight(t *testing.T) {
	s := &Server{}
	for _, tc := range []struct {
		name string
		fn   http.HandlerFunc
	}{
		{"jsonRPC", s.jsonRPC},
		{"preflight", s.jsonRPCPreflight},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/jsonrpc", strings.NewReader(`{}`))
			tc.fn(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404", rec.Code)
			}
		})
	}
}

func TestRandomBytes(t *testing.T) {
	b := randomBytes(16)
	if len(b) != 16 {
		t.Fatalf("len = %d", len(b))
	}
	if string(b) == string(make([]byte, 16)) {
		t.Fatal("randomBytes returned all zeros")
	}
}

func TestJSONRPCHandlerBranches(t *testing.T) {
	s, _ := newRPCServer(t, true)
	if s.rpc == nil {
		t.Fatal("RPC facade must be wired when config enables it")
	}

	for _, tc := range []struct {
		name, body string
		wantCode   int
		wantErr    string
	}{
		{"parse error", "{", http.StatusOK, "parse error"},
		{"invalid request", `{"jsonrpc":"1.0","method":"x","id":1}`, http.StatusOK, "invalid request"},
		{"empty batch", `[]`, http.StatusOK, "empty batch"},
		{"method not found", `{"jsonrpc":"2.0","method":"no.such.method","id":1}`, http.StatusOK, "Method not found"},
		{"valid listMethods", `{"jsonrpc":"2.0","method":"system.listMethods","id":1}`, http.StatusOK, ""},
		{"batch with one valid", `[{"jsonrpc":"2.0","method":"system.listNotifications","id":2}]`, http.StatusOK, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/jsonrpc", strings.NewReader(tc.body))
			s.jsonRPC(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantCode)
			}
			if tc.wantErr != "" && !strings.Contains(rec.Body.String(), tc.wantErr) {
				t.Fatalf("body = %q, want containing %q", rec.Body.String(), tc.wantErr)
			}
			if tc.wantErr == "" && !strings.Contains(rec.Body.String(), "result") {
				t.Fatalf("body = %q, want a result", rec.Body.String())
			}
		})
	}
}

func TestJSONRPCPreflightWithFacade(t *testing.T) {
	s, _ := newRPCServer(t, true)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodOptions, "/jsonrpc", nil)
	req.Header.Set("Origin", "http://example.org")
	s.jsonRPCPreflight(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "http://example.org" {
		t.Fatalf("CORS headers missing: %v", rec.Header())
	}
}

func TestJSONRPCParameterValidation(t *testing.T) {
	s, _ := newRPCServer(t, true)

	for _, tc := range []struct {
		name, body, want string
	}{
		{"addUri no params", `{"jsonrpc":"2.0","method":"addUri","params":[],"id":1}`, "requires a URI array"},
		{"addUri bad uri", `{"jsonrpc":"2.0","method":"addUri","params":[{"not":"an array"}],"id":2}`, "requires a non-empty URI array"},
		{"pause missing gid", `{"jsonrpc":"2.0","method":"pause","params":[],"id":4}`, "missing GID"},
		{"pause invalid gid", `{"jsonrpc":"2.0","method":"pause","params":[123],"id":5}`, "invalid GID"},
		{"pause unknown gid", `{"jsonrpc":"2.0","method":"pause","params":["deadbeef"],"id":6}`, "GID not found"},
		{"remove missing gid", `{"jsonrpc":"2.0","method":"remove","params":[],"id":7}`, "missing GID"},
		{"tellStatus missing gid", `{"jsonrpc":"2.0","method":"tellStatus","params":[],"id":8}`, "missing GID"},
		{"getUris missing gid", `{"jsonrpc":"2.0","method":"getUris","params":[],"id":9}`, "missing GID"},
		{"getFiles missing gid", `{"jsonrpc":"2.0","method":"getFiles","params":[],"id":10}`, "missing GID"},
		{"getPeers missing gid", `{"jsonrpc":"2.0","method":"getPeers","params":[],"id":11}`, "missing GID"},
		{"getServers missing gid", `{"jsonrpc":"2.0","method":"getServers","params":[],"id":12}`, "missing GID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/jsonrpc", strings.NewReader(tc.body))
			s.jsonRPC(rec, req)
			body := rec.Body.String()
			if tc.want != "" && !strings.Contains(body, tc.want) {
				t.Fatalf("body = %q, want containing %q", body, tc.want)
			}
			if tc.want == "" && strings.Contains(body, `"error"`) {
				t.Fatalf("unexpected error: %s", body)
			}
		})
	}
}
