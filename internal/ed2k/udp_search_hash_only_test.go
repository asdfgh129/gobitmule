package goed2k

import (
	"testing"

	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
	serverproto "github.com/asdfgh129/gobitmule/internal/ed2k/protocol/server"
)

// TestOnUDPSearchResultsSkipsHashOnlyEntries pins the triage split for
// OP_GLOBSEARCHRES answers: a hash-index-only server sends entries with no
// FT_FILENAME tag, which a keyword query can never match. Those must be counted
// as hash_only rather than silently folded into "filtered", otherwise a server
// that answers 9 entries and contributes 0 looks like a matcher bug
// (docs/27 §3).
func TestOnUDPSearchResultsSkipsHashOnlyEntries(t *testing.T) {
	s := &Session{}
	task := newSearchTask(1, SearchParams{Query: "ubuntu 26.04"}, 0)
	s.activeSearch = task

	named := protocol.MustHashFromString("AA000000000000000000000000000001")
	hashOnly := protocol.MustHashFromString("BB000000000000000000000000000002")
	nonMatching := protocol.MustHashFromString("CC000000000000000000000000000003")

	s.onUDPSearchResults([]serverproto.SharedFileEntry{
		{
			Hash: named,
			Tags: protocol.TagList{
				protocol.NewStringTag(protocol.FTFilename, "ubuntu-26.04.1-desktop-amd64.iso"),
				protocol.NewUInt32Tag(protocol.FTFileSize, 6482409472&0xFFFFFFFF),
			},
		},
		{
			Hash: hashOnly,
			Tags: protocol.TagList{
				protocol.NewUInt32Tag(protocol.FTFileSize, 1234),
				protocol.NewUInt32Tag(protocol.FTSources, 7),
			},
		},
		{
			Hash: nonMatching,
			Tags: protocol.TagList{
				protocol.NewStringTag(protocol.FTFilename, "Collegamento Internet Ubuntu [ITA].pdf"),
			},
		},
	})

	snap := task.snapshot()
	if len(snap.Results) != 1 {
		t.Fatalf("results = %d, want 1 (only the named matching entry)", len(snap.Results))
	}
	if snap.Results[0].Hash != named {
		t.Fatalf("wrong result kept: %+v", snap.Results[0])
	}
}
