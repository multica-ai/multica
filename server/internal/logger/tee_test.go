package logger

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestNewTeeLoggerDefaultWritesBothSinks(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })

	var terminal, file bytes.Buffer
	logger, fileOnly := NewTeeLoggerDefault("daemon", &terminal, &file, "info")

	logger.Info("starting daemon")
	slog.Warn("from the global default")
	fileOnly.Error("daemon exited with error")

	for _, want := range []string{"starting daemon", "from the global default"} {
		if !strings.Contains(terminal.String(), want) {
			t.Errorf("terminal missing %q:\n%s", want, terminal.String())
		}
		if !strings.Contains(file.String(), want) {
			t.Errorf("file missing %q:\n%s", want, file.String())
		}
	}
	if strings.Contains(terminal.String(), "daemon exited with error") {
		t.Errorf("file-only line reached the terminal:\n%s", terminal.String())
	}
	if !strings.Contains(file.String(), "daemon exited with error") || !strings.Contains(file.String(), "component=daemon") {
		t.Errorf("file missing the file-only line with its component:\n%s", file.String())
	}
	if strings.Contains(file.String(), "\x1b[") {
		t.Errorf("file output carries ANSI color codes:\n%q", file.String())
	}
}
