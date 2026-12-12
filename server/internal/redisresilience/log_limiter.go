package redisresilience

import (
	"log/slog"
	"sync"
	"time"
)

// DefaultLogWindow caps Redis degradation warnings to at most one log line per
// component per window, reporting how many intermediate failures were
// suppressed.
const DefaultLogWindow = 5 * time.Second

type logWindow struct {
	lastLogged time.Time
	suppressed int64
}

// LogLimiter rate-limits warning logs per component over a sliding window and
// attaches suppressed_count to every emitted entry.
type LogLimiter struct {
	window time.Duration
	now    func() time.Time
	logger *slog.Logger

	mu      sync.Mutex
	windows map[string]*logWindow
}

// NewLogLimiter creates a LogLimiter. Zero window uses DefaultLogWindow; nil
// logger delegates to slog.Default() at emit time.
func NewLogLimiter(window time.Duration, now func() time.Time, logger *slog.Logger) *LogLimiter {
	if window <= 0 {
		window = DefaultLogWindow
	}
	if now == nil {
		now = time.Now
	}
	return &LogLimiter{
		window:  window,
		now:     now,
		logger:  logger,
		windows: make(map[string]*logWindow),
	}
}

// Warn logs msg at WARN level if component has not logged within the window.
// Otherwise it increments the suppressed counter for the next emitted warning.
// Returns true when a warning was emitted.
func (l *LogLimiter) Warn(component, msg string, attrs ...any) bool {
	if l == nil {
		slog.Warn(msg, attrs...)
		return true
	}
	now := l.now()
	var suppressed int64

	l.mu.Lock()
	w, ok := l.windows[component]
	if !ok {
		l.windows[component] = &logWindow{lastLogged: now}
		l.mu.Unlock()
		l.emitWarn(msg, suppressed, attrs...)
		return true
	}
	if now.Sub(w.lastLogged) < l.window {
		w.suppressed++
		l.mu.Unlock()
		return false
	}
	suppressed = w.suppressed
	w.suppressed = 0
	w.lastLogged = now
	l.mu.Unlock()

	l.emitWarn(msg, suppressed, attrs...)
	return true
}

func (l *LogLimiter) emitWarn(msg string, suppressed int64, attrs ...any) {
	logger := l.logger
	if logger == nil {
		logger = slog.Default()
	}
	out := make([]any, 0, len(attrs)+2)
	out = append(out, attrs...)
	out = append(out, "suppressed_count", suppressed)
	logger.Warn(msg, out...)
}

// Reset clears all tracked component windows. Intended for tests.
func (l *LogLimiter) Reset() {
	if l == nil {
		return
	}
	l.mu.Lock()
	clear(l.windows)
	l.mu.Unlock()
}
