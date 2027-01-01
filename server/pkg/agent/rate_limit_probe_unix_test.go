//go:build !windows

package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestHelperDetachedStderrProcess(t *testing.T) {
	switch os.Getenv("MULTICA_TEST_CODEX_DETACHED_ROLE") {
	case "leader":
		// Spawn a detached grandchild (new session via Setsid) that inherits ONLY
		// stderr and sleeps 1.5s, then block waiting until killed by timeout.
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		grand := exec.Command(exe, "-test.run=^TestHelperDetachedStderrProcess$")
		grand.Env = append(os.Environ(), "MULTICA_TEST_CODEX_DETACHED_ROLE=grandchild")
		grand.Stdin = nil
		grand.Stdout = nil
		grand.Stderr = os.Stderr
		grand.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := grand.Start(); err != nil {
			os.Exit(3)
		}
		time.Sleep(10 * time.Second)
		os.Exit(0)
	case "grandchild":
		time.Sleep(1500 * time.Millisecond)
		os.Exit(0)
	default:
		return
	}
}

func TestProbeCodexTimeout_DetachedHelperInheritingStderr(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("MULTICA_TEST_CODEX_DETACHED_ROLE", "leader")

	// With proc.Stderr = nil (os.DevNull), a detached grandchild inheriting stderr
	// must NOT block proc.Wait() past the 200ms probe timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = probeCodexRateLimits(ctx, Command{
		Path:   exe,
		Prefix: []string{"-test.run=^TestHelperDetachedStderrProcess$", "--"},
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed > 800*time.Millisecond {
		t.Fatalf("probeCodexRateLimits took %v on 200ms timeout (detached helper held stderr open)", elapsed)
	}
}

