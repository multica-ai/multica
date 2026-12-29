package taskfailure

import (
	"strings"
	"testing"
)

func TestACPResumeNotFound(t *testing.T) {
	t.Parallel()
	const resume = "hermes session/resume failed: session/resume: Internal error (code=-32603, data="
	const missing = resume + `{"details":"not_found"})`
	const want = ReasonAgentSessionResumeFailed
	for _, raw := range []string{
		missing,
		`qoder session/resume failed: session/resume: Internal error (code=-32603, data={"sessionId":"ses_test", "details": "not_found"})`,
	} {
		if got := Classify(raw); got != want {
			t.Errorf("Classify(%q) = %q, want %q", raw, got, want)
		}
		for _, reported := range []string{"", "agent_error", ReasonAgentUnknown.String(), ReasonAgentProviderServerError.String()} {
			if got := NormalizeDaemonReason(reported, raw); got != want {
				t.Errorf("NormalizeDaemonReason(%q, %q) = %q, want %q", reported, raw, got, want)
			}
		}
	}
	if got := NormalizeDaemonReason(ReasonRuntimeAccessDenied.String(), missing); got != ReasonRuntimeAccessDenied {
		t.Errorf("overrode explicit reason with %q", got)
	}

	for _, raw := range []string{
		"Internal error (code=-32603)",
		`provider returned error: Internal error (code=-32603, data={"details":"not_found"})`,
		strings.Replace(missing, "hermes", "provider", 1),
		"User input: " + missing,
		missing + "\nprovider returned error: HTTP 503",
		strings.ReplaceAll(missing, "session/resume", "session/load"),
		strings.ReplaceAll(missing, "session/resume", "session/prompt"),
		strings.ReplaceAll(missing, "session/resume", "session/set_model"),
		strings.Replace(missing, "session/resume:", "session/prompt:", 1),
		strings.Replace(missing, "-32603", "-32602", 1),
		resume + `{"details":"not_ready"})`,
		resume + `{"details":"NOT_FOUND"})`,
		resume + `{"Details":"not_found"})`,
		resume + `{"details":"model_not_found"})`,
		resume + `{"details":{"code":"not_found"}})`,
		resume + `{"input":{"details":"not_found"}})`,
		resume + `{"details":"not_found")`,
	} {
		if got := Classify(raw); got != ReasonAgentProviderServerError {
			t.Errorf("Classify(%q) = %q, want %q", raw, got, ReasonAgentProviderServerError)
		}
		if got := NormalizeDaemonReason(ReasonAgentProviderServerError.String(), raw); got != ReasonAgentProviderServerError {
			t.Errorf("NormalizeDaemonReason(%q) changed provider error to %q", raw, got)
		}
	}
}
