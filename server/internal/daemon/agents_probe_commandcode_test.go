package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestDefaultAgentCommandNamesIncludeCmdc keeps the shell-fallback probe list in
// lockstep with the MULTICA_CMDC_PATH probe: without the bare command name, a
// cmdc CLI only reachable through the user's login shell would stay invisible.
func TestDefaultAgentCommandNamesIncludeCmdc(t *testing.T) {
	for _, name := range defaultAgentCommandNames {
		if name == "cmdc" {
			return
		}
	}
	t.Fatal(`defaultAgentCommandNames does not include "cmdc"`)
}

// TestProbeAgentCLIsDiscoversCommandCodeViaEnvOverride covers the Command Code
// probe. The env prefix is MULTICA_CMDC_*, deliberately not MULTICA_CMD_*: `cmd`
// is the Windows shell, so a MULTICA_CMD_PATH override would read as "the shell
// lives here". MULTICA_CMDC_MODEL seeds the daemon-wide default model, which the
// backend passes as --model.
func TestProbeAgentCLIsDiscoversCommandCodeViaEnvOverride(t *testing.T) {
	fakeDir := t.TempDir()
	name := "cmdc-fake"
	content := []byte("#!/bin/sh\nexit 0\n")
	if runtime.GOOS == "windows" {
		name = "cmdc-fake.cmd"
		content = []byte("@echo off\r\nexit /b 0\r\n")
	}
	executable := filepath.Join(fakeDir, name)
	if err := os.WriteFile(executable, content, 0o755); err != nil {
		t.Fatal(err)
	}

	origResolve := resolveAgentsViaLoginShell
	t.Cleanup(func() { resolveAgentsViaLoginShell = origResolve })
	resolveAgentsViaLoginShell = func([]string) map[string]string { return map[string]string{} }
	resetShellResolveCacheForTest(t)

	t.Setenv("PATH", t.TempDir())
	t.Setenv("MULTICA_CMDC_PATH", executable)
	t.Setenv("MULTICA_CMDC_MODEL", "commandcode/medium")

	entry, ok := probeAgentCLIs()["commandcode"]
	if !ok {
		t.Fatal("commandcode was not discovered via MULTICA_CMDC_PATH")
	}
	if filepath.Clean(entry.Path) != filepath.Clean(executable) {
		t.Fatalf("commandcode path = %q, want %q", entry.Path, executable)
	}
	// A MULTICA_*_PATH override makes Command mirror the override value (see
	// probe()'s envOrDefault), as in the zcode probe test.
	if entry.Command != executable {
		t.Fatalf("commandcode command = %q, want %q", entry.Command, executable)
	}
	if entry.Model != "commandcode/medium" {
		t.Fatalf("commandcode model = %q, want %q", entry.Model, "commandcode/medium")
	}
}
