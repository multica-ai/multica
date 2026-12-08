package taskfailure

import "testing"

const qoderEmptyCompletionWithUsageMetadata = `qoder session/prompt failed: session/prompt: Empty assistant completion: model ended the turn without answer text or a tool call (reason=no_visible_content, transport=qoder-remote-chat, contentBlockCount=0, reasoningBlockCount=0, textCharacterCount=0, serverRequestId=) (code=500, data={"_meta":{"quota":{"total_credits":"12","credits_by_model":{"ultimate":"3"}}}})`

func TestClassifyIgnoresQuotaUsageMetadata(t *testing.T) {
	if got := Classify(qoderEmptyCompletionWithUsageMetadata); got != ReasonAgentProviderServerError {
		t.Fatalf("Classify(qoder empty completion with usage metadata) = %s, want %s", got, ReasonAgentProviderServerError)
	}
}

func TestClassifyKeepsRealQuotaEvidenceBesideUsageMetadata(t *testing.T) {
	raw := `qoder session/prompt failed: quota exceeded (code=402, data={"_meta":{"quota":{"total_credits":"0"}}})`
	if got := Classify(raw); got != ReasonAgentProviderQuotaLimit {
		t.Fatalf("Classify(real quota plus usage metadata) = %s, want %s", got, ReasonAgentProviderQuotaLimit)
	}
	if got := Classify("quota exceeded for project foo"); got != ReasonAgentProviderQuotaLimit {
		t.Fatalf("Classify(quota exceeded) = %s, want %s", got, ReasonAgentProviderQuotaLimit)
	}
	if got := Classify("Your account has 0 credits remaining"); got != ReasonAgentProviderQuotaLimit {
		t.Fatalf("Classify(credits remaining) = %s, want %s", got, ReasonAgentProviderQuotaLimit)
	}
}

func TestNormalizeDaemonReasonDropsQuotaLabelFromUsageMetadata(t *testing.T) {
	got := NormalizeDaemonReason(ReasonAgentProviderQuotaLimit.String(), qoderEmptyCompletionWithUsageMetadata)
	if got != ReasonAgentProviderServerError {
		t.Fatalf("NormalizeDaemonReason(quota, usage metadata) = %s, want %s", got, ReasonAgentProviderServerError)
	}
	real := `qoder session/prompt failed: quota exceeded (code=402, data={"_meta":{"quota":{"total_credits":"0"}}})`
	if got := NormalizeDaemonReason(ReasonAgentProviderQuotaLimit.String(), real); got != ReasonAgentProviderQuotaLimit {
		t.Fatalf("NormalizeDaemonReason(quota, real quota) = %s, want %s", got, ReasonAgentProviderQuotaLimit)
	}
}
