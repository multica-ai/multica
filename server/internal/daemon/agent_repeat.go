package daemon

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// repeatTracker stops a run that is circling.
//
// The idle watchdog measures silence, so it cannot fire on the failure mode that
// costs the most: a run that is busy — dozens of tool calls a minute — and making
// no progress. The run this was written for spent 104 minutes and 223 tool calls
// on a four-file tweak, roughly 200 of them rebuilding a simulator environment it
// could not build, while the watchdog saw steady activity the whole time and
// would have waited out its full window.
//
// The signal is the tool traffic itself: the same call returning the same output,
// over and over. It does not claim the work is wrong — only that the run should
// hand back to a human with an explanation — which is why the stop is reported as
// agent_blocked rather than as an error.
//
// A nil *repeatTracker is valid and inert: callers that do not track repeats
// build none, and every method tolerates the nil receiver.

const (
	// repeatLimit is how often one call may return the same output inside
	// repeatWindow before the run is treated as looping. A retry after a failure
	// is normal; a third identical result is not.
	repeatLimit = 3
	// repeatWindow counts a window rather than a run of consecutive matches. The
	// failure this was built for alternates — tap an element, take a snapshot,
	// tap it again — so a strictly consecutive check would never see three in a
	// row.
	repeatWindow = 8
	// repeatDigestBytes bounds how much of a result feeds the digest. Screenshots
	// and file dumps are megabytes; the head already separates "changed" from
	// "unchanged".
	repeatDigestBytes = 4096
	// repeatPendingCalls bounds the call-id map, so a backend that emits a
	// tool_use without a matching tool_result cannot grow it without limit.
	repeatPendingCalls = 64
)

// repeatStop records why the run was stopped, for the note the user reads.
type repeatStop struct {
	tool    string
	repeats int
	calls   int
}

type repeatTracker struct {
	mu sync.Mutex

	// pending maps a call id to the digest basis of its call, so a result can be
	// compared with the result of an identical call.
	pending map[string]string
	// recent holds the digests of the last repeatWindow pairs; repeats is how
	// many of them match the newest one.
	recent  [][sha256.Size]byte
	repeats int
	calls   int
	stop    *repeatStop
}

func newRepeatTracker() *repeatTracker {
	return &repeatTracker{pending: map[string]string{}}
}

// Call records a tool call. callID may be empty for providers that do not
// correlate calls with results.
func (t *repeatTracker) Call(callID, tool string, input map[string]any) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stop != nil {
		return
	}
	t.calls++
	if callID == "" {
		return
	}
	if len(t.pending) >= repeatPendingCalls {
		t.pending = map[string]string{}
	}
	t.pending[callID] = digestBasis(tool, input)
}

// Result records a tool result and reports whether the same call has now
// returned the same output often enough to call the run a loop.
func (t *repeatTracker) Result(callID, tool, output string) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stop != nil {
		return false
	}
	basis := t.pending[callID]
	delete(t.pending, callID)
	// Without a call basis and without a tool name there is nothing to compare
	// two results on; guessing from the output alone would end runs that merely
	// print the same thing twice.
	if basis == "" && tool == "" {
		return false
	}
	digest := digestResult(basis, tool, output)
	t.recent = append(t.recent, digest)
	if len(t.recent) > repeatWindow {
		t.recent = t.recent[len(t.recent)-repeatWindow:]
	}
	t.repeats = 0
	for _, seen := range t.recent {
		if seen == digest {
			t.repeats++
		}
	}
	if t.repeats < repeatLimit {
		return false
	}
	t.stop = &repeatStop{tool: tool, repeats: t.repeats, calls: t.calls}
	return true
}

// Note explains the stopped run in one paragraph. It is read where the run's
// other failures are read, so it says what happened, what is intact and what to
// do next without assuming the transcript was read.
func (t *repeatTracker) Note() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	stop := t.stop
	t.mu.Unlock()
	if stop == nil {
		return ""
	}
	tool := stop.tool
	if tool == "" {
		tool = "The same call"
	} else {
		tool = fmt.Sprintf("`%s`", tool)
	}
	return fmt.Sprintf(
		"The run stopped itself: %s returned an identical result %d times within the last %d tool calls, "+
			"so it was treated as looping and ended after %d tool calls. Nothing was discarded — the working tree "+
			"and the session are intact. Reply to continue, or split the remaining work into a smaller task.",
		tool, stop.repeats, repeatWindow, stop.calls,
	)
}

func digestBasis(tool string, input map[string]any) string {
	encoded, err := json.Marshal(input)
	if err != nil {
		encoded = []byte(fmt.Sprintf("%v", input))
	}
	return tool + "\x00" + string(encoded)
}

func digestResult(basis, tool, output string) [sha256.Size]byte {
	if len(output) > repeatDigestBytes {
		output = output[:repeatDigestBytes]
	}
	return sha256.Sum256([]byte(strings.Join([]string{basis, tool, output}, "\x00")))
}
