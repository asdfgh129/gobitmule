package goed2k

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
	kadproto "github.com/asdfgh129/gobitmule/internal/ed2k/protocol/kad"
)

// A search result must keep the peer that advertised the file: without it a
// download started from the Web console has no sources until the next server
// or KAD query completes (docs/27 §8.9).
func TestSearchResultCarriesKADSourceEndpoint(t *testing.T) {
	hash := protocol.MustHashFromString("26DFB3060428ACECE9EC8864DE7126AE")
	entry := kadproto.SearchEntry{
		ID: kadproto.NewID(hash),
		Tags: []kadproto.Tag{
			{Type: kadproto.TagTypeString, ID: protocol.FTFilename, String: "test.iso"},
			{Type: kadproto.TagTypeUint32, ID: protocol.FTFileSize, UInt64: 4096},
			// 0x75010001 is a high ID in KAD/network byte order.
			{Type: kadproto.TagTypeUint32, ID: kadproto.TagSourceIP, UInt64: 0x75010001},
			{Type: kadproto.TagTypeUint16, ID: kadproto.TagSourcePort, UInt64: 4662},
			{Type: kadproto.TagTypeUint8, ID: kadproto.TagSourceType, UInt64: 1},
		},
	}
	result := makeSearchResultFromKAD(entry)
	endpoint, ok := entry.SourceEndpoint()
	if !ok || !endpoint.Defined() || IsLowID(endpoint.IP()) {
		t.Fatalf("test entry did not yield a high-ID endpoint: ok=%t ep=%s", ok, endpoint)
	}
	if len(result.SourceEndpoints) != 1 || result.SourceEndpoints[0] != endpoint.String() {
		t.Fatalf("result endpoints = %v, want [%s]", result.SourceEndpoints, endpoint)
	}
	link := result.ED2KLink()
	if !strings.Contains(link, "/sources/"+endpoint.String()+"/") {
		t.Fatalf("ed2k link has no source hint: %q", link)
	}

	// The same hash found twice must not duplicate the hint.
	task := newSearchTask(7, SearchParams{}, CurrentTime())
	task.mergeResult(result)
	serverResult := result
	serverResult.Source = SearchResultServer
	task.mergeResult(serverResult)
	got := task.snapshot().Results[0].SourceEndpoints
	if len(got) != 1 || got[0] != endpoint.String() {
		t.Fatalf("merged endpoints = %v, want one %s", got, endpoint)
	}
}

func TestSeedTransferPeersAcceptsOnlyValidHighIDs(t *testing.T) {
	session := NewSession(NewSettings())
	transfer, err := NewTransfer(session, AddTransferParams{
		Hash:       protocol.MustHashFromString("26DFB3060428ACECE9EC8864DE7126AE"),
		CreateTime: CurrentTime(),
		Size:       4096,
	})
	if err != nil {
		t.Fatalf("NewTransfer: %v", err)
	}
	added := seedTransferPeers(transfer, []string{
		"117.1.0.1:4662",  // high ID
		"0.2.3.4:4662",    // LowID (network-order clientID < 16777216): not diallable
		"117.1.0.2:4662",  // high ID
		"117.1.0.1:4662",  // duplicate
		"not-an-endpoint", // malformed
		"117.1.0.3:99999", // invalid port
	})
	if added != 2 {
		t.Fatalf("seeded %d peers, want 2", added)
	}
	if len(transfer.policy.peers) != 2 {
		t.Fatalf("peer policy has %d entries, want 2", len(transfer.policy.peers))
	}
}

func TestClientStopAbortsTransfersAndDropsThemFromState(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	c := NewClient(NewSettings())
	c.SetStatePath(statePath)
	handle, err := c.AddTransfer(AddTransferParams{
		Hash:       protocol.MustHashFromString("26DFB3060428ACECE9EC8864DE7126AE"),
		CreateTime: CurrentTime(),
		Size:       4096,
		FilePath:   filepath.Join(t.TempDir(), "aborted.bin"),
	})
	if err != nil {
		t.Fatalf("AddTransfer: %v", err)
	}
	if err := c.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !handle.transfer.IsAborted() {
		t.Fatal("Stop did not abort the active transfer")
	}
	state, err := NewFileClientStateStore(statePath).Load()
	if err != nil {
		t.Fatalf("Load state: %v", err)
	}
	if len(state.Transfers) != 0 {
		t.Fatalf("state kept %d aborted transfers, want 0", len(state.Transfers))
	}
}