func TestProbeRateLimits_UsesProbeDirectoryAndMiseOfflineGuard(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OPENAI_API_KEY", "")

	// Part 1: When a mise shim's `mise which` reports the tool is not installed,
	// none of the CLIs may execute the shim (preventing auto-install).
	t.Run("missing tool under mise shim never executes shim", func(t *testing.T) {
		dir := t.TempDir()
		miseBin := filepath.Join(dir, "mise")
		shimLog := filepath.Join(dir, "shim-executed.log")
		whichLog := filepath.Join(dir, "which-calls.log")
		script := fmt.Sprintf(`#!/bin/sh
name=$(basename "$0")
if [ "$name" = "mise" ] && [ "$1" = "which" ]; then
  printf '%%s|%%s|%%s|%%s\n' "$3" "$MISE_OFFLINE" "$MISE_AUTO_INSTALL" "$MISE_NOT_FOUND_AUTO_INSTALL" >> '%s'
  exit 1
fi
printf 'SHIM_RAN %%s %%s\n' "$name" "$*" >> '%s'
exit 0
`, whichLog, shimLog)
		if err := os.WriteFile(miseBin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			provider string
			tool     string
		}{
			{"codex", "codex"},
			{"antigravity", "agy"},
			{"grok", "grok"},
			{"omp", "omp"},
		} {
			shim := filepath.Join(dir, tc.tool)
			if err := os.Symlink(miseBin, shim); err != nil {
				t.Fatal(err)
			}
			// Run two consecutive rounds to confirm neither triggers the shim.
			for round := 0; round < 2; round++ {
				snap, _ := ProbeRateLimits(context.Background(), tc.provider, Command{Path: shim})
				if snap != nil {
					t.Fatalf("%s round %d unexpectedly returned snapshot %+v", tc.provider, round, snap)
				}
			}
		}
		if data, err := os.ReadFile(shimLog); err == nil {
			t.Fatalf("mise shim was executed despite tool missing:\n%s", string(data))
		}
		whichOut, err := os.ReadFile(whichLog)
		if err != nil {
			t.Fatalf("expected mise which pre-checks, got error: %v", err)
		}
		for _, tool := range []string{"codex|true|false|false", "agy|true|false|false", "grok|true|false|false", "omp|true|false|false"} {
			if !strings.Contains(string(whichOut), tool) {
				t.Fatalf("expected mise which offline check %q in:\n%s", tool, string(whichOut))
			}
		}
	})

	// Part 2: When a mise shim IS installed, all CLIs must run inside an
	// isolated temporary probe directory (not HOME or cwd) with offline mise env.
	t.Run("installed mise shim runs in isolated probe dir with offline env", func(t *testing.T) {
		dir := t.TempDir()
		miseBin := filepath.Join(dir, "mise")
		invLog := filepath.Join(dir, "invocations.log")
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		script := fmt.Sprintf(`#!/bin/sh
name=$(basename "$0")
if [ "$name" = "mise" ] && [ "$1" = "which" ]; then
  echo "/fake/$3"
  exit 0
fi
env_pwd=$(awk 'BEGIN{print ENVIRON["PWD"]}')
printf '%%s|%%s|%%s|%%s|%%s|%%s\n' "$name" "$(pwd)" "$env_pwd" "$MISE_OFFLINE" "$MISE_AUTO_INSTALL" "$MISE_NOT_FOUND_AUTO_INSTALL" >> '%s'
case "$name" in
  agy)
    for a in "$@"; do
      if [ "$a" = "--version" ]; then
        echo "agy 1.5.22"
        exit 0
      fi
    done
    printf '{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Pro","buckets":[{"id":"b1","window":"5h","remaining_fraction":0.8}]}]}}}\n'
    exit 0
    ;;
  omp)
    if [ "$1" = "--version" ]; then
      echo "omp/18.4.1"
      exit 0
    fi
    echo '{"reports":[{"provider":"anthropic","limits":[{"amount":{"usedFraction":0.5}}]}]}'
    exit 0
    ;;
  grok)
    printf '{"status":"ok","plan":"supergrok","period":"weekly","usedPercent":20}\n'
    exit 0
    ;;
  codex)
    while IFS= read -r line; do
      case "$line" in
        *'"initialize"'*)
          printf '{"jsonrpc":"2.0","id":1,"result":{}}\n'
          ;;
        *'"account/rateLimits/read"'*)
          printf '{"jsonrpc":"2.0","id":2,"result":{"rateLimits":{"planType":"pro","primary":{"usedPercent":25,"windowDurationMins":300}}}}\n'
          exit 0
          ;;
      esac
    done
    exit 0
    ;;
esac
`, invLog)
		if err := os.WriteFile(miseBin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			provider string
			tool     string
		}{
			{"codex", "codex"},
			{"antigravity", "agy"},
			{"grok", "grok"},
			{"omp", "omp"},
		} {
			shim := filepath.Join(dir, tc.tool)
			if err := os.Symlink(miseBin, shim); err != nil {
				t.Fatal(err)
			}
			snap, err := ProbeRateLimits(context.Background(), tc.provider, Command{Path: shim})
			if err != nil || snap == nil || len(snap.Windows) == 0 {
				t.Fatalf("ProbeRateLimits(%s) = (%+v, %v), want valid snapshot", tc.provider, snap, err)
			}
		}
		raw, err := os.ReadFile(invLog)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if len(lines) < 6 { // codex + grok + version and usage for both agy and omp
			t.Fatalf("expected >=6 shim invocations, got %d:\n%s", len(lines), string(raw))
		}
		for _, line := range lines {
			parts := strings.Split(line, "|")
			if len(parts) != 6 {
				t.Fatalf("unexpected invocation line: %q", line)
			}
			runDir, envPwd, offline, autoInst, notFoundInst := parts[1], parts[2], parts[3], parts[4], parts[5]
			if runDir == home || runDir == cwd || !strings.Contains(filepath.Base(runDir), "multica-probe-") {
				t.Fatalf("%s ran in non-isolated dir %q (home=%q cwd=%q)", parts[0], runDir, home, cwd)
			}
			if envPwd == home || envPwd == cwd || !strings.Contains(filepath.Base(envPwd), "multica-probe-") {
				t.Fatalf("%s inherited non-isolated PWD=%q (home=%q cwd=%q)", parts[0], envPwd, home, cwd)
			}
			if offline != "true" || autoInst != "false" || notFoundInst != "false" {
				t.Fatalf("%s missing offline mise env: offline=%q auto=%q notFound=%q", parts[0], offline, autoInst, notFoundInst)
			}
		}
	})
}
