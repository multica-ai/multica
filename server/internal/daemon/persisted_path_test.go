package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func stubPersistedPath(t *testing.T, dirs ...string) {
	t.Helper()
	orig := persistedPath
	t.Cleanup(func() { persistedPath = orig })
	persistedPath = func() (string, error) {
		return strings.Join(dirs, string(os.PathListSeparator)), nil
	}
}

// installLateCLI writes an `agy` launcher that, like an npm shim, runs an
// interpreter it can only find through PATH. The two live in separate
// directories, neither of which is on the test's PATH.
func installLateCLI(t *testing.T, version string) (cliDir, interpreterDir string) {
	t.Helper()
	cliDir, interpreterDir = t.TempDir(), t.TempDir()
	if runtime.GOOS == "windows" {
		writeTestExecutable(t, filepath.Join(cliDir, "agy.cmd"), []byte("@echo off\r\nlate-interpreter %*\r\n"))
		writeTestExecutable(t, filepath.Join(interpreterDir, "late-interpreter.cmd"), []byte("@echo "+version+"\r\n"))
		return cliDir, interpreterDir
	}
	writeTestExecutable(t, filepath.Join(cliDir, "agy"), []byte("#!/bin/sh\nexec late-interpreter \"$@\"\n"))
	writeTestExecutable(t, filepath.Join(interpreterDir, "late-interpreter"), []byte("#!/bin/sh\necho "+version+"\n"))
	return cliDir, interpreterDir
}

// useDaemonStartPath gives the test the PATH of a daemon that started before
// any agent CLI was installed.
func useDaemonStartPath(t *testing.T) string {
	t.Helper()
	orig := resolveAgentsViaLoginShell
	t.Cleanup(func() { resolveAgentsViaLoginShell = orig })
	resolveAgentsViaLoginShell = func([]string) map[string]string { return map[string]string{} }
	resetShellResolveCacheForTest(t)
	start := t.TempDir()
	t.Setenv("PATH", start)
	t.Setenv("MULTICA_ANTIGRAVITY_PATH", "")
	return start
}

func TestPersistedPathDiscoversAndRunsCLIInstalledAfterStartup(t *testing.T) {
	useDaemonStartPath(t)
	stubPersistedPath(t)
	if entry, ok := probeAgentCLIs()["antigravity"]; ok {
		t.Fatalf("antigravity discovered before it was installed: %+v", entry)
	}

	cliDir, interpreterDir := installLateCLI(t, "1.8.0")
	stubPersistedPath(t, cliDir, interpreterDir)
	entry, ok := probeAgentCLIs()["antigravity"]
	if !ok {
		t.Fatal("antigravity not discovered after its directory was added to the persisted PATH")
	}
	version, err := agent.DetectVersion(context.Background(), agent.Command{Path: entry.Path}.ForVersionProbe("antigravity"))
	if err != nil {
		t.Fatalf("discovered CLI cannot run: %v", err)
	}
	if !strings.Contains(version, "1.8.0") {
		t.Fatalf("version = %q, want 1.8.0", version)
	}

	// Another round must not grow PATH again.
	before := os.Getenv("PATH")
	probeAgentCLIs()
	if after := os.Getenv("PATH"); after != before {
		t.Fatalf("PATH changed on a repeated probe: %q -> %q", before, after)
	}
}

func TestPersistedPathKeepsInvalidOverrideAHardMiss(t *testing.T) {
	useDaemonStartPath(t)
	cliDir, interpreterDir := installLateCLI(t, "1.8.0")
	stubPersistedPath(t, cliDir, interpreterDir)
	t.Setenv("MULTICA_ANTIGRAVITY_PATH", filepath.Join(t.TempDir(), "missing", "agy"))
	if entry, ok := probeAgentCLIs()["antigravity"]; ok {
		t.Fatalf("invalid MULTICA_ANTIGRAVITY_PATH fell back to %q", entry.Path)
	}
}

func TestPersistedPathReresolvesMovedCLI(t *testing.T) {
	useDaemonStartPath(t)
	cliDir, _ := installLateCLI(t, "1.8.0")
	stubPersistedPath(t, cliDir)
	path, ok := reresolveAgentCommand("agy")
	if !ok || !strings.HasPrefix(filepath.Base(path), "agy") {
		t.Fatalf("reresolveAgentCommand = %q, %v; want the CLI in the new directory", path, ok)
	}
}

func TestAppendMissingPathDirs(t *testing.T) {
	root := t.TempDir()
	a, b, c := filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "c")
	list := func(dirs ...string) string { return strings.Join(dirs, string(os.PathListSeparator)) }
	for _, tc := range []struct {
		name, current, persisted, want string
		added                          []string
	}{
		{"nothing persisted", list(a, b), "", list(a, b), nil},
		{"all known in another order", list(a, b), list(b, a), list(a, b), nil},
		{"new directories go last", list(a), list(b, a, c), list(a, b, c), []string{b, c}},
		{"trailing separator slash and duplicates", list(a, ""), list(a+string(filepath.Separator), b, b, ""), list(a, b), []string{b}},
		{"relative entries are dropped", list(a), list("bin", ".", b), list(a, b), []string{b}},
		{"empty current", "", list(a), a, []string{a}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, added := appendMissingPathDirs(tc.current, tc.persisted)
			if got != tc.want || !slices.Equal(added, tc.added) {
				t.Fatalf("got %q added %q, want %q added %q", got, added, tc.want, tc.added)
			}
		})
	}
	if runtime.GOOS == "windows" {
		if _, added := appendMissingPathDirs(a, strings.ToUpper(a)); len(added) != 0 {
			t.Fatalf("Windows paths differing only in case were added again: %q", added)
		}
	}
}
