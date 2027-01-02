package taskfailure

import "testing"

func TestClassifyProviderContentFilter(t *testing.T) {
	t.Parallel()
	want := ReasonAgentProviderContentFilter
	for _, message := range []string{
		"This content was flagged for possible cybersecurity risk. Try rephrasing your request.",
		"codex exited with error: exit status 1; THIS CONTENT WAS FLAGGED FOR POSSIBLE CYBERSECURITY RISK.",
		// GH #11978, verbatim from Codex on Azure OpenAI.
		"stream disconnected before completion: Incomplete response returned, reason: content_filter",
		"codex exited with error: exit status 1; Incomplete response returned, reason: CONTENT_FILTER",
		`API Error: 400 {"error":{"code":"content_filter","message":"The provider blocked the request"}}`,
		`{"status":"incomplete","incomplete_details":{"reason":"content_filter"}}`,
		`{"finish_reason": "content_filter"}`,
		"reason = 'content_filter'",
		"stream disconnected before completion (reason: content_filter)",
		`{"message":"Incomplete response returned, reason: content_filter"}`,
		`API Error: 403 {"error":{"code":"content_filter"}}`,
		`{"code":"content_filter","message":"token limit diagnostics"}`,
	} {
		t.Run(message, func(t *testing.T) {
			if got := NormalizeDaemonReason(ReasonAgentProviderNetwork.String(), message); got != want {
				t.Errorf("legacy network label normalized to %q, want %q", got, want)
			}
			if got := Classify(message); got != want {
				t.Errorf("Classify(%q) = %q, want %q", message, got, want)
			}
		})
	}
	for _, message := range []string{
		"stream disconnected before completion",
		"stream disconnected before completion: Incomplete response returned, reason: max_output_tokens",
		"exit status 1: test failed in content_filter.go",
		"tool output: This content was flagged for possible cybersecurity risk.",
		"cybersecurity risk assessment failed",
		"read /tmp/content_filter/config.json: no such file",
		"failed to read content filter settings",
		"content_filter",
		"reason: content_filter_disabled",
		"reason: content_filter.go",
		"error_code: content_filter",
		"code='content_filter service unavailable'",
	} {
		t.Run("negative/"+message, func(t *testing.T) {
			if got := NormalizeDaemonReason(ReasonAgentProviderNetwork.String(), message); got != ReasonAgentProviderNetwork {
				t.Errorf("legacy network label normalized to %q", got)
			}
			if got := Classify(message); got == want {
				t.Errorf("Classify(%q) should not classify an unrelated token as content filtering", message)
			}
		})
	}
}

func TestCodexContentFilterLegacyReasons(t *testing.T) {
	t.Parallel()
	const message = "codex exited with error: exit status 1; This content was flagged for possible cybersecurity risk."
	for _, reason := range []Reason{ReasonAgentProcessFailure, ReasonAgentUnknown, Reason("agent_error")} {
		if got := NormalizeDaemonReason(reason.String(), message); got != ReasonAgentProviderContentFilter {
			t.Errorf("NormalizeDaemonReason(%q) = %q", reason, got)
		}
	}
	if got := NormalizeDaemonReason(ReasonTimeout.String(), message); got != ReasonTimeout {
		t.Errorf("specific reason changed to %q", got)
	}
}

func TestNormalizeLegacyContentFilterReason(t *testing.T) {
	t.Parallel()
	const message = "stream disconnected before completion: Incomplete response returned, reason: content_filter"
	want := ReasonAgentProviderContentFilter
	for _, reason := range []Reason{ReasonAgentProviderNetwork, ReasonAgentProcessFailure, ReasonAgentUnknown, Reason("agent_error")} {
		if got := NormalizeDaemonReason(reason.String(), message); got != want {
			t.Errorf("NormalizeDaemonReason(%q) = %q, want %q", reason, got, want)
		}
	}
	for _, reason := range []Reason{ReasonTimeout, ReasonRuntimeOffline, ReasonAgentTimeout, ReasonAgentProviderAuthOrAccess,
		ReasonAgentProviderQuotaLimit, ReasonAgentProviderCapacityOrRateLimit, ReasonAgentProviderServerError, ReasonAgentContextOverflow} {
		if got := NormalizeDaemonReason(reason.String(), message); got != reason {
			t.Errorf("NormalizeDaemonReason(%q) overwrote a more specific reason with %q", reason, got)
		}
	}
	const longerValue = `stream disconnected before completion: {"reason":"content_filter service unavailable"}`
	if got := Classify(longerValue); got != ReasonAgentProviderServerError {
		t.Errorf("service unavailable with a longer quoted value classified as %q", got)
	}
	if got := Classify(`stream disconnected before completion: {"reason":"content_filter configuration"}`); got != ReasonAgentProviderNetwork {
		t.Errorf("network disconnect with a longer quoted value classified as %q", got)
	}
	if got := NormalizeDaemonReason(ReasonAgentProviderNetwork.String(), longerValue); got != ReasonAgentProviderNetwork {
		t.Errorf("legacy network disconnect with a longer quoted value normalized to %q", got)
	}
	if got := NormalizeDaemonReason(ReasonAgentProviderNetwork.String(), "stream disconnected before completion"); got != ReasonAgentProviderNetwork {
		t.Errorf("real network failure changed to %q", got)
	}
}

// Only a refusal with a known cause is a content filter (GH #13909). Daemons
// that predate the rule report these texts as unknown, so the server must
// relabel the known ones and leave the rest alone.
func TestAgentRefusalContentFilter(t *testing.T) {
	t.Parallel()
	for message, want := range map[string]Reason{
		"opencode stopped: the provider refused the request":                                 ReasonAgentProviderContentFilter,
		"kimi turn failed: [provider.filtered] Provider safety policy blocked the response.": ReasonAgentProviderContentFilter,
		"kimi stopped: the provider refused the request":                                     ReasonAgentUnknown,
		"grok stopped: the provider refused the request":                                     ReasonAgentUnknown,
		"opencode stopped: the model hit its output length limit":                            ReasonAgentUnknown,
		"tool output: opencode stopped: the provider refused the request":                    ReasonAgentUnknown,
	} {
		if got := Classify(message); got != want {
			t.Errorf("Classify(%q) = %q, want %q", message, got, want)
		}
		if got := NormalizeDaemonReason(ReasonAgentUnknown.String(), message); got != want {
			t.Errorf("legacy unknown label for %q normalized to %q, want %q", message, got, want)
		}
	}
}
