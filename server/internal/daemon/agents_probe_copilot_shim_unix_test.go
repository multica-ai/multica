//go:build !windows

package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const vscodeShimNotFoundScript = "#!/bin/sh\n" +
	"echo 'GitHub Copilot CLI was not found. Run copilot in a terminal to install it, or see https://docs.github.com/en/copilot' >&2\n" +
	"exit 127\n"

// writeVSCodeCopilotShim creates <root>/bin/copilot-shim/copilot, the layout
// VS Code ships, and returns the executable's canonical path.
func writeVSCodeCopilotShim(t *testing.T, script string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "bin", "copilot-shim")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "copilot")
	writeTestExecutable(t, path, []byte(script))
	return path
}

func stubLoginShellAgents(t *testing.T, resolved map[string]string) {
	t.Helper()
	orig := resolveAgentsViaLoginShell
	t.Cleanup(func() { resolveAgentsViaLoginShell = orig })
	resolveAgentsViaLoginShell = func([]string) map[string]string { return resolved }
	resetShellResolveCacheForTest(t)
	t.Setenv("MULTICA_COPILOT_PATH", "")
}

func TestProbeAgentCLIsIgnoresVSCodeCopilotShimWithoutCLI(t *testing.T) {
	shim := writeVSCodeCopilotShim(t, vscodeShimNotFoundScript)

	t.Run("shim directory on PATH", func(t *testing.T) {
		stubLoginShellAgents(t, nil)
		t.Setenv("PATH", filepath.Dir(shim))
		if entry, ok := probeAgentCLIs()["copilot"]; ok {
			t.Fatalf("copilot discovered from an empty VS Code shim: %+v", entry)
		}
	})

	// The VS Code DEB/RPM packages link /usr/bin/copilot to the shim.
	t.Run("symlink to the shim on PATH", func(t *testing.T) {
		stubLoginShellAgents(t, nil)
		bin := t.TempDir()
		if err := os.Symlink(shim, filepath.Join(bin, "copilot")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin)
		if entry, ok := probeAgentCLIs()["copilot"]; ok {
			t.Fatalf("copilot discovered through a link to an empty VS Code shim: %+v", entry)
		}
	})

	// The login shell keeps the invoked name, so its answer can be a link too.
	t.Run("login shell resolves a link to the shim", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "copilot")
		if err := os.Symlink(shim, link); err != nil {
			t.Fatal(err)
		}
		stubLoginShellAgents(t, map[string]string{"copilot": link})
		t.Setenv("PATH", "")
		if entry, ok := probeAgentCLIs()["copilot"]; ok {
			t.Fatalf("copilot discovered from an empty VS Code shim via the login shell: %+v", entry)
		}
	})

	t.Run("login shell finds the real CLI", func(t *testing.T) {
		const real = "/fake/npm-global/bin/copilot"
		stubLoginShellAgents(t, map[string]string{"copilot": real})
		t.Setenv("PATH", filepath.Dir(shim))
		if entry := probeAgentCLIs()["copilot"]; entry.Path != real {
			t.Fatalf("copilot path = %q, want %q", entry.Path, real)
		}
	})
}

// The shim launches a real Copilot CLI when it finds one, including in install
// locations that are not on PATH, so it must stay usable then.
func TestProbeAgentCLIsKeepsVSCodeCopilotShimWithCLI(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv("MULTICA_TEST_SHIM_CALLS", calls)
	shim := writeVSCodeCopilotShim(t, "#!/bin/sh\necho x >> \"$MULTICA_TEST_SHIM_CALLS\"\necho 'GitHub Copilot CLI 1.0.77'\n")
	stubLoginShellAgents(t, nil)
	t.Setenv("PATH", filepath.Dir(shim))

	for range 2 {
		if entry := probeAgentCLIs()["copilot"]; entry.Path != shim {
			t.Fatalf("copilot path = %q, want %q", entry.Path, shim)
		}
	}
	// Discovery repeats every few minutes; a working shim is asked only once.
	if data, err := os.ReadFile(calls); err != nil || strings.Count(string(data), "x") != 1 {
		t.Fatalf("shim runs = %q (err %v), want exactly one", data, err)
	}
}

// Only the shim's own "not found" answer means not installed. Any other failure
// is a broken CLI, which registration reports with its reason.
func TestProbeAgentCLIsKeepsVSCodeCopilotShimWithBrokenCLI(t *testing.T) {
	shim := writeVSCodeCopilotShim(t, "#!/bin/sh\necho 'env: node: No such file or directory' >&2\nexit 127\n")
	stubLoginShellAgents(t, nil)
	t.Setenv("PATH", filepath.Dir(shim))
	if entry := probeAgentCLIs()["copilot"]; entry.Path != shim {
		t.Fatalf("copilot path = %q, want %q", entry.Path, shim)
	}
}

// Discovery must not start executing ordinary Copilot installs.
func TestProbeAgentCLIsDoesNotRunOrdinaryCopilot(t *testing.T) {
	bin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	t.Setenv("MULTICA_TEST_COPILOT_MARKER", marker)
	writeTestExecutable(t, filepath.Join(bin, "copilot"), []byte("#!/bin/sh\n: > \"$MULTICA_TEST_COPILOT_MARKER\"\n"))
	stubLoginShellAgents(t, nil)
	t.Setenv("PATH", bin)
	if _, ok := probeAgentCLIs()["copilot"]; !ok {
		t.Fatal("ordinary copilot was not discovered")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("discovery executed an ordinary copilot (stat: %v)", err)
	}
}

func TestLoadConfigReportsNoAgentCLIWithOnlyVSCodeCopilotShim(t *testing.T) {
	shim := writeVSCodeCopilotShim(t, vscodeShimNotFoundScript)
	stubLoginShellAgents(t, nil)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", filepath.Dir(shim))
	for _, paths := range []*func() []string{&codexDesktopAppBundlePaths, &dshDesktopAppBundlePaths, &zcodeDesktopAppBundlePaths} {
		orig := *paths
		t.Cleanup(func() { *paths = orig })
		*paths = func() []string { return nil }
	}
	_, err := LoadConfig(Overrides{ServerURL: "http://localhost:8080", WorkspacesRoot: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "no agent CLI found") {
		t.Fatalf("LoadConfig error = %v, want no agent CLI found", err)
	}
}
