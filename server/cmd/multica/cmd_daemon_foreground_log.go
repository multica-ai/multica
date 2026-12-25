package main

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"sync"

	"gopkg.in/natefinch/lumberjack.v2"

	logger_pkg "github.com/multica-ai/multica/server/internal/logger"
)

// daemonForegroundLogSinks picks where the foreground daemon logs.
//
// stderr that is not a terminal is a background child whose launcher
// redirected it: daemon.log only. A terminal shared with another process is
// the shell the user typed `daemon start --foreground` into: that terminal
// only. A terminal the daemon has to itself is ambiguous. It is the console
// Windows created for a Run-key login autostart, Task Scheduler or a
// double-click (hidden, gone when the process exits), but it is also a Windows
// Terminal tab opened straight on the daemon, which the user is reading. The
// two cannot be told apart reliably, so write to both.
func daemonForegroundLogSinks(stderrIsTerminal, consoleUnshared bool) (toTerminal, toFile bool) {
	if !stderrIsTerminal {
		return false, true
	}
	return true, consoleUnshared
}

// foregroundDaemonLog owns the foreground daemon's log sinks across startup.
//
// daemon.log is rotated by lumberjack, which supports a single writer. Until
// this process holds the profile lock and has found no live daemon, another
// daemon may own daemon.log, so nothing is written there: lines meant for the
// file are held in memory. takeOwnership flushes them into daemon.log and
// switches to the rotator. A start that never gets that far (refused by the
// lock or by a live daemon, or failed earlier) leaves daemon.log untouched and
// writes the held lines plus the reason to daemon.err.log instead.
type foregroundDaemonLog struct {
	component  string
	level      string
	terminal   io.Writer // nil when the terminal is not a sink
	toFile     bool
	errLogPath string
	newRotator func() *lumberjack.Logger

	mu      sync.Mutex
	pending *lockedBuffer      // file-bound lines before ownership
	rotator *lumberjack.Logger // set while daemon.log is ours
	errLog  *os.File           // daemon.err.log opened by release; closed in finish
	logger  *slog.Logger
	// fileOnly writes the exit error where the file sink currently is,
	// without repeating it on the terminal: daemon.log while owned,
	// daemon.err.log after release. Nil when main's own stderr print already
	// reaches the file.
	fileOnly *slog.Logger
}

func newForegroundDaemonLog(component, level string, terminal io.Writer, toFile bool, errLogPath string, newRotator func() *lumberjack.Logger) *foregroundDaemonLog {
	l := &foregroundDaemonLog{
		component:  component,
		level:      level,
		terminal:   terminal,
		toFile:     toFile,
		errLogPath: errLogPath,
		newRotator: newRotator,
	}
	if !toFile {
		l.logger = logger_pkg.NewWriterLoggerDefault(component, terminal, level, false)
		return l
	}
	l.pending = &lockedBuffer{}
	l.logger, _ = l.build(l.pending)
	return l
}

// build points the logger (and the global slog default) at file, plus the
// terminal when it is a sink, and returns a logger for file alone.
func (l *foregroundDaemonLog) build(file io.Writer) (*slog.Logger, *slog.Logger) {
	if l.terminal != nil {
		return logger_pkg.NewTeeLoggerDefault(l.component, l.terminal, file, l.level)
	}
	lg := logger_pkg.NewWriterLoggerDefault(l.component, file, l.level, true)
	return lg, lg
}

// Logger is the logger to use from now on; it changes at takeOwnership and
// release.
func (l *foregroundDaemonLog) Logger() *slog.Logger {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.logger
}

// takeOwnership starts writing daemon.log. Call it only while holding the
// profile lock, after the check for an older live daemon.
func (l *foregroundDaemonLog) takeOwnership() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.toFile || l.pending == nil {
		return
	}
	l.rotator = l.newRotator()
	_, _ = l.rotator.Write(l.pending.Bytes())
	l.pending = nil
	l.logger, l.fileOnly = l.build(l.rotator)
}

// release stops writing daemon.log before a restart successor opens it. The
// remaining lines go to the terminal when it is a sink and to daemon.err.log:
// stderr itself is daemon.err.log for a background child, and a console may
// be hidden.
func (l *foregroundDaemonLog) release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rotator == nil {
		return
	}
	l.logger = logger_pkg.NewWriterLoggerDefault(l.component, os.Stderr, l.level, true)
	l.fileOnly = nil
	if l.terminal != nil {
		if f, err := openBoundedErrLog(l.errLogPath); err == nil {
			l.errLog = f
			l.logger, l.fileOnly = logger_pkg.NewTeeLoggerDefault(l.component, l.terminal, f, l.level)
		}
	}
	_ = l.rotator.Close()
	l.rotator = nil
}

// finish records an error that ends the start and closes daemon.log. Call it
// while still holding the profile lock.
func (l *foregroundDaemonLog) finish(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil {
		switch {
		case l.fileOnly != nil:
			l.fileOnly.Error("daemon exited with error", "error", err)
		case l.pending != nil:
			l.writeUnownedExit(err)
		}
	}
	if l.rotator != nil {
		_ = l.rotator.Close()
		l.rotator = nil
	}
	if l.errLog != nil {
		// Nothing may write to the closed file after this: fall back to the
		// process's own stderr, as the handoff path did before release opened
		// the file.
		l.logger = logger_pkg.NewWriterLoggerDefault(l.component, os.Stderr, l.level, true)
		l.fileOnly = nil
		_ = l.errLog.Close()
		l.errLog = nil
	}
}

// writeUnownedExit keeps the lines of a start that never owned daemon.log,
// and why it stopped, in daemon.err.log. Best-effort.
func (l *foregroundDaemonLog) writeUnownedExit(err error) {
	f, openErr := openBoundedErrLog(l.errLogPath)
	if openErr != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(l.pending.Bytes())
	l.pending = nil
	lg := logger_pkg.NewWriterLogger(l.component, f, l.level, true)
	lg.Error("daemon exited with error", "error", err)
}

// lockedBuffer is a bytes.Buffer safe for the concurrent writes slog may make.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}
