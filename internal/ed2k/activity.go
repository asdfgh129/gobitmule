package goed2k

import (
	"log/slog"

	"github.com/asdfgh129/gobitmule/internal/ed2k/internal/logx"
)

// ActivityRecord is a redacted engine log entry surfaced to the daemon's event
// timeline. Args keep the original structured slog fields where available.
type ActivityRecord struct {
	Level   slog.Level
	Message string
	Args    []any
}

// SubscribeActivity registers an observer for eMule protocol activity. It is
// independent of the slog logger level, so a quiet info-level daemon still
// records source lookups and peer answers in the Web console.
func SubscribeActivity(fn func(ActivityRecord)) func() {
	if fn == nil {
		return func() {}
	}
	return logx.AddObserver(func(r logx.Record) {
		fn(ActivityRecord{Level: r.Level, Message: r.Message, Args: r.Args})
	})
}
