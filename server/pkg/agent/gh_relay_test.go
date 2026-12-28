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
	if !strings.HasPrefix(env["PATH"], filepath.Join(dir, "gh-bin")) {
		t.Fatalf("expected cold managed gh bin dir prepended to PATH, got %q", env["PATH"])
	}
}

func TestIsolateHostGHEnvWithoutManagedToken(t *testing.T) {
	t.Parallel()

	// 1. mergeEnv must strip all host GitHub credentials when IsolateHostGHEnv=1
	// even if ManagedGHAuthEnv is unset (cross-user mint failure).
	base := []string{
		"PATH=/usr/bin",
		"GH_TOKEN=ghp_host_1",
		"GITHUB_TOKEN=ghp_host_2",
		"GH_ENTERPRISE_TOKEN=ghp_host_3",
		"GITHUB_ENTERPRISE_TOKEN=ghp_host_4",
		"GH_CONFIG_DIR=/home/user/.config/gh",
		"KEEP=1",
	}
	got := mergeEnv(base, map[string]string{
		IsolateHostGHEnv: "1",
		"GH_CONFIG_DIR":  "/tmp/empty-gh-cfg",
	})
	joined := strings.Join(got, "\n")
	for _, banned := range []string{"ghp_host_1", "ghp_host_2", "ghp_host_3", "ghp_host_4", "/home/user/.config/gh"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("mergeEnv leaked host credential %q under IsolateHostGHEnv=1:\n%s", banned, joined)
		}
	}

	// Explicit custom_env GH_TOKEN in extra is preserved while host tokens in
	// base are still stripped.
	gotCustom := mergeEnv(base, map[string]string{
		IsolateHostGHEnv: "1",
		"GH_TOKEN":       "ghp_custom_explicit",
		"GH_CONFIG_DIR":  "/tmp/empty-gh-cfg",
	})
	joinedCustom := strings.Join(gotCustom, "\n")
	if !strings.Contains(joinedCustom, "GH_TOKEN=ghp_custom_explicit") {
		t.Fatalf("mergeEnv dropped explicit custom_env GH_TOKEN:\n%s", joinedCustom)
	}
	for _, banned := range []string{"ghp_host_1", "ghp_host_2", "ghp_host_3", "ghp_host_4", "/home/user/.config/gh"} {
		if strings.Contains(joinedCustom, banned) {
			t.Fatalf("mergeEnv leaked host credential %q alongside custom_env:\n%s", banned, joinedCustom)
		}
	}

	// 2. Warm & cold isolated cross-user mint failure (no custom_env token):
	// isolates GH_CONFIG_DIR and writes a fail-closed shim without requiring MULTICA_CLI_PATH.
	if runtime.GOOS != "windows" {
		warmDir := t.TempDir()
		warmChild := map[string]string{IsolateHostGHEnv: "1", "PATH": "/usr/bin"}
		if err := prepareWarmGHShim(warmDir, map[string]string{IsolateHostGHEnv: "1"}, warmChild); err != nil {
			t.Fatalf("prepareWarmGHShim isolated mint failure: %v", err)
		}
		if !strings.HasPrefix(warmChild["GH_CONFIG_DIR"], warmDir) {
			t.Fatalf("warm isolated GH_CONFIG_DIR = %q", warmChild["GH_CONFIG_DIR"])
		}
		if out, err := exec.Command(warmChild[ManagedGHPathEnv], "auth", "status").CombinedOutput(); err == nil || !strings.Contains(string(out), "unavailable") {
			t.Fatalf("warm fail-closed shim = (%q, %v), want rejection", out, err)
		}

		coldDir := t.TempDir()
		coldEnv := map[string]string{IsolateHostGHEnv: "1", "PATH": "/usr/bin"}
		if err := PrepareColdManagedGHEnv(coldDir, coldEnv); err != nil {
			t.Fatalf("PrepareColdManagedGHEnv isolated mint failure: %v", err)
		}
		if !strings.HasPrefix(coldEnv["GH_CONFIG_DIR"], coldDir) {
			t.Fatalf("cold isolated GH_CONFIG_DIR = %q", coldEnv["GH_CONFIG_DIR"])
		}
		if !strings.HasPrefix(coldEnv["PATH"], filepath.Join(coldDir, "gh-bin")) {
			t.Fatalf("cold fail-closed PATH = %q", coldEnv["PATH"])
		}
		if out, err := exec.Command(coldEnv[ManagedGHPathEnv], "auth", "status").CombinedOutput(); err == nil || !strings.Contains(string(out), "unavailable") {
			t.Fatalf("cold fail-closed shim = (%q, %v), want rejection", out, err)
		}

		// 3. Isolated host GH WITH explicit custom_env GH_TOKEN: isolates
		// GH_CONFIG_DIR without installing a fail-closed shim.
		customWarmDir := t.TempDir()
		customBase := map[string]string{IsolateHostGHEnv: "1", "GH_TOKEN": "ghp_custom_1"}
		customChild := map[string]string{IsolateHostGHEnv: "1", "GH_TOKEN": "ghp_custom_1"}
		if err := prepareWarmGHShim(customWarmDir, customBase, customChild); err != nil {
			t.Fatalf("prepareWarmGHShim custom_env: %v", err)
		}
		if !strings.HasPrefix(customChild["GH_CONFIG_DIR"], customWarmDir) {
			t.Fatalf("custom_env isolated GH_CONFIG_DIR = %q", customChild["GH_CONFIG_DIR"])
		}
		if customChild[ManagedGHPathEnv] != "" {
			t.Fatalf("custom_env must not install fail-closed MULTICA_GH_PATH, got %q", customChild[ManagedGHPathEnv])
		}
	}
}

