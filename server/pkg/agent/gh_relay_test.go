package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPrepareWarmGHShim_FailsClosedWhenRelayUnavailableAndIsolatesHostConfig(t *testing.T) {
	t.Parallel()

	// 1. Missing MULTICA_CLI_PATH with MULTICA_MANAGED_GH_AUTH=1 must fail
	// closed instead of silently starting a warm process without a relay.
	sessionDir := t.TempDir()
	baseEnv := map[string]string{
		ManagedGHAuthEnv: "1",
		"GH_TOKEN":       "ghs_turn1",
	}
	childEnv := map[string]string{ManagedGHAuthEnv: "1"}
	if err := prepareWarmGHShim(sessionDir, baseEnv, childEnv); err == nil {
		t.Fatal("prepareWarmGHShim must return error when MULTICA_CLI_PATH is missing")
	}

	// 2. Missing host `gh` on PATH must still isolate GH_CONFIG_DIR and write a
	// fail-closed shim at MULTICA_GH_PATH rather than falling back to host auth.
	if runtime.GOOS != "windows" {
		sessionDir2 := t.TempDir()
		emptyPath := t.TempDir()
		baseEnv2 := map[string]string{
			ManagedGHAuthEnv:   "1",
			"GH_TOKEN":         "ghs_turn1",
			"MULTICA_CLI_PATH": "/nonexistent/multica",
		}
		childEnv2 := map[string]string{
			ManagedGHAuthEnv: "1",
			"PATH":           emptyPath,
		}
		if err := prepareWarmGHShim(sessionDir2, baseEnv2, childEnv2); err != nil {
			t.Fatalf("prepareWarmGHShim without host gh: %v", err)
		}
		if childEnv2["GH_CONFIG_DIR"] == "" || !strings.HasPrefix(childEnv2["GH_CONFIG_DIR"], sessionDir2) {
			t.Fatalf("expected isolated GH_CONFIG_DIR under %s, got %q", sessionDir2, childEnv2["GH_CONFIG_DIR"])
		}
		shim := childEnv2[ManagedGHPathEnv]
		if shim == "" {
			t.Fatal("expected MULTICA_GH_PATH to be populated")
		}
		out, err := exec.Command(shim, "auth", "status").CombinedOutput()
		if err == nil || !strings.Contains(string(out), "unavailable") {
			t.Fatalf("missing-gh shim = (%q, %v), want fail-closed error", out, err)
		}
	}
}

func TestMergeEnvStripsAllHostGitHubCredentialsUnderManagedGHAuth(t *testing.T) {
	t.Parallel()

	base := []string{
		"PATH=/usr/bin",
		"GH_TOKEN=ghp_host_1",
		"GITHUB_TOKEN=ghp_host_2",
		"GH_ENTERPRISE_TOKEN=ghp_host_3",
		"GITHUB_ENTERPRISE_TOKEN=ghp_host_4",
		"GH_CONFIG_DIR=/home/user/.config/gh",
		"UNRELATED=keep",
	}
	got := mergeEnv(base, map[string]string{
		ManagedGHAuthEnv: "1",
		"GH_CONFIG_DIR":  "/tmp/isolated-gh-config",
	})
	joined := strings.Join(got, "\n")
	for _, banned := range []string{"ghp_host_1", "ghp_host_2", "ghp_host_3", "ghp_host_4", "/home/user/.config/gh"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("mergeEnv leaked host GitHub credential %q:\n%s", banned, joined)
		}
	}
	for _, want := range []string{"UNRELATED=keep", "GH_CONFIG_DIR=/tmp/isolated-gh-config", ManagedGHAuthEnv + "=1"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("mergeEnv missing %q:\n%s", want, joined)
		}
	}
}

func TestPrepareColdManagedGHEnv_IsolatesHostConfigAndProvidesManagedPath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	env := map[string]string{
		ManagedGHAuthEnv:   "1",
		"GH_TOKEN":         "ghs_cold_1",
		"MULTICA_CLI_PATH": "/usr/local/bin/multica",
	}
	if err := PrepareColdManagedGHEnv(dir, env); err != nil {
		t.Fatalf("PrepareColdManagedGHEnv: %v", err)
	}
	if _, err := os.Stat(env["GH_CONFIG_DIR"]); err != nil {
		t.Fatalf("isolated GH_CONFIG_DIR missing: %v", err)
	}
	if !strings.HasPrefix(env[ManagedGHPathEnv], filepath.Join(dir, "gh-bin")) {
		t.Fatalf("unexpected MULTICA_GH_PATH = %q", env[ManagedGHPathEnv])
	}
}
