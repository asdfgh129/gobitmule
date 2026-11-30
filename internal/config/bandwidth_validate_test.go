package config

import (
	"strings"
	"testing"
)

func TestValidateBandwidthSchedule(t *testing.T) {
	for _, tc := range []struct {
		name    string
		window  BandwidthWindow
		wantErr string
	}{
		{
			name:    "invalid start clock",
			window:  BandwidthWindow{Start: "25:00", End: "06:00"},
			wantErr: "start/end must be HH:MM",
		},
		{
			name:    "invalid end clock",
			window:  BandwidthWindow{Start: "22:00", End: "bad"},
			wantErr: "start/end must be HH:MM",
		},
		{
			name:    "same start and end",
			window:  BandwidthWindow{Start: "09:00", End: " 09:00 "},
			wantErr: "start and end must differ",
		},
		{
			name:    "bad download rate",
			window:  BandwidthWindow{Start: "01:00", End: "02:00", MaxDownloadRate: "fast"},
			wantErr: "maxDownloadRate",
		},
		{
			name:    "bad upload rate",
			window:  BandwidthWindow{Start: "01:00", End: "02:00", MaxUploadRate: "veryfast"},
			wantErr: "maxUploadRate",
		},
		{
			name:    "unknown weekday",
			window:  BandwidthWindow{Start: "01:00", End: "02:00", Days: []string{"funday"}},
			wantErr: "unknown day",
		},
		{
			name: "valid full window",
			window: BandwidthWindow{
				Start: "22:00", End: "06:00", Days: []string{"weekdays", "0"},
				MaxDownloadRate: "1MiB/s", MaxUploadRate: "512KiB/s",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Defaults()
			cfg.Global.BandwidthSchedule = []BandwidthWindow{tc.window}
			err := cfg.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}
