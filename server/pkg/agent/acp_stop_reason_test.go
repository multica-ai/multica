package agent

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestACPStopReasonFailure(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		stopReason string
		want       string
	}{
		{"", ""},
		{"end_turn", ""},
		{"  end_turn  ", ""},
		{"cancelled", ""},
		{"max_turn_requests", "kimi stopped: the turn reached its maximum number of model requests"},
		{"max_tokens", "kimi stopped: the model hit its output length limit"},
		{"refusal", "kimi stopped: the provider refused the request"},
		{"error", "kimi ended the turn with stopReason=error"},
	} {
		if got := acpStopReasonFailure("kimi", tc.stopReason); got != tc.want {
			t.Errorf("acpStopReasonFailure(%q) = %q, want %q", tc.stopReason, got, tc.want)
		}
	}

	long := strings.Repeat("x", acpMaxErrorLineLen*2)
	if got := acpStopReasonFailure("kimi", long); len(got) > acpMaxErrorLineLen+len("…(truncated)") {
		t.Errorf("unknown stopReason not truncated: %d bytes", len(got))
	}
}

// A stopReason only explains a run nothing else already decided: timeouts,
// aborts and failures the backend attributed more precisely keep their error.
func TestFailACPRunOnStopReasonKeepsDecidedOutcome(t *testing.T) {
	t.Parallel()

	for _, status := range []string{"failed", "timeout", "aborted"} {
		gotStatus, gotErr := failACPRunOnStopReason("kimi", status, "earlier reason", "refusal")
		if gotStatus != status || gotErr != "earlier reason" {
			t.Errorf("status %q: got (%q, %q), want it unchanged", status, gotStatus, gotErr)
		}
	}
	gotStatus, gotErr := failACPRunOnStopReason("kimi", "completed", "", "end_turn")
	if gotStatus != "completed" || gotErr != "" {
		t.Errorf("end_turn: got (%q, %q), want completed", gotStatus, gotErr)
	}
	gotStatus, gotErr = failACPRunOnStopReason("kimi", "completed", "", "refusal")
	if gotStatus != "failed" || gotErr != "kimi stopped: the provider refused the request" {
		t.Errorf("refusal: got (%q, %q), want failed", gotStatus, gotErr)
	}
}

// A capped or refused turn is not a context overflow, an auth failure or a rate
// limit; classifying it as one would send the daemon down the wrong recovery.
func TestACPStopReasonFailureClassifiesAsGenericAgentFailure(t *testing.T) {
	t.Parallel()

	for _, reason := range []string{"max_turn_requests", "max_tokens", "refusal", "error"} {
		msg := acpStopReasonFailure("grok", reason)
		if got := taskfailure.Classify(msg); got != taskfailure.ReasonAgentUnknown {
			t.Errorf("Classify(%q) = %q, want %q", msg, got, taskfailure.ReasonAgentUnknown)
		}
	}
	// OpenCode refuses only when the provider's content filter blocked the
	// response, so its refusal has a known cause (GH #13909).
	msg := acpStopReasonFailure("opencode", "refusal")
	if got := taskfailure.Classify(msg); got != taskfailure.ReasonAgentProviderContentFilter {
		t.Errorf("Classify(%q) = %q, want %q", msg, got, taskfailure.ReasonAgentProviderContentFilter)
	}
}
