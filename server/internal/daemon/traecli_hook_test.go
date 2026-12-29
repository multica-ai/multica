package daemon

import (
	"errors"
	"runtime"
	"slices"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestTraecliHookCommand(t *testing.T) {
	originalResolveSelfExecutable := resolveSelfExecutable
	t.Cleanup(func() { resolveSelfExecutable = originalResolveSelfExecutable })
	resolveSelfExecutable = func() (string, error) { return "/usr/local/bin/multica", nil }

	want := []string{"/usr/local/bin/multica", agent.TraecliHookHelperArg}
	if runtime.GOOS == "windows" {
		want = nil
	}
	if got := traecliHookCommand("traecli"); !slices.Equal(got, want) {
		t.Fatalf("traecli hook command = %q, want %q", got, want)
	}
	if got := traecliHookCommand("codex"); got != nil {
		t.Fatalf("codex got the traecli hook command %q", got)
	}

	resolveSelfExecutable = func() (string, error) { return "", errors.New("unresolvable") }
	if got := traecliHookCommand("traecli"); got != nil {
		t.Fatalf("hook command without an executable = %q, want none", got)
	}
}
