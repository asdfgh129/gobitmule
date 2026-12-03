package goed2k

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/asdfgh129/gobitmule/internal/ed2k/protocol"
)

func TestScoreRatioMatchesEMuleCaps(t *testing.T) {
	const mib = int64(1 << 20)
	cases := []struct {
		name       string
		downloaded int64
		uploaded   int64
		want       float64
	}{
		{"below one MiB stays neutral", mib - 1, 1 << 10, 1.0},
		// eMule's linear ramp for the first 9.2 MiB is stricter than sqrt(6).
		{"linear ramp before 9.2 MiB", 4 * mib, 0, 1.856097581},
		{"raw downloaded-twice-uploaded ratio", 100 * mib, 100 * mib, 2.0},
		{"hard cap after 9.2 MiB", 100 * mib, 0, 10.0},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewPeerCreditManager()
			hash := protocol.MustHashFromString(fmt.Sprintf("%032X", i+1))
			m.AddDownloaded(hash, tc.downloaded)
			m.AddUploaded(hash, tc.uploaded)
			got := m.ScoreRatio(hash)
			if math.Abs(got-tc.want) > 1e-6 {
				t.Fatalf("ScoreRatio=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestClientCreditVerifiedSurvivesSnapshotAndJSON(t *testing.T) {
	hash := protocol.MustHashFromString("00223344556677889900AABBCCDDEEFF")
	m := NewPeerCreditManager()
	m.AddDownloaded(hash, 20<<20)
	m.AddUploaded(hash, 5<<20)
	m.MarkVerified(hash)

	states := m.Snapshot()
	if len(states) != 1 {
		t.Fatalf("Snapshot len=%d, want 1", len(states))
	}
	if !states[0].Verified {
		t.Fatal("Snapshot lost Verified")
	}
	data, err := json.Marshal(states)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(data), `"verified":true`) {
		t.Fatalf("verified tag missing from JSON: %s", data)
	}
	var decoded []ClientCreditState
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	restored := NewPeerCreditManager()
	restored.ApplySnapshot(decoded)
	if !restored.IsVerified(hash) {
		t.Fatal("ApplySnapshot lost Verified")
	}
	if got, want := restored.ScoreRatio(hash), m.ScoreRatio(hash); math.Abs(got-want) > 1e-9 {
		t.Fatalf("restored ScoreRatio=%v, want %v", got, want)
	}
}
