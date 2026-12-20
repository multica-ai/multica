package taskfailure

import (
	"fmt"
	"testing"
)

const malformedToolCall = `MALFORMED_RESPONSE: Tool call "bash": Expected ',' or '}' after property value in JSON`

func TestJSONErrorPositionsAreNotHTTPStatus(t *testing.T) {
	t.Parallel()
	for _, code := range []int{401, 402, 403, 429, 500, 529, 599} {
		for _, location := range []string{
			fmt.Sprintf(" at position %d", code),
			fmt.Sprintf(" at position %d (line 1 column %d)", code, code+1),
			fmt.Sprintf(" at position 1234 (line %d column 2)", code),
			fmt.Sprintf(" at position 1234 (line 2 column %d)", code),
		} {
			raw := malformedToolCall + location
			if got := Classify(raw); got != ReasonAgentUnknown {
				t.Errorf("Classify(%q) = %s, want %s", raw, got, ReasonAgentUnknown)
			}
		}
	}
}

func TestJSONErrorPositionsPreserveOtherEvidence(t *testing.T) {
	t.Parallel()
	const raw = malformedToolCall + " at position 429 (line 1 column 430)"
	const authPosition = "SyntaxError: Unexpected token in JSON at position 401 (line 1 column 402)"
	for _, tc := range []struct {
		text string
		want Reason
	}{
		{"exit status 1: " + raw, ReasonAgentProcessFailure},
		{"HTTP 401: " + raw, ReasonAgentProviderAuthOrAccess},
		{"stream disconnected before completion: " + raw, ReasonAgentProviderNetwork},
		{authPosition + "; HTTP 402", ReasonAgentProviderQuotaLimit},
		{"HTTP 429: " + authPosition, ReasonAgentProviderCapacityOrRateLimit},
		{raw + "\nHTTP 503", ReasonAgentProviderServerError},
		{"HTTP 529: " + authPosition, ReasonAgentProviderCapacityOrRateLimit},
		{"HTTP 403: usage limit; " + raw, ReasonAgentProviderQuotaLimit},
	} {
		if got := Classify(tc.text); got != tc.want {
			t.Errorf("Classify(%q) = %s, want %s", tc.text, got, tc.want)
		}
	}
}

func TestNormalizeDaemonReasonJSONErrorPositions(t *testing.T) {
	t.Parallel()
	const raw = malformedToolCall + " at position 403 (line 1 column 404)"
	if got := NormalizeDaemonReason(ReasonAgentUnknown.String(), raw+"; usage limit"); got != ReasonAgentUnknown {
		t.Errorf("normalized from a position alone: %s", got)
	}
	if got := NormalizeDaemonReason(ReasonAgentUnknown.String(), raw+"; HTTP 403: usage limit"); got != ReasonAgentProviderQuotaLimit {
		t.Errorf("lost real quota evidence: %s", got)
	}
}

func TestNormalizeDaemonReasonLegacyJSONPositions(t *testing.T) {
	t.Parallel()
	const raw = malformedToolCall + " at position 429 (line 1 column 430)"
	for _, tc := range []struct {
		legacy Reason
		text   string
		want   Reason
	}{
		{ReasonAgentProviderCapacityOrRateLimit, raw, ReasonAgentUnknown},
		{ReasonAgentProviderAuthOrAccess, malformedToolCall + " at position 400 (line 1 column 401)", ReasonAgentUnknown},
		{ReasonAgentProviderQuotaLimit, "exit status 1: " + malformedToolCall + " at position 402", ReasonAgentProcessFailure},
		{ReasonAgentProviderServerError, malformedToolCall + " at position 500", ReasonAgentUnknown},
		{ReasonAgentProviderCapacityOrRateLimit, raw + "\nHTTP 503", ReasonAgentProviderServerError},
		{ReasonAgentProviderCapacityOrRateLimit, "HTTP 429: " + raw, ReasonAgentProviderCapacityOrRateLimit},
		{ReasonAgentProviderCapacityOrRateLimit, "stream disconnected before completion: " + raw, ReasonAgentProviderNetwork},
		{ReasonAgentProviderAuthOrAccess, raw, ReasonAgentProviderAuthOrAccess},
		{ReasonAgentProviderCapacityOrRateLimit, malformedToolCall + " at position 123", ReasonAgentProviderCapacityOrRateLimit},
		{ReasonAgentProviderNetwork, raw, ReasonAgentProviderNetwork},
	} {
		if got := NormalizeDaemonReason(tc.legacy.String(), tc.text); got != tc.want {
			t.Errorf("NormalizeDaemonReason(%s, %q) = %s, want %s", tc.legacy, tc.text, got, tc.want)
		}
	}
}
