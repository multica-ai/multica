//go:build !windows

package daemon

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestProbeBuiltinRuntimeMiseShimDoesNotInstall(t *testing.T) {
	manager := filepath.Join(t.TempDir(), "mise")
	binDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "install")
	t.Setenv("PATH", binDir)
	t.Setenv("MULTICA_TEST_MISE_INSTALL_MARKER", marker)
	t.Setenv("MISE_OFFLINE", "false")
	t.Setenv("MISE_AUTO_INSTALL", "true")
	t.Setenv("MISE_NOT_FOUND_AUTO_INSTALL", "true")
	writeTestExecutable(t, manager, []byte(`#!/bin/sh
case "${0##*/}:$*" in
  'mise:which -- codex'|'mise:which -- claude')
    test "$MISE_OFFLINE:$MISE_AUTO_INSTALL:$MISE_NOT_FOUND_AUTO_INSTALL" = true:false:false || exit 8
    test "$3" = claude
    ;;
  'claude:--version')
    test "$MISE_OFFLINE:$MISE_AUTO_INSTALL:$MISE_NOT_FOUND_AUTO_INSTALL" = true:false:false || exit 7
    echo 'claude 9.8.7'
    ;;
  'codex:--version'|'codex:app-server')
    printf '%s\n' "$*" >> "$MULTICA_TEST_MISE_INSTALL_MARKER"
    test "$MISE_OFFLINE:$MISE_AUTO_INSTALL:$MISE_NOT_FOUND_AUTO_INSTALL" = false:true:true || exit 6
    ;;
  *) exit 5 ;;
esac
`))
	for _, provider := range []string{"codex", "claude"} {
		if err := os.Symlink(manager, filepath.Join(binDir, provider)); err != nil {
			t.Fatal(err)
		}
	}
	writeTestExecutable(t, filepath.Join(binDir, "gemini"), []byte("#!/bin/sh\ntest \"$1\" = --version && echo 'gemini 9.8.6'\n"))

	ctx := context.Background()
	d := &Daemon{
		logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		agentVersions: map[string]string{},
	}
	entry := func(provider string) AgentEntry {
		t.Helper()
		path, err := resolveAgentExecutablePath(provider)
		if err != nil {
			t.Fatal(err)
		}
		return AgentEntry{Path: path, Command: provider}
	}

	missing := entry("codex")
	for range 2 {
		result := d.probeBuiltinRuntime(ctx, "codex", missing)
		if result.verdict != builtinProbeUnavailable || result.version != "" || !strings.Contains(result.reason, "mise could not resolve an installed codex") {
			t.Errorf("missing mise tool probe = %+v, want unavailable", result)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("discovery invoked a missing tool's shim (stat install marker: %v)", err)
	}

	for provider, version := range map[string]string{"claude": "claude 9.8.7", "gemini": "gemini 9.8.6"} {
		if result := d.probeBuiltinRuntime(ctx, provider, entry(provider)); result.verdict != builtinProbeOK || result.version != version {
			t.Errorf("%s probe = %+v, want version %q", provider, result, version)
		}
	}

	launch, _, err := d.resolveAgentEntryForLaunch(ctx, "codex", missing)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, launch.Path, "app-server")
	cmd.Dir = t.TempDir()
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("explicit launch through mise shim: %v: %s", err, output)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "app-server\n" {
		t.Fatalf("mise install marker = %q, %v, want explicit launch only", data, err)
	}
}
