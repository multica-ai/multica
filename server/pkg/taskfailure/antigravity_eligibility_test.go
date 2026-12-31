package taskfailure

import (
	"strings"
	"testing"
)

func TestAntigravityEligibilityEOF(t *testing.T) {
	t.Parallel()

	const load = `Eligibility check failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist": EOF`
	const user = `Eligibility check failed: Get "https://www.googleapis.com/oauth2/v2/userinfo": EOF`
	const fetch = `Eligibility check failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchUserInfo": EOF`
	for _, tc := range []struct {
		name string
		msg  string
	}{
		{"structured result", load},
		{"result with stderr", user + "; agy stderr: error: " + user},
		{"user info", fetch},
		{"exit with stderr", "agy exited with error: exit status 1; agy stderr: error: " + load},
		{"unexpected EOF", strings.Replace(user, ": EOF", ": unexpected EOF", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.msg); got != ReasonAgentProviderNetwork {
				t.Errorf("Classify = %q, want %q", got, ReasonAgentProviderNetwork)
			}
			for _, reason := range []Reason{ReasonAgentUnknown, ReasonAgentProcessFailure, "agent_error"} {
				if got := NormalizeDaemonReason(string(reason), tc.msg); got != ReasonAgentProviderNetwork {
					t.Errorf("NormalizeDaemonReason(%q) = %q, want %q", reason, got, ReasonAgentProviderNetwork)
				}
			}
		})
	}
}

func TestAntigravityEligibilityEOFBoundaries(t *testing.T) {
	t.Parallel()

	const check = `Eligibility check failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist": EOF`
	for _, tc := range []struct {
		msg  string
		want Reason
	}{
		{"EOF", ReasonAgentUnknown},
		{"MCP tool failed: " + check, ReasonAgentUnknown},
		{"tool exited with error: exit status 1; agy stderr: error: " + check, ReasonAgentProcessFailure},
		{`Eligibility check failed: Post "https://example.org/v1internal:loadCodeAssist": EOF`, ReasonAgentUnknown},
		{`Get "https://www.googleapis.com/oauth2/v2/userinfo": EOF`, ReasonAgentUnknown},
		{`Eligibility check failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent": EOF`, ReasonAgentUnknown},
		{check + " while parsing configuration", ReasonAgentUnknown},
		{check + "; agy stderr: 401 unauthorized", ReasonAgentProviderAuthOrAccess},
		{check + "; agy stderr: quota exceeded", ReasonAgentProviderQuotaLimit},
		{check + "; agy stderr: 429 rate limit", ReasonAgentProviderCapacityOrRateLimit},
	} {
		if got := Classify(tc.msg); got != tc.want {
			t.Errorf("Classify(%q) = %q, want %q", tc.msg, got, tc.want)
		}
		if got := NormalizeDaemonReason(string(ReasonAgentUnknown), tc.msg); got == ReasonAgentProviderNetwork {
			t.Errorf("unexpected retryable upgrade for %q", tc.msg)
		}
	}
	for _, prefix := range legacyEnvironmentPrepareWitnesses {
		if got := NormalizeDaemonReason(string(ReasonAgentUnknown), prefix+" "+check); got != ReasonEnvironmentPrepareFailed {
			t.Errorf("NormalizeDaemonReason(%q) = %q, want %q", prefix, got, ReasonEnvironmentPrepareFailed)
		}
	}
	if got := NormalizeDaemonReason(string(ReasonAgentProviderAuthOrAccess), check); got != ReasonAgentProviderAuthOrAccess {
		t.Errorf("overwrote explicit auth failure with %q", got)
	}
}
