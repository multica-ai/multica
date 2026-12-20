package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// GHRelayHelperArg is the internal invocation sentinel for the warm-pool `gh`
// shim. Warm pooled provider processes strip volatile per-turn Managed Bot
// GH_TOKEN from their static OS environment and prepend a per-session shim dir
// to PATH; each `gh` call invokes
// `<multica-cli> __multica-gh-relay <real-gh> <args...>` so `gh` always
// receives the active turn's freshly rotated GH_TOKEN from
// MULTICA_TASK_ENV_FILE and fails closed while the pooled process is idle.
const (
	GHRelayHelperArg = "__multica-gh-relay"
	// ManagedGHAuthEnv marks runs whose GH_TOKEN was minted per-turn by the
	// daemon's Managed Bot GitHub App flow (as opposed to a static user
	// custom_env["GH_TOKEN"]). Including this stable marker in the warm-pool
	// fingerprint lets Managed Bot token rotation reuse warm processes while
	// still invalidating the pool if Managed Bot auth turns on/off.
	ManagedGHAuthEnv = "MULTICA_MANAGED_GH_AUTH"
)

func isManagedGHEnv(env map[string]string) bool {
	return strings.TrimSpace(env[ManagedGHAuthEnv]) == "1"
}

// RunGHRelay executes the real `gh` binary with the active turn's GH_TOKEN from
// MULTICA_TASK_ENV_FILE, failing closed if the task env overlay is missing,
// inactive, or carries no GH_TOKEN. Returns the child exit code.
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

	child := exec.Command(realGH, ghArgs...)
	child.Stdin = os.Stdin
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	child.Env = setOrReplaceEnv(os.Environ(), "GH_TOKEN", token)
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

func setOrReplaceEnv(base []string, key, value string) []string {
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if k == key || (runtime.GOOS == "windows" && strings.EqualFold(k, key)) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, key+"="+value)
}

// prepareWarmGHShim creates a lightweight `gh` shim inside sessionDir/bin when
// a pooled session uses daemon-managed per-turn GH_TOKEN (MULTICA_MANAGED_GH_AUTH=1)
// and MULTICA_CLI_PATH, prepending sessionDir/bin to childEnv["PATH"]. Because
// this runs inside prepareWarmSessionDir (after warmFingerprint is computed),
// PATH stays stable across turns while every `gh` invocation dynamically reads
// the current turn's rotated GH_TOKEN from MULTICA_TASK_ENV_FILE.
func prepareWarmGHShim(sessionDir string, baseEnv, childEnv map[string]string) {
	if !isManagedGHEnv(baseEnv) || strings.TrimSpace(baseEnv["GH_TOKEN"]) == "" {
		return
	}
	multicaCLI := strings.TrimSpace(baseEnv["MULTICA_CLI_PATH"])
	if multicaCLI == "" {
		return
	}
	searchPath := childEnv["PATH"]
	if searchPath == "" {
		searchPath = os.Getenv("PATH")
	}
	realGH := lookPathIn(searchPath, "gh")
	if realGH == "" {
		return
	}

	binDir := filepath.Join(sessionDir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return
	}
	if runtime.GOOS == "windows" {
		shimPath := filepath.Join(binDir, "gh.cmd")
		script := fmt.Sprintf("@echo off\r\n\"%s\" %s \"%s\" %%*\r\n", multicaCLI, GHRelayHelperArg, realGH)
		if err := os.WriteFile(shimPath, []byte(script), 0o700); err != nil {
			return
		}
	} else {
		shimPath := filepath.Join(binDir, "gh")
		script := fmt.Sprintf("#!/bin/sh\nexec %s %s %s \"$@\"\n",
			posixSingleQuote(multicaCLI), GHRelayHelperArg, posixSingleQuote(realGH))
		if err := os.WriteFile(shimPath, []byte(script), 0o700); err != nil {
			return
		}
	}
	if searchPath != "" {
		childEnv["PATH"] = binDir + string(os.PathListSeparator) + searchPath
	} else {
		childEnv["PATH"] = binDir
	}
}

func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func lookPathIn(pathEnv, name string) string {
	if pathEnv == "" {
		p, err := exec.LookPath(name)
		if err != nil {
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
