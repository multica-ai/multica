package taskfailure

import "testing"

// An installed daemon without classify rule 3's opencode "authentication
// required" phrase reports a provider auth rejection as the catchall. The
// server must upgrade it, or the execution log row and the chat failure card
// both degrade to generic copy with no recovery action.
func TestNormalizeDaemonReasonUpgradesOpencodeAuthCatchall(t *testing.T) {
	const raw = "opencode session/prompt failed: session/prompt: Authentication required: provider authentication required (code=-32000, data={})"

	for _, reason := range []string{"", "agent_error", ReasonAgentUnknown.String()} {
		if got := NormalizeDaemonReason(reason, raw); got != ReasonAgentProviderAuthOrAccess {
			t.Errorf("NormalizeDaemonReason(%q) = %q, want %q", reason, got, ReasonAgentProviderAuthOrAccess)
		}
	}

	// A specific reason is the daemon's own verdict and stays put.
	if got := NormalizeDaemonReason(ReasonAgentProviderAuthOrAccess.String(), raw); got != ReasonAgentProviderAuthOrAccess {
		t.Errorf("specific reason changed: got %q, want %q", got, ReasonAgentProviderAuthOrAccess)
	}

	// Classify must agree: mixed evidence that names the context window
	// outright belongs to the overflow bucket (the earlier #6360 upgrade
	// rule), not auth.
	mixed := raw + " — context window limit exceeded"
	if got := NormalizeDaemonReason(ReasonAgentUnknown.String(), mixed); got != ReasonAgentContextOverflow {
		t.Errorf("mixed evidence upgraded: got %q, want %q", got, ReasonAgentContextOverflow)
	}

	// The witness itself is required; catchall rows without it stay.
	if got := NormalizeDaemonReason(ReasonAgentUnknown.String(), "worker exited unexpectedly"); got != ReasonAgentUnknown {
		t.Errorf("unrelated catchall changed: got %q, want %q", got, ReasonAgentUnknown)
	}
}
