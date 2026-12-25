package main

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/natefinch/lumberjack.v2"
)

func foregroundLogPaths(t *testing.T) (dir, logPath, errLogPath string, newRotator func() *lumberjack.Logger) {
	t.Helper()
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	dir = t.TempDir()
	logPath = filepath.Join(dir, "daemon.log")
	errLogPath = filepath.Join(dir, "daemon.err.log")
	return dir, logPath, errLogPath, func() *lumberjack.Logger { return &lumberjack.Logger{Filename: logPath} }
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

// A second start refused by the lock (or by a live daemon) must not write to
// the running daemon's daemon.log: lumberjack supports one writer, and a second
// one's lines get overwritten or can trigger a rotation under the owner. The
// refusal must still be recorded, with its earlier lines, in daemon.err.log.
func TestForegroundLogRefusedStartLeavesDaemonLogAlone(t *testing.T) {
	dir, logPath, errLogPath, newRotator := foregroundLogPaths(t)

	first := newForegroundDaemonLog("daemon", "info", nil, true, errLogPath, newRotator)
	first.takeOwnership()
	first.Logger().Info("first daemon running")

	second := newForegroundDaemonLog("daemon", "info", nil, true, errLogPath, newRotator)
	second.Logger().Warn("loaded config before the lock")
	second.finish(errors.New("daemon the default profile is already running or starting"))

	first.Logger().Info("first daemon still running")
	first.finish(nil)

	log := readFileString(t, logPath)
	for _, want := range []string{"first daemon running", "first daemon still running"} {
		if !strings.Contains(log, want) {
			t.Errorf("daemon.log missing %q:\n%s", want, log)
		}
	}
	for _, unwanted := range []string{"already running", "loaded config before the lock"} {
		if strings.Contains(log, unwanted) {
			t.Errorf("refused start wrote %q into daemon.log:\n%s", unwanted, log)
		}
	}
	errLog := readFileString(t, errLogPath)
	for _, want := range []string{"loaded config before the lock", "daemon exited with error", "already running or starting"} {
		if !strings.Contains(errLog, want) {
			t.Errorf("daemon.err.log missing %q:\n%s", want, errLog)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if name := e.Name(); name != "daemon.log" && name != "daemon.err.log" {
			t.Errorf("unexpected file %q: daemon.log was rotated or copied", name)
		}
	}
}

// Lines logged before ownership reach daemon.log once the process owns the
// profile, and an exit error is recorded there without repeating on the
// terminal (main prints it there itself).
func TestForegroundLogOwnedStartFlushesEarlyLines(t *testing.T) {
	_, logPath, errLogPath, newRotator := foregroundLogPaths(t)
	var terminal bytes.Buffer

	logs := newForegroundDaemonLog("daemon", "info", &terminal, true, errLogPath, newRotator)
	slog.Warn("config warning before the lock")
	logs.takeOwnership()
	logs.Logger().Info("starting daemon")
	logs.finish(errors.New("list workspaces: connection refused"))

	log := readFileString(t, logPath)
	for _, want := range []string{"config warning before the lock", "starting daemon", "daemon exited with error", "connection refused"} {
		if !strings.Contains(log, want) {
			t.Errorf("daemon.log missing %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "\x1b[") {
		t.Errorf("daemon.log carries ANSI color codes:\n%q", log)
	}
	for _, want := range []string{"config warning before the lock", "starting daemon"} {
		if !strings.Contains(terminal.String(), want) {
			t.Errorf("terminal missing %q:\n%s", want, terminal.String())
		}
	}
	if strings.Contains(terminal.String(), "daemon exited with error") {
		t.Errorf("exit error repeated on the terminal:\n%s", terminal.String())
	}
	if errLog := readFileString(t, errLogPath); errLog != "" {
		t.Errorf("owned start wrote to daemon.err.log:\n%s", errLog)
	}
}

// After a restart handoff releases daemon.log, nothing more is written there
// (the successor owns it); a console-launched daemon's remaining lines and exit
// error go to daemon.err.log, since the console may be hidden.
func TestForegroundLogReleaseMovesToErrLog(t *testing.T) {
	_, logPath, errLogPath, newRotator := foregroundLogPaths(t)
	var terminal bytes.Buffer

	logs := newForegroundDaemonLog("daemon", "info", &terminal, true, errLogPath, newRotator)
	logs.takeOwnership()
	logs.Logger().Info("restarting daemon")
	logs.release()
	logs.Logger().Error("failed to start new daemon")
	slog.Info("global default after release")
	logs.finish(errors.New("failed to start new daemon at path"))

	log := readFileString(t, logPath)
	if !strings.Contains(log, "restarting daemon") {
		t.Errorf("daemon.log missing the pre-release line:\n%s", log)
	}
	for _, unwanted := range []string{"failed to start new daemon", "global default after release"} {
		if strings.Contains(log, unwanted) {
			t.Errorf("released daemon.log got %q:\n%s", unwanted, log)
		}
	}
	errLog := readFileString(t, errLogPath)
	for _, want := range []string{"failed to start new daemon", "global default after release", "daemon exited with error"} {
		if !strings.Contains(errLog, want) {
			t.Errorf("daemon.err.log missing %q:\n%s", want, errLog)
		}
	}
	if !strings.Contains(terminal.String(), "failed to start new daemon") {
		t.Errorf("terminal missing the post-release line:\n%s", terminal.String())
	}
	// finish closes the handle release opened, so the file can be removed
	// (Windows refuses while a handle without FILE_SHARE_DELETE is open) and
	// later lines fall back to stderr instead of a closed file.
	if logs.errLog != nil {
		t.Error("finish left daemon.err.log open")
	}
	if err := os.Remove(errLogPath); err != nil {
		t.Errorf("remove daemon.err.log after finish: %v", err)
	}
}

// A shell-attached terminal is the only sink: no file is ever touched.
func TestForegroundLogTerminalOnlyTouchesNoFile(t *testing.T) {
	_, logPath, errLogPath, newRotator := foregroundLogPaths(t)
	var terminal bytes.Buffer

	logs := newForegroundDaemonLog("daemon", "info", &terminal, false, errLogPath, newRotator)
	logs.takeOwnership()
	logs.Logger().Info("starting daemon")
	logs.release()
	logs.finish(errors.New("boom"))

	if !strings.Contains(terminal.String(), "starting daemon") {
		t.Errorf("terminal missing log line:\n%s", terminal.String())
	}
	for _, p := range []string{logPath, errLogPath} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s exists; a terminal-only start must not write files", filepath.Base(p))
		}
	}
}
