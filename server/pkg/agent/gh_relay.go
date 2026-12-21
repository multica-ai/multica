package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// GHRelayHelperArg is the internal invocation sentinel for the warm-pool `gh`
// shim. Warm pooled provider processes strip volatile per-turn Managed Bot
// GH_TOKEN (and any inherited host GitHub credentials) from their static OS
// environment, isolate GH_CONFIG_DIR to an empty directory, export a
// PATH-independent managed entrypoint via MULTICA_GH_PATH (and `multica gh`),
// and prepend a per-session shim dir to PATH. Every invocation dynamically
// reads the active turn's freshly rotated GH_TOKEN from MULTICA_TASK_ENV_FILE
// and fails closed while the pooled process is idle or when the relay is
// unavailable.
const (
	GHRelayHelperArg = "__multica-gh-relay"
	// ManagedGHAuthEnv marks runs whose GH_TOKEN was minted per-turn by the
	// daemon's Managed Bot GitHub App flow (as opposed to a static user
	// custom_env["GH_TOKEN"]). Including this stable marker in the warm-pool
	// fingerprint lets Managed Bot token rotation reuse warm processes while
	// still invalidating the pool if Managed Bot auth turns on/off.
	ManagedGHAuthEnv = "MULTICA_MANAGED_GH_AUTH"
	// IsolateHostGHEnv decouples host GitHub credential isolation from whether
	// Managed Bot token minting succeeded. Whenever set to "1" (active Managed
	// Bot runs and cross-user/unattended Managed Bot runs even when token
	// minting fails), child processes strip all inherited host GitHub
	// credential/config variables from os.Environ() and isolate GH_CONFIG_DIR.
	IsolateHostGHEnv = "MULTICA_ISOLATE_HOST_GH_AUTH"
	// ManagedGHPathEnv points directly at the absolute managed `gh` shim path
	// so callers can invoke `"$MULTICA_GH_PATH"` regardless of login shell PATH
	// reordering.
	ManagedGHPathEnv = "MULTICA_GH_PATH"
	// ManagedGHProxyEnv marks runs whose `gh` commands route dynamically per
	// repository through the daemon's localhost `/repo/gh-auth` and
	// `/repo/gh-sync-pr` proxy (`MULTICA_GH_PATH` -> `multica repo gh-proxy`
	// and `multica gh`). When set to "1", warm/cold static-token relay helpers
	// leave the daemon's constant proxy shim, PATH, and isolated GH_CONFIG_DIR
	// untouched so they never overwrite per-repo routing.
	ManagedGHProxyEnv = "MULTICA_GH_PROXY"
	// ManagedGHRealBinEnv caches the resolved host `gh` executable path so
	// `multica gh` and the managed shim can locate the real binary even when a
	// shell resets or reorders PATH.
	ManagedGHRealBinEnv = "MULTICA_GH_REAL_BIN"
)

func isManagedGHEnv(env map[string]string) bool {
	return strings.TrimSpace(env[ManagedGHAuthEnv]) == "1"
}

func isManagedGHProxyEnv(env map[string]string) bool {
	return strings.TrimSpace(env[ManagedGHProxyEnv]) == "1"
}

func isIsolatedHostGHEnv(env map[string]string) bool {
	return strings.TrimSpace(env[IsolateHostGHEnv]) == "1"
}

func shouldStripHostGHEnv(env map[string]string) bool {
	return isManagedGHEnv(env) || isIsolatedHostGHEnv(env) || strings.TrimSpace(env["MULTICA_ISOLATED_GH_CONFIG_DIR"]) != ""
}

func hasExplicitGHCredential(env map[string]string) bool {
	for k, v := range env {
		if strings.TrimSpace(v) == "" {
			continue
		}
		switch strings.ToUpper(k) {
		case "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN":
			return true
		}
	}
	return false
}

// isManagedGHBlockedHostKey reports whether upperKey is a host GitHub CLI
// credential or config environment variable that must be stripped whenever
// Managed Bot GitHub auth or host GitHub isolation is active so neither `gh`
// nor a reordered-PATH shell nor a failed token mint can silently fall back to
// the runtime host's personal GitHub account.
func isManagedGHBlockedHostKey(upperKey string) bool {
	switch upperKey {
	case "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_CONFIG_DIR":
		return true
	default:
		return false
	}
}

