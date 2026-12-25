package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestRuntimeProcessesAreReapedThroughTheRunScope keeps every backend on the
// run-scope exit path. A runtime reaped with a plain cmd.Wait leaves whatever
// its CLI started running on Linux and macOS (GH #8153); the helpers in
// run_scope_unix.go stop that first.
//
// The few direct reaps that remain are deliberate and counted here:
//   - runOwned and the collector reap their probe first, because a wrapper can
//     exit before the program it started has printed the answer, then stop the
//     rest with releaseOwnedProcessTree;
//   - an ACP managed terminal's leader exiting must not stop its background
//     processes before terminal/release (they belong to the session's scope);
//   - Windows owns the tree through a Job Object instead.
func TestRuntimeProcessesAreReapedThroughTheRunScope(t *testing.T) {
	allowed := map[string]int{
		"acp_terminal.go":    1,
		"launch.go":          1,
		"run_collect.go":     1,
		"proc_windows.go":    1,
		"run_scope_unix.go":  4,
		"run_scope_other.go": 4,
	}
	wait := regexp.MustCompile(`\b(?:\w*(?:\.cmd|[cC]md)|proc)\.(?:Process\.)?Wait\b`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, line := range strings.Split(string(raw), "\n") {
			if code, _, _ := strings.Cut(line, "//"); wait.MatchString(code) {
				count++
			}
		}
		if count != allowed[file] {
			t.Errorf("%s reaps a runtime process directly %d times, want %d: use waitOwnedProcessTree (or another helper in run_scope_unix.go) so what the CLI started is stopped before its leader is reaped",
				file, count, allowed[file])
		}
	}
}

// A run inside a run (an agent running a daemon, or these tests under one)
// extends the outer value, so both scopes recognise the inner processes.
func TestRunScopeEnvNestsInsteadOfReplacing(t *testing.T) {
	env := withRunScopeEnv([]string{"A=1", runScopeEnv + "=outer", "B=2"}, "inner")
	if got, want := strings.Join(env, " "), "A=1 B=2 "+runScopeEnv+"=outer:inner"; got != want {
		t.Fatalf("env = %q, want %q", got, want)
	}
	block := []byte(strings.Join(env, "\x00") + "\x00\x00" + runScopeEnv + "=after-the-end\x00")
	value, known := environValue(block, runScopeEnv)
	if !known || !runScopeValueHas(value, "outer") || !runScopeValueHas(value, "inner") || runScopeValueHas(value, "out") {
		t.Fatalf("environValue = %q known=%v", value, known)
	}
	// Darwin reveals no environment at all for its platform binaries.
	if _, known := environValue([]byte("\x00\x00"), runScopeEnv); known {
		t.Fatal("an empty environment block counted as readable")
	}
}