func TestGHProxyModePreservesDaemonShimAndConfigDir(t *testing.T) {
	daemonShimDir := filepath.Join(t.TempDir(), ".multica-shims")
	daemonShimPath := filepath.Join(daemonShimDir, "gh")
	daemonGHConfig := filepath.Join(daemonShimDir, "empty-gh-config")
	origPath := daemonShimDir + string(os.PathListSeparator) + "/usr/bin"

	// Warm session dir setup must not overwrite the daemon's per-repo gh proxy
	// shim, PATH prefix, or constant empty GH_CONFIG_DIR when MULTICA_GH_PROXY=1.
	warmBase := map[string]string{
		ManagedGHProxyEnv:                "1",
		IsolateHostGHEnv:                 "1",
		ManagedGHPathEnv:                 daemonShimPath,
		"PATH":                           origPath,
		"GH_CONFIG_DIR":                  daemonGHConfig,
		"MULTICA_ISOLATED_GH_CONFIG_DIR": daemonGHConfig,
	}
	warmChild := map[string]string{
		ManagedGHProxyEnv:                "1",
		IsolateHostGHEnv:                 "1",
		ManagedGHPathEnv:                 daemonShimPath,
		"PATH":                           origPath,
		"GH_CONFIG_DIR":                  daemonGHConfig,
		"MULTICA_ISOLATED_GH_CONFIG_DIR": daemonGHConfig,
	}
	if err := prepareWarmGHShim(t.TempDir(), warmBase, warmChild); err != nil {
		t.Fatalf("prepareWarmGHShim proxy mode: %v", err)
	}
	if warmChild[ManagedGHPathEnv] != daemonShimPath || warmChild["PATH"] != origPath || warmChild["GH_CONFIG_DIR"] != daemonGHConfig {
		t.Fatalf("prepareWarmGHShim overwrote proxy env: path=%q PATH=%q cfg=%q", warmChild[ManagedGHPathEnv], warmChild["PATH"], warmChild["GH_CONFIG_DIR"])
	}

	// Cold setup must also preserve the daemon's per-repo gh proxy env intact.
	coldEnv := map[string]string{
		ManagedGHProxyEnv:                "1",
		IsolateHostGHEnv:                 "1",
		ManagedGHPathEnv:                 daemonShimPath,
		"PATH":                           origPath,
		"GH_CONFIG_DIR":                  daemonGHConfig,
		"MULTICA_ISOLATED_GH_CONFIG_DIR": daemonGHConfig,
	}
	if err := PrepareColdManagedGHEnv(t.TempDir(), coldEnv); err != nil {
		t.Fatalf("PrepareColdManagedGHEnv proxy mode: %v", err)
	}
	if coldEnv[ManagedGHPathEnv] != daemonShimPath || coldEnv["PATH"] != origPath || coldEnv["GH_CONFIG_DIR"] != daemonGHConfig {
		t.Fatalf("PrepareColdManagedGHEnv overwrote proxy env: path=%q PATH=%q cfg=%q", coldEnv[ManagedGHPathEnv], coldEnv["PATH"], coldEnv["GH_CONFIG_DIR"])
	}

	// mergeEnv must strip all host GitHub credentials when MULTICA_ISOLATED_GH_CONFIG_DIR
	// is set, while preserving explicit custom_env GH_TOKEN.
	base := []string{
		"PATH=/usr/bin",
		"GH_TOKEN=ghp_host",
		"GITHUB_TOKEN=ghp_host_2",
		"GH_ENTERPRISE_TOKEN=ghp_host_ent",
		"GITHUB_ENTERPRISE_TOKEN=ghp_host_ent_2",
		"GH_CONFIG_DIR=/host/gh",
	}
	merged := mergeEnv(base, map[string]string{
		"MULTICA_ISOLATED_GH_CONFIG_DIR": daemonGHConfig,
		"GH_CONFIG_DIR":                  daemonGHConfig,
		"GH_TOKEN":                       "ghp_custom_explicit",
	})
	joined := strings.Join(merged, "\n")
	for _, leaked := range []string{"ghp_host", "/host/gh"} {
		if strings.Contains(joined, leaked) {
			t.Fatalf("mergeEnv leaked host credential %q:\n%s", leaked, joined)
		}
	}
	if !strings.Contains(joined, "GH_TOKEN=ghp_custom_explicit") || !strings.Contains(joined, "GH_CONFIG_DIR="+daemonGHConfig) {
		t.Fatalf("mergeEnv dropped explicit custom credential or isolated config:\n%s", joined)
	}
}