// RunGHRelay executes the real `gh` binary with the active turn's GH_TOKEN from
// MULTICA_TASK_ENV_FILE, stripping any host GitHub credential vars and failing
// closed if the task env overlay is missing, inactive, or carries no GH_TOKEN.
// Returns the child exit code.
func RunGHRelay(args []string) int {
	if len(args) < 1 || strings.TrimSpace(args[0]) == "" {
		fmt.Fprintln(os.Stderr, "multica gh relay: missing real gh executable path")
		return 1
	}
	realGH := strings.TrimSpace(args[0])
	ghArgs := args[1:]

	token, active, err := readActiveTaskEnvValue("GH_TOKEN")
	if err != nil {
		fmt.Fprintf(os.Stderr, "multica gh relay: %v\n", err)
		return 1
	}
	if !active || token == "" {
		fmt.Fprintln(os.Stderr, "multica gh relay: GH_TOKEN is unavailable (task is no longer active)")
		return 1
	}
	return execRealGH(realGH, ghArgs, token)
}

// RunManagedGH provides a PATH-independent `multica gh <args...>` entrypoint
// for Managed Bot tasks (both warm-pooled and cold runs). It refuses execution
// whenever Managed Bot auth is inactive (including isolated cross-user mint
// failures and explicit custom_env runs) or the real `gh` binary cannot be
// found, and never falls back to host GitHub credentials.
func RunManagedGH(args []string) int {
	if strings.TrimSpace(os.Getenv(ManagedGHAuthEnv)) != "1" {
		if strings.TrimSpace(os.Getenv(IsolateHostGHEnv)) == "1" {
			fmt.Fprintln(os.Stderr, "multica gh: managed GitHub token is unavailable for this task and host credentials are isolated")
			return 1
		}
		fmt.Fprintln(os.Stderr, "multica gh: managed GitHub auth is not active for this environment")
		return 1
	}

	var token string
	if strings.TrimSpace(os.Getenv(TaskEnvFileEnv)) != "" {
		tok, active, err := readActiveTaskEnvValue("GH_TOKEN")
		if err != nil {
			fmt.Fprintf(os.Stderr, "multica gh: %v\n", err)
			return 1
		}
		if !active || tok == "" {
			fmt.Fprintln(os.Stderr, "multica gh: GH_TOKEN is unavailable (task is no longer active)")
			return 1
		}
		token = tok
	} else {
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
		if token == "" {
			fmt.Fprintln(os.Stderr, "multica gh: GH_TOKEN is unavailable for this task")
			return 1
		}
	}

	realGH := strings.TrimSpace(os.Getenv(ManagedGHRealBinEnv))
	if realGH == "" {
		realGH = lookPathSkipping(os.Getenv("PATH"), "gh", os.Getenv(ManagedGHPathEnv))
	}
	if realGH == "" {
		fmt.Fprintln(os.Stderr, "multica gh: gh executable not found on host")
		return 1
	}
	return execRealGH(realGH, args, token)
}

func execRealGH(realGH string, ghArgs []string, token string) int {
	child := exec.Command(realGH, ghArgs...)
	child.Stdin = os.Stdin
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	child.Env = buildManagedGHChildEnv(os.Environ(), token)
	if err := child.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "multica gh relay: run %s: %v\n", realGH, err)
		return 1
	}
	return 0
}

func readActiveTaskEnvValue(key string) (val string, active bool, err error) {
	path := strings.TrimSpace(os.Getenv(TaskEnvFileEnv))
	if path == "" {
		return "", false, errors.New("MULTICA_TASK_ENV_FILE is not set")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false, fmt.Errorf("read %s: %w", TaskEnvFileEnv, err)
	}
	var payload taskEnvFilePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", false, fmt.Errorf("parse %s: %w", TaskEnvFileEnv, err)
	}
	if !payload.Active {
		return "", false, nil
	}
	return strings.TrimSpace(payload.Env[key]), true, nil
}

