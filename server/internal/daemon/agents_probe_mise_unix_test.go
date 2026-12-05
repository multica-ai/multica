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

// A shim mise cannot resolve to an installed tool is not necessarily unusable:
// mise falls back to a same-named executable later on PATH by default, and to
// the latest installed version when shims.fallback_to_installed is on. The
// probe must keep those runtimes registrable without executing a shim that
// could start a lazy install.
func TestProbeBuiltinRuntimeMiseShimFallbacks(t *testing.T) {
	for _, tc := range []struct {
		name           string
		systemFallback string // `mise settings get not_found_system_fallback`; empty = command fails
		toInstalled    string // `mise settings get shims.fallback_to_installed`; empty = command fails
		standalone     bool   // a non-mise codex later on PATH
		wantVersion    string
		wantShimRun    bool
	}{
		{name: "system fallback by default", standalone: true, wantVersion: "codex 1.2.3"},
		{name: "system fallback enabled", systemFallback: "true", standalone: true, wantVersion: "codex 1.2.3"},
		{name: "system fallback disabled", systemFallback: "false", standalone: true},
		{name: "installed fallback", toInstalled: "true", wantVersion: "codex 1.2.4", wantShimRun: true},
		{name: "no fallback", toInstalled: "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager := filepath.Join(t.TempDir(), "mise")
			shimDir, laterDir := t.TempDir(), t.TempDir()
			marker := filepath.Join(t.TempDir(), "shim-ran")
			t.Setenv("PATH", shimDir+string(os.PathListSeparator)+laterDir)
			t.Setenv("MULTICA_TEST_MISE_SHIM_MARKER", marker)
			t.Setenv("MULTICA_TEST_MISE_SYSTEM_FALLBACK", tc.systemFallback)
			t.Setenv("MULTICA_TEST_MISE_TO_INSTALLED", tc.toInstalled)
			writeTestExecutable(t, manager, []byte(`#!/bin/sh
case "${0##*/}:$*" in
  'mise:which -- codex') exit 1 ;;
  'mise:settings get not_found_system_fallback')
    test -n "$MULTICA_TEST_MISE_SYSTEM_FALLBACK" || exit 1
    echo "$MULTICA_TEST_MISE_SYSTEM_FALLBACK" ;;
  'mise:settings get shims.fallback_to_installed')
    test -n "$MULTICA_TEST_MISE_TO_INSTALLED" || exit 1
    echo "$MULTICA_TEST_MISE_TO_INSTALLED" ;;
  'codex:--version')
    : > "$MULTICA_TEST_MISE_SHIM_MARKER"
    test "$MISE_OFFLINE:$MISE_AUTO_INSTALL:$MISE_NOT_FOUND_AUTO_INSTALL" = true:false:false || exit 7
    test "$MULTICA_TEST_MISE_TO_INSTALLED" = true || exit 6
    echo 'codex 1.2.4' ;;
  *) exit 5 ;;
esac
`))
			if err := os.Symlink(manager, filepath.Join(shimDir, "codex")); err != nil {
				t.Fatal(err)
			}
			if tc.standalone {
				writeTestExecutable(t, filepath.Join(laterDir, "codex"), []byte("#!/bin/sh\ntest \"$1\" = --version && echo 'codex 1.2.3'\n"))
			}

			path, err := resolveAgentExecutablePath("codex")
			if err != nil {
				t.Fatal(err)
			}
			d := &Daemon{
				logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
				agentVersions: map[string]string{},
			}
			result := d.probeBuiltinRuntime(context.Background(), "codex", AgentEntry{Path: path, Command: "codex"})
			if tc.wantVersion == "" {
				if result.verdict != builtinProbeUnavailable || !strings.Contains(result.reason, "mise could not resolve an installed codex") {
					t.Errorf("probe = %+v, want unavailable", result)
				}
			} else if result.verdict != builtinProbeOK || result.version != tc.wantVersion {
				t.Errorf("probe = %+v, want version %q", result, tc.wantVersion)
			}
			if _, err := os.Stat(marker); (err == nil) != tc.wantShimRun {
				t.Errorf("shim executed = %v, want %v", err == nil, tc.wantShimRun)
			}
		})
	}
}
