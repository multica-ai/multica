package daemon

import (
	"strings"
	"testing"
)

// These assert the signal, not the wiring: a run is a loop when the same call
// keeps returning the same output, and everything else has to keep going.

func repeatedCall(t *testing.T, tracker *repeatTracker, tool, input, output string) bool {
	t.Helper()
	tracker.Call("call-1", tool, map[string]any{"cmd": input})
	return tracker.Result("call-1", tool, output)
}

func TestRepeatTrackerStopsOnTheSameOutput(t *testing.T) {
	tracker := newRepeatTracker()
	if repeatedCall(t, tracker, "bash", "xcrun simctl boot", "error: no such device") {
		t.Fatal("stopped on the first repeat")
	}
	if repeatedCall(t, tracker, "bash", "xcrun simctl boot", "error: no such device") {
		t.Fatal("stopped on the second repeat")
	}
	if !repeatedCall(t, tracker, "bash", "xcrun simctl boot", "error: no such device") {
		t.Fatal("three identical results is a loop, and the run did not stop")
	}
	if note := tracker.Note(); !strings.Contains(note, "`bash`") || !strings.Contains(note, "3 times") {
		t.Fatalf("note = %q, want the tool and the repeat count", note)
	}
}

func TestRepeatTrackerStopsOnAnAlternatingLoop(t *testing.T) {
	tracker := newRepeatTracker()
	// Tap, snapshot, tap again: the failure this was built for alternates, so a
	// strictly consecutive check would never see three in a row. Two rounds are
	// progress; the third tap is the one that repeats often enough.
	round := func() bool {
		tracker.Call("tap", "tap", map[string]any{"elementRef": "e12"})
		if tracker.Result("tap", "tap", "tapped") {
			return true
		}
		tracker.Call("snapshot", "snapshot", map[string]any{"app": "Simulator"})
		return tracker.Result("snapshot", "snapshot", "screen unchanged")
	}
	for i := 0; i < 2; i++ {
		if round() {
			t.Fatalf("round %d repeated twice and stopped the run", i+1)
		}
	}
	if !round() {
		t.Fatal("the third tap repeated the first two and the run did not stop")
	}
}

func TestRepeatTrackerIgnoresDifferentOutput(t *testing.T) {
	tracker := newRepeatTracker()
	for i := 0; i < 10; i++ {
		tracker.Call("call-1", "bash", map[string]any{"cmd": "git status"})
		if tracker.Result("call-1", "bash", "changed files: "+string(rune('a'+i))) {
			t.Fatal("a call whose output keeps changing is progress, not a loop")
		}
	}
}

func TestRepeatTrackerIgnoresDifferentCallsWithTheSameOutput(t *testing.T) {
	tracker := newRepeatTracker()
	// Reading three different files that happen to be empty is not a loop.
	for _, path := range []string{"a.md", "b.md", "c.md"} {
		tracker.Call(path, "read", map[string]any{"path": path})
		if tracker.Result(path, "read", "") {
			t.Fatalf("reading %s tripped the tracker", path)
		}
	}
}

func TestRepeatTrackerFallsBackToTheToolName(t *testing.T) {
	tracker := newRepeatTracker()
	// Providers that do not correlate calls give no id; the tool name still
	// separates one call from another.
	tracker.Call("", "bash", map[string]any{"cmd": "npm test"})
	if tracker.Result("", "bash", "2 failing") {
		t.Fatal("stopped on the first result")
	}
	tracker.Call("", "bash", map[string]any{"cmd": "npm test"})
	tracker.Result("", "bash", "2 failing")
	tracker.Call("", "bash", map[string]any{"cmd": "npm test"})
	if !tracker.Result("", "bash", "2 failing") {
		t.Fatal("the same tool kept returning the same output and the run did not stop")
	}
}

func TestRepeatTrackerIgnoresWhatItCannotAttribute(t *testing.T) {
	tracker := newRepeatTracker()
	// No call and no tool name: three identical outputs prove nothing.
	for i := 0; i < 5; i++ {
		if tracker.Result("", "", "ok") {
			t.Fatal("an unattributable result ended the run")
		}
	}
}

func TestRepeatTrackerNilIsInert(t *testing.T) {
	var tracker *repeatTracker
	tracker.Call("call-1", "bash", nil)
	if tracker.Result("call-1", "bash", "same") {
		t.Fatal("a nil tracker must never stop a run")
	}
	if tracker.Note() != "" {
		t.Fatal("a nil tracker has no note")
	}
}
