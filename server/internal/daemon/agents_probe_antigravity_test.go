package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAntigravityDefaultInstallPath(t *testing.T) {
	local := filepath.Join("C:", "Users", "jane", "AppData", "Local")
	home := filepath.Join("C:", "Users", "jane")
	for _, tc := range []struct {
		name, goos, localAppData, home, want string
	}{
		{"windows", "windows", local, home, filepath.Join(local, "agy", "bin", "agy.exe")},
		{"windows without LOCALAPPDATA", "windows", "", home, filepath.Join(local, "agy", "bin", "agy.exe")},
		{"windows without any base", "windows", "", "", ""},
		{"darwin", "darwin", "", "/Users/jane", filepath.Join("/Users/jane", ".local", "bin", "agy")},
		{"linux", "linux", "", "/home/jane", filepath.Join("/home/jane", ".local", "bin", "agy")},
		{"linux without home", "linux", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := envFrom(map[string]string{"LOCALAPPDATA": tc.localAppData})
			if got := antigravityDefaultInstallPath(tc.goos, env, tc.home); got != tc.want {
				t.Fatalf("path = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestProbeAgentCLIsDiscoversAntigravityDefaultInstallPath(t *testing.T) {
	home := t.TempDir()
	localAppData := filepath.Join(home, "AppData", "Local")
	installed := antigravityDefaultInstallPath(runtime.GOOS, envFrom(map[string]string{"LOCALAPPDATA": localAppData}), home)
	if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installed, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	origResolve := resolveAgentsViaLoginShell
	t.Cleanup(func() { resolveAgentsViaLoginShell = origResolve })
	resolveAgentsViaLoginShell = func([]string) map[string]string { return map[string]string{} }
	resetShellResolveCacheForTest(t)

	redirectTestHome(t, home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("MULTICA_ANTIGRAVITY_PATH", "")
	t.Setenv("MULTICA_ANTIGRAVITY_MODEL", "Claude Opus 4.6 (Thinking)")

	entry, ok := probeAgentCLIs()["antigravity"]
	if !ok {
		t.Fatal("Antigravity was not discovered from its default install path")
	}
	if filepath.Clean(entry.Path) != filepath.Clean(installed) {
		t.Fatalf("Antigravity path = %q, want %q", entry.Path, installed)
	}
	if entry.Command != "agy" || entry.Model != "Claude Opus 4.6 (Thinking)" {
		t.Fatalf("unexpected Antigravity entry: %+v", entry)
	}

	// An explicit but wrong override must not silently select another binary.
	t.Setenv("MULTICA_ANTIGRAVITY_PATH", filepath.Join(home, "missing", "agy"))
	if entry, ok := probeAgentCLIs()["antigravity"]; ok {
		t.Fatalf("invalid MULTICA_ANTIGRAVITY_PATH fell back to %q", entry.Path)
	}
}
