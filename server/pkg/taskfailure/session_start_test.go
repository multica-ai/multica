package taskfailure

import "testing"

// GH #14212, GH #9272: a runtime that cannot restore or create a session fails
// before any model call, so "Internal error" alone must not blame the provider.
func TestSessionStartInternalErrorIsNotProviderFailure(t *testing.T) {
	t.Parallel()

	const serverError = ReasonAgentProviderServerError
	for _, tc := range []struct {
		name string
		raw  string
		want Reason
	}{
		{"resume not found", `hermes session/resume failed: session/resume: Internal error (code=-32603, data={"details":"not_found"})`, ReasonAgentUnknown},
		{"new session, gateway not ready", `hermes session/new failed: session/new: Internal error (code=-32603, data={"details":"Gateway inaccessible: not_ready"})`, ReasonAgentUnknown},
		{"load without data", `kiro session/load failed: session/load: Internal error (code=-32603)`, ReasonAgentUnknown},
		{"load, short adapter wording", `dim session/load: session/load: Internal error (code=-32603, data=lock held)`, ReasonAgentUnknown},
		{"resume, long adapter wording", `reasonix session/resume rejected the saved session: session/resume: Internal error (code=-32603, data=unknown session)`, ReasonAgentUnknown},
		{"phrase repeated in data", `kimi session/new failed: session/new: Internal error (code=-32603, data={"message":"Internal error"})`, ReasonAgentUnknown},
		// provider_network retries automatically, so the inner text must not pick it.
		{"network wording in data", `mcode session/new failed: session/new: Internal error (code=-32603, data=connection refused)`, ReasonAgentUnknown},

		{"provider 5xx in data", `hermes session/new failed: session/new: Internal error (code=-32603, data=upstream returned HTTP 503)`, serverError},
		{"provider wording in data", `hermes session/new failed: session/new: Internal error (code=-32603, data=Provider returned error)`, serverError},
		{"prompt error", `hermes session/prompt failed: session/prompt: Internal error (code=-32603, data={"details":"not_found"})`, serverError},
		{"quoted by a prompt error", `hermes session/prompt failed: session/prompt: Internal error (code=-32603, data=hermes session/new failed: session/new: Internal error (code=-32603))`, serverError},
		{"quoted tool output", `tool output: hermes session/new failed: session/new: Internal error (code=-32603)`, serverError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The daemon decides on a fresh-session retry from Classify, so its
			// answer stays as it was; only the final report is corrected.
			if got := Classify(tc.raw); got != serverError {
				t.Errorf("Classify = %q, want %q", got, serverError)
			}
			if got := NormalizeDaemonReason(serverError.String(), tc.raw); got != tc.want {
				t.Errorf("NormalizeDaemonReason = %q, want %q", got, tc.want)
			}
		})
	}
}

// A cause the classifier does recognize is not replaced by the catchall.
func TestSessionStartFailureKeepsRecognizedCause(t *testing.T) {
	t.Parallel()

	const prefix = `hermes session/new failed: session/new: Internal error (code=-32603, data=`
	for data, want := range map[string]Reason{
		"401 invalid api key":         ReasonAgentProviderAuthOrAccess,
		"HTTP 429":                    ReasonAgentProviderCapacityOrRateLimit,
		"insufficient balance":        ReasonAgentProviderQuotaLimit,
		"No LLM provider configured.": ReasonAgentMissingConfig,
	} {
		raw := prefix + data + ")"
		reported := Classify(raw)
		if reported != want {
			t.Errorf("Classify(%q) = %q, want %q", raw, reported, want)
		}
		if got := NormalizeDaemonReason(reported.String(), raw); got != want {
			t.Errorf("NormalizeDaemonReason(%q) = %q, want %q", raw, got, want)
		}
	}
	for _, reason := range []Reason{ReasonTimeout, ReasonEnvironmentPrepareFailed, ReasonAgentProviderNetwork} {
		if got := NormalizeDaemonReason(reason.String(), prefix+"not_ready)"); got != reason {
			t.Errorf("NormalizeDaemonReason(%q) = %q, want it left alone", reason, got)
		}
	}
}
