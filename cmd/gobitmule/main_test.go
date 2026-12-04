package main

import (
	"reflect"
	"testing"
)

func TestRoute(t *testing.T) {
	tests := []struct {
		name string
		args []string
		kind routeKind
		rest []string
	}{
		{"no args starts daemon", nil, routeDaemon, nil},
		{"daemon flags", []string{"--config", "config.yaml"}, routeDaemon, []string{"--config", "config.yaml"}},
		{"explicit daemon", []string{"daemon", "--listen", ":0"}, routeDaemon, []string{"--listen", ":0"}},
		{"ctl prefix", []string{"ctl", "list"}, routeCLI, []string{"list"}},
		{"direct cli", []string{"add", "magnet:?xt=urn:btih:abc"}, routeCLI, []string{"add", "magnet:?xt=urn:btih:abc"}},
		{"help", []string{"help"}, routeHelp, nil},
		{"unknown", []string{"bogus"}, routeUnknown, []string{"bogus"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kind, rest := route(tc.args)
			if kind != tc.kind || !reflect.DeepEqual(rest, tc.rest) {
				t.Fatalf("route(%v) = (%v, %v), want (%v, %v)", tc.args, kind, rest, tc.kind, tc.rest)
			}
		})
	}
}
