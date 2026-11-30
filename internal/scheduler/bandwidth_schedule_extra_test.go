package scheduler

import (
	"testing"
	"time"

	"github.com/asdfgh129/gobitmule/internal/config"
)

func TestParseClockAndSmallInt(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
		ok   bool
	}{
		{"00:00", 0, true},
		{"9:05", 545, true},
		{" 23:59 ", 1439, true},
		{"24:00", 0, false},
		{"12:60", 0, false},
		{"12", 0, false},
		{"12:30:00", 0, false},
		{"1x:30", 0, false},
		{"12:3x", 0, false},
		{"123:30", 0, false},
		{"", 0, false},
	} {
		got, ok := parseClock(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseClock(%q) = (%d,%v), want (%d,%v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	for _, tc := range []struct {
		in   string
		want int
		ok   bool
	}{
		{"0", 0, true}, {"9", 9, true}, {"42", 42, true},
		{" 7 ", 7, true}, {"", 0, false}, {"123", 0, false}, {"a", 0, false},
	} {
		got, ok := parseSmallInt(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseSmallInt(%q) = (%d,%v)", tc.in, got, ok)
		}
	}
}

func TestDayMatchesAllAliases(t *testing.T) {
	days := []time.Weekday{
		time.Sunday, time.Monday, time.Tuesday, time.Wednesday,
		time.Thursday, time.Friday, time.Saturday,
	}
	aliases := [][]string{
		{"sun", "sunday", "0"}, {"mon", "monday", "1"},
		{"tue", "tuesday", "2"}, {"wed", "wednesday", "3"},
		{"thu", "thursday", "4"}, {"fri", "friday", "5"},
		{"sat", "saturday", "6"},
	}
	for i, day := range days {
		for _, alias := range aliases[i] {
			if !dayMatches([]string{alias}, day) {
				t.Errorf("dayMatches(%q, %v) = false", alias, day)
			}
			for j, other := range days {
				if j != i && dayMatches([]string{alias}, other) {
					t.Errorf("dayMatches(%q, %v) = true, should be false", alias, other)
				}
			}
		}
	}
	for _, wildcard := range []string{"", "daily", "everyday", "all", "*", " EVERYDAY "} {
		for _, day := range days {
			if !dayMatches([]string{wildcard}, day) {
				t.Errorf("wildcard %q did not match %v", wildcard, day)
			}
		}
	}
	if !dayMatches(nil, time.Wednesday) {
		t.Fatal("empty day list must match every day")
	}
	for _, day := range days {
		weekday := day >= time.Monday && day <= time.Friday
		if got := dayMatches([]string{"weekdays"}, day); got != weekday {
			t.Errorf("weekdays on %v = %v", day, got)
		}
		weekend := day == time.Saturday || day == time.Sunday
		if got := dayMatches([]string{"weekends"}, day); got != weekend {
			t.Errorf("weekends on %v = %v", day, got)
		}
		if dayMatches([]string{"unknown"}, day) {
			t.Errorf("unknown alias matched %v", day)
		}
	}
	if got := previousDay(time.Sunday); got != time.Saturday {
		t.Errorf("previousDay(Sunday) = %v", got)
	}
	if got := previousDay(time.Monday); got != time.Sunday {
		t.Errorf("previousDay(Monday) = %v", got)
	}
}

func TestWindowMatches(t *testing.T) {
	w := config.BandwidthWindow{Start: "09:00", End: "17:00", Days: []string{"weekdays"}}
	at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC) // Monday 09:00
	if !windowMatches(w, at) {
		t.Fatal("09:00 must be inside 09:00-17:00")
	}
	if windowMatches(w, at.Add(8*time.Hour)) {
		t.Fatal("17:00 is exclusive end")
	}
	if windowMatches(w, at.Add(-24*time.Hour)) { // Sunday
		t.Fatal("weekday window must not match Sunday")
	}

	overnight := config.BandwidthWindow{Start: "22:00", End: "06:00", Days: []string{"fri"}}
	friEvening := time.Date(2026, 12, 4, 23, 0, 0, 0, time.UTC)
	satEarly := time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)
	sunEarly := time.Date(2026, 12, 6, 3, 0, 0, 0, time.UTC)
	if !windowMatches(overnight, friEvening) || !windowMatches(overnight, satEarly) {
		t.Fatal("Friday 22:00-06:00 must cover Friday evening and Saturday early hours")
	}
	if windowMatches(overnight, sunEarly) {
		t.Fatal("overnight window must not cover Sunday")
	}

	for _, bad := range []config.BandwidthWindow{
		{Start: "bad", End: "06:00"},
		{Start: "22:00", End: "bad"},
	} {
		if windowMatches(bad, friEvening) {
			t.Errorf("invalid window must not match: %+v", bad)
		}
	}
}
