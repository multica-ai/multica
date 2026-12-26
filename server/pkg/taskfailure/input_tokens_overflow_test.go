package taskfailure

import "testing"

// claudeInputTokenOverflow is the error Claude Code reports once a session's
// transcript outgrows the model. A later comment and a manual rerun both
// reproduce it when they resume the same over-full session, which they do
// while the text is classified agent_error.unknown.
const claudeInputTokenOverflow = "API Error: 400 This request has ~1234567 input tokens, but claude-opus-5-5 supports up to 1000000 tokens."

func TestInputTokensOverModelLimit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"claude code wording", claudeInputTokenOverflow, true},
		{"another request size", "API Error: 400 This request has ~1100000 input tokens, but claude-opus-5-5 supports up to 1000000 tokens.", true},
		{"provider json body", `API Error: 400 {"type":"error","error":{"type":"invalid_request_error","message":"This request has 1234567 input tokens, but claude-opus-5-5 supports up to 1000000 tokens."}}`, true},
		{"grouped digits", "This request has 1,623,976 input tokens, but the model supports up to 1,000,000 tokens", true},
		{"upper case", "THIS REQUEST HAS ~1234567 INPUT TOKENS, BUT CLAUDE-OPUS-5-5 SUPPORTS UP TO 1000000 TOKENS.", true},
		// The resume queries' `.` spans newlines in PostgreSQL, so the Go
		// predicate must agree when the counts land on separate lines.
		{"counts on separate lines", "This request has ~1234567 input tokens,\nbut claude-opus-5-5 supports up to 1000000 tokens.", true},

		// A per-minute quota can carry the same two counts. Waiting it out
		// works, so it must not retire the session.
		{"per-minute quota with the same counts", "This request has 1500000 input tokens, but your plan supports up to 1000000 tokens per minute", false},
		{"tpm label", "This request has 1500000 input tokens, but the TPM limit supports up to 1000000 tokens", false},
		{"rate limit wording", "rate limit: this request has 1500000 input tokens, but the key supports up to 1000000 tokens", false},
		// Both counts are required.
		{"no input count", "claude-opus-5-5 supports up to 1000000 tokens", false},
		{"no model maximum", "This request has ~1234567 input tokens", false},
		{"usage report", "input tokens: 1234567, output tokens: 2048", false},
		{"empty", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := InputTokensOverModelLimit(tc.in); got != tc.want {
				t.Errorf("InputTokensOverModelLimit(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestClassifyInputTokensOverModelLimit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want Reason
	}{
		{"claude code wording", claudeInputTokenOverflow, ReasonAgentContextOverflow},
		{"per-minute quota stays a rate limit", "Rate limit exceeded: this request has 1500000 input tokens, but your plan supports up to 1000000 tokens per minute", ReasonAgentProviderCapacityOrRateLimit},
		{"per-minute quota without a limit word is not an overflow", "This request has 1500000 input tokens, but your plan supports up to 1000000 tokens per minute", ReasonAgentUnknown},
		{"model maximum alone stays unknown", "claude-opus-5-5 supports up to 1000000 tokens", ReasonAgentUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.in); got != tc.want {
				t.Errorf("Classify(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// An installed daemon older than this rule reports agent_error.unknown. The
// server upgrades it at the boundary so the session is retired without waiting
// for every host to update.
func TestNormalizeDaemonReasonUpgradesInputTokensOverModelLimit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		reason string
		raw    string
		want   Reason
	}{
		{"old daemon catchall", string(ReasonAgentUnknown), claudeInputTokenOverflow, ReasonAgentContextOverflow},
		{"pre-MUL-1949 coarse reason", "agent_error", claudeInputTokenOverflow, ReasonAgentContextOverflow},
		{"current daemon passes through", string(ReasonAgentContextOverflow), claudeInputTokenOverflow, ReasonAgentContextOverflow},
		{"refined reason is left alone", string(ReasonAgentProcessFailure), "claude exited with error: exit status 1: " + claudeInputTokenOverflow, ReasonAgentProcessFailure},
		{"per-minute quota is not upgraded", string(ReasonAgentUnknown), "This request has 1500000 input tokens, but your plan supports up to 1000000 tokens per minute", ReasonAgentUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeDaemonReason(tc.reason, tc.raw); got != tc.want {
				t.Errorf("NormalizeDaemonReason(%q, %q) = %q, want %q", tc.reason, tc.raw, got, tc.want)
			}
		})
	}
}
