package config

import "testing"

func TestIsClock(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"00:00", true},
		{"9:05", true},    // single-digit hour is accepted
		{" 23:59 ", true}, // surrounding whitespace is trimmed
		{"23:5", true},
		{"24:00", false}, // hour over 23
		{"12:60", false}, // minute over 59
		{"12", false},    // no colon
		{"12:30:00", false},
		{"1x:30", false},  // non-digit hour
		{"12:3x", false},  // non-digit minute
		{"123:30", false}, // over 2 digits
		{"-1:30", false},
		{"  :30", false}, // empty hour
		{"12:", false},   // empty minute
		{"", false},
	} {
		if got := isClock(tc.in); got != tc.want {
			t.Errorf("isClock(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestClockNumber(t *testing.T) {
	for _, tc := range []struct {
		value  string
		max    int
		wantN  int
		wantOK bool
	}{
		{"0", 23, 0, true},
		{"09", 23, 9, true},
		{"23", 23, 23, true},
		{"24", 23, 0, false},
		{"59", 59, 59, true},
		{"60", 59, 0, false},
		{"1", 5, 1, true},
		{"6", 5, 0, false},
		{" 7 ", 9, 7, true},
		{"", 9, 0, false},
		{"123", 200, 0, false}, // over 2 digits even when under max
		{"a", 9, 0, false},
		{"-", 9, 0, false},
	} {
		n, ok := clockNumber(tc.value, tc.max)
		if n != tc.wantN || ok != tc.wantOK {
			t.Errorf("clockNumber(%q,%d) = (%d,%v), want (%d,%v)",
				tc.value, tc.max, n, ok, tc.wantN, tc.wantOK)
		}
	}
}

func TestIsWeekdayName(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"daily", true}, {"EVERYDAY", true}, {"all", true}, {"*", true},
		{"sun", true}, {"Sunday", true}, {"0", true},
		{"mon", true}, {"MONDAY", true}, {"1", true},
		{"tue", true}, {"tuesday", true}, {"2", true},
		{"wed", true}, {"wednesday", true}, {"3", true},
		{"thu", true}, {"thursday", true}, {"4", true},
		{"fri", true}, {"friday", true}, {"5", true},
		{"sat", true}, {"saturday", true}, {"6", true},
		{"weekday", true}, {"weekdays", true},
		{"weekend", true}, {"WEEKENDS", true},
		{"", true}, {"  Mon  ", true},
		{"7", false}, {"funday", false}, {"mon-fri", false},
	} {
		if got := isWeekdayName(tc.in); got != tc.want {
			t.Errorf("isWeekdayName(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