func buildManagedGHChildEnv(base []string, token string) []string {
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if upper == "GH_TOKEN" || upper == "GITHUB_TOKEN" || upper == "GH_ENTERPRISE_TOKEN" || upper == "GITHUB_ENTERPRISE_TOKEN" {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GH_TOKEN="+token)
}

// prepareWarmGHShim sets up isolated Managed Bot GitHub CLI execution inside
// sessionDir whenever MULTICA_MANAGED_GH_AUTH=1 or MULTICA_ISOLATE_HOST_GH_AUTH=1
// is set:
//   - Active Managed Bot (MULTICA_MANAGED_GH_AUTH=1 with non-empty GH_TOKEN):
//     creates an empty 0o700 <sessionDir>/gh-config, fails closed if
//     MULTICA_CLI_PATH is missing, writes the per-turn rotating relay shim at
//     <sessionDir>/bin/gh, exports MULTICA_GH_PATH + MULTICA_GH_REAL_BIN, and
//     prepends <sessionDir>/bin to PATH.
//   - Isolated host GH without explicit credentials (e.g. cross-user Managed
//     Bot task whose token minting failed): creates an empty 0o700
//     <sessionDir>/gh-config, writes a fail-closed shim at <sessionDir>/bin/gh,
//     exports MULTICA_GH_PATH, and prepends <sessionDir>/bin to PATH so `gh`
//     and managed invocations explicitly reject instead of reading host auth.
//   - Isolated host GH with explicit custom_env credentials: isolates
//     GH_CONFIG_DIR when custom_env did not set one, while preserving direct
//     `gh` execution with the agent's explicit custom_env token.
func prepareWarmGHShim(sessionDir string, baseEnv, childEnv map[string]string) error {
	if isManagedGHProxyEnv(baseEnv) {
		return nil
	}
	managedActive := isManagedGHEnv(baseEnv) && strings.TrimSpace(baseEnv["GH_TOKEN"]) != ""
	isolatedHost := isIsolatedHostGHEnv(baseEnv)
	if !managedActive && !isolatedHost {
		return nil
	}

	if managedActive || strings.TrimSpace(baseEnv["GH_CONFIG_DIR"]) == "" {
		ghConfigDir := filepath.Join(sessionDir, "gh-config")
		if err := os.MkdirAll(ghConfigDir, 0o700); err != nil {
			return fmt.Errorf("create warm gh-config dir: %w", err)
		}
		childEnv["GH_CONFIG_DIR"] = ghConfigDir
	}

	if !managedActive {
		if hasExplicitGHCredential(baseEnv) {
			return nil
		}
		binDir := filepath.Join(sessionDir, "bin")
		shimPath, err := writeFailClosedGHShim(binDir, "multica gh: managed GitHub token is unavailable for this task and host credentials are isolated")
		if err != nil {
			return fmt.Errorf("write warm fail-closed gh shim: %w", err)
		}
		childEnv[ManagedGHPathEnv] = shimPath
		prependPathDir(childEnv, binDir)
		return nil
	}

	multicaCLI := strings.TrimSpace(baseEnv["MULTICA_CLI_PATH"])
	if multicaCLI == "" {
		return errors.New("managed GitHub auth requires MULTICA_CLI_PATH for warm session relay")
	}

	searchPath := childEnv["PATH"]
	if searchPath == "" {
		searchPath = os.Getenv("PATH")
	}
	realGH := lookPathSkipping(searchPath, "gh", "")

	binDir := filepath.Join(sessionDir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return fmt.Errorf("create warm gh shim dir: %w", err)
	}
	var shimPath string
	if realGH == "" {
		var err error
		shimPath, err = writeFailClosedGHShim(binDir, "multica gh relay unavailable: gh executable not found")
		if err != nil {
			return fmt.Errorf("write warm gh shim: %w", err)
		}
	} else if runtime.GOOS == "windows" {
		shimPath = filepath.Join(binDir, "gh.cmd")
		script := fmt.Sprintf("@echo off\r\n\"%s\" %s \"%s\" %%*\r\n", multicaCLI, GHRelayHelperArg, realGH)
		if err := os.WriteFile(shimPath, []byte(script), 0o700); err != nil {
			return fmt.Errorf("write warm gh shim: %w", err)
		}
	} else {
		shimPath = filepath.Join(binDir, "gh")
		script := fmt.Sprintf("#!/bin/sh\nexec %s %s %s \"$@\"\n",
			posixSingleQuote(multicaCLI), GHRelayHelperArg, posixSingleQuote(realGH))
		if err := os.WriteFile(shimPath, []byte(script), 0o700); err != nil {
			return fmt.Errorf("write warm gh shim: %w", err)
		}
	}
	childEnv[ManagedGHPathEnv] = shimPath
	if realGH != "" {
		childEnv[ManagedGHRealBinEnv] = realGH
	}
	prependPathDir(childEnv, binDir)
	return nil
}

// PrepareColdManagedGHEnv mirrors prepareWarmGHShim for non-warm runs (cold
// Claude/Codex, worktree mode, custom profile commands, and all non-pooled
// providers such as OpenCode and Hermes):
//   - Active Managed Bot: creates isolated empty GH_CONFIG_DIR, writes
//     PATH-independent MULTICA_GH_PATH shim, caches MULTICA_GH_REAL_BIN, and
//     prepends the shim directory to PATH.
//   - Isolated host GH without explicit credentials (e.g. cross-user mint
//     failure): creates isolated empty GH_CONFIG_DIR and writes a fail-closed
//     shim at MULTICA_GH_PATH + prepends it to PATH.
//   - Isolated host GH with explicit custom_env credentials: isolates
//     GH_CONFIG_DIR when custom_env did not set one while leaving `gh` free to
//     use the agent's explicit custom_env token.
func PrepareColdManagedGHEnv(taskTempDir string, env map[string]string) error {
	if isManagedGHProxyEnv(env) {
		return nil
	}
	managedActive := isManagedGHEnv(env) && strings.TrimSpace(env["GH_TOKEN"]) != ""
	isolatedHost := isIsolatedHostGHEnv(env)
	if !managedActive && !isolatedHost {
		return nil
	}

	if managedActive || strings.TrimSpace(env["GH_CONFIG_DIR"]) == "" {
		ghConfigDir := filepath.Join(taskTempDir, "gh-config")
		if err := os.MkdirAll(ghConfigDir, 0o700); err != nil {
			return fmt.Errorf("create managed gh-config dir: %w", err)
		}
		env["GH_CONFIG_DIR"] = ghConfigDir
	}

	if !managedActive {
		if hasExplicitGHCredential(env) {
			return nil
		}
		binDir := filepath.Join(taskTempDir, "gh-bin")
		shimPath, err := writeFailClosedGHShim(binDir, "multica gh: managed GitHub token is unavailable for this task and host credentials are isolated")
		if err != nil {
			return fmt.Errorf("write fail-closed gh shim: %w", err)
		}
		env[ManagedGHPathEnv] = shimPath
		prependPathDir(env, binDir)
		return nil
	}

	multicaCLI := strings.TrimSpace(env["MULTICA_CLI_PATH"])
	if multicaCLI == "" {
		return errors.New("managed GitHub auth requires MULTICA_CLI_PATH")
	}
	searchPath := env["PATH"]
	if searchPath == "" {
		searchPath = os.Getenv("PATH")
	}
	realGH := lookPathSkipping(searchPath, "gh", "")
	if realGH != "" {
		env[ManagedGHRealBinEnv] = realGH
	}
	binDir := filepath.Join(taskTempDir, "gh-bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return fmt.Errorf("create managed gh bin dir: %w", err)
	}
	var shimPath string
	if realGH == "" {
		var err error
		shimPath, err = writeFailClosedGHShim(binDir, "multica gh: gh executable not found on host")
		if err != nil {
			return fmt.Errorf("write managed gh shim: %w", err)
		}
	} else if runtime.GOOS == "windows" {
		shimPath = filepath.Join(binDir, "gh.cmd")
		script := fmt.Sprintf("@echo off\r\n\"%s\" gh %%*\r\n", multicaCLI)
		if err := os.WriteFile(shimPath, []byte(script), 0o700); err != nil {
			return fmt.Errorf("write managed gh shim: %w", err)
		}
	} else {
		shimPath = filepath.Join(binDir, "gh")
		script := fmt.Sprintf("#!/bin/sh\nexec %s gh \"$@\"\n", posixSingleQuote(multicaCLI))
		if err := os.WriteFile(shimPath, []byte(script), 0o700); err != nil {
			return fmt.Errorf("write managed gh shim: %w", err)
		}
	}
	env[ManagedGHPathEnv] = shimPath
	prependPathDir(env, binDir)
	return nil
}

// prepareFallbackColdManagedGHEnv runs PrepareColdManagedGHEnv when a
// SupportsWarmPool provider falls back to a cold/one-shot transport while
// the daemon's warm pool is enabled (so daemon.go skipped cold GH setup).
func prepareFallbackColdManagedGHEnv(baseEnv map[string]string) (map[string]string, func(), error) {
	if isManagedGHProxyEnv(baseEnv) || (!isManagedGHEnv(baseEnv) && !isIsolatedHostGHEnv(baseEnv)) {
		return baseEnv, nil, nil
	}
	// Already prepared by daemon.go (taskWarmPool == nil).
	if strings.TrimSpace(baseEnv[ManagedGHPathEnv]) != "" {
		return baseEnv, nil, nil
	}
	if !isManagedGHEnv(baseEnv) && hasExplicitGHCredential(baseEnv) && strings.TrimSpace(baseEnv["GH_CONFIG_DIR"]) != "" {
		return baseEnv, nil, nil
	}
	ghDir, err := os.MkdirTemp("", "multica-cold-gh-*")
	if err != nil {
		return nil, nil, fmt.Errorf("create cold managed gh dir: %w", err)
	}
	cloned := maps.Clone(baseEnv)
	if cloned == nil {
		cloned = make(map[string]string)
	}
	if err := PrepareColdManagedGHEnv(ghDir, cloned); err != nil {
		_ = os.RemoveAll(ghDir)
		return nil, nil, err
	}
	return cloned, func() { _ = os.RemoveAll(ghDir) }, nil
}

func writeFailClosedGHShim(binDir, message string) (string, error) {
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		shimPath := filepath.Join(binDir, "gh.cmd")
		script := fmt.Sprintf("@echo off\r\necho %s 1>&2\r\nexit /b 1\r\n", message)
		if err := os.WriteFile(shimPath, []byte(script), 0o700); err != nil {
			return "", err
		}
		return shimPath, nil
	}
	shimPath := filepath.Join(binDir, "gh")
	script := fmt.Sprintf("#!/bin/sh\necho %s >&2\nexit 1\n", posixSingleQuote(message))
	if err := os.WriteFile(shimPath, []byte(script), 0o700); err != nil {
		return "", err
	}
	return shimPath, nil
}

func prependPathDir(env map[string]string, binDir string) {
	searchPath := env["PATH"]
	if searchPath == "" {
		searchPath = os.Getenv("PATH")
	}
	if searchPath != "" {
		env["PATH"] = binDir + string(os.PathListSeparator) + searchPath
	} else {
		env["PATH"] = binDir
	}
}

func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func lookPathSkipping(pathEnv, name, skipPath string) string {
	skipClean := ""
	if strings.TrimSpace(skipPath) != "" {
		skipClean = filepath.Clean(skipPath)
	}
	if pathEnv == "" {
		p, err := exec.LookPath(name)
		if err != nil {
			return ""
		}
		if skipClean != "" && filepath.Clean(p) == skipClean {
			return ""
		}
		return p
	}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = []string{".exe", ".cmd", ".bat", ""}
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			cand := filepath.Join(dir, name+ext)
			if skipClean != "" && filepath.Clean(cand) == skipClean {
				continue
			}
			info, err := os.Stat(cand)
			if err != nil || info.IsDir() {
				continue
			}
			if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			return cand
		}
	}
	return ""
}
