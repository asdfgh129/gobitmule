package logx

import (
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
)

// Record is one engine log entry. Observers receive every entry regardless of
// the configured slog level: protocol debug messages are exactly the eMule
// operations users want in the event timeline, while the normal daemon log can
// stay quiet at info level.
type Record struct {
	Level   slog.Level
	Message string
	Args    []any
}

type Observer func(Record)

var (
	mu             sync.RWMutex
	logger         = slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{}))
	observers      = make(map[int]Observer)
	nextObserverID int
	hasObservers   atomic.Bool
)

func SetLogger(l *slog.Logger) {
	mu.Lock()
	defer mu.Unlock()
	if l == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{}))
		return
	}
	logger = l
}

func Logger() *slog.Logger {
	mu.RLock()
	defer mu.RUnlock()
	return logger
}

// AddObserver registers a non-blocking log observer and returns its
// unsubscribe function. Observers must never call AddObserver from inside the
// callback: the snapshot is taken under RLock, then invoked after unlocking.
func AddObserver(fn Observer) func() {
	if fn == nil {
		return func() {}
	}
	mu.Lock()
	nextObserverID++
	id := nextObserverID
	observers[id] = fn
	hasObservers.Store(true)
	mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			mu.Lock()
			delete(observers, id)
			hasObservers.Store(len(observers) > 0)
			mu.Unlock()
		})
	}
}

func publish(level slog.Level, msg string, args []any) {
	if !hasObservers.Load() {
		return
	}
	snapshot := make([]Observer, 0)
	mu.RLock()
	for _, fn := range observers {
		snapshot = append(snapshot, fn)
	}
	mu.RUnlock()
	if len(snapshot) == 0 {
		return
	}
	record := Record{Level: level, Message: msg, Args: append([]any(nil), args...)}
	for _, fn := range snapshot {
		fn(record)
	}
}

func Debug(msg string, args ...any) {
	publish(slog.LevelDebug, msg, args)
	Logger().Debug(msg, args...)
}

func Info(msg string, args ...any) {
	publish(slog.LevelInfo, msg, args)
	Logger().Info(msg, args...)
}

func Warn(msg string, args ...any) {
	publish(slog.LevelWarn, msg, args)
	Logger().Warn(msg, args...)
}

func Error(msg string, args ...any) {
	publish(slog.LevelError, msg, args)
	Logger().Error(msg, args...)
}
