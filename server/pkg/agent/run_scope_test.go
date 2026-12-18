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
