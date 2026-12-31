package taskfailure

import (
	"strings"
	"testing"
)

// Bun's fetch reports a TLS handshake that fails, or a socket the peer drops,
// as "<code>: <fixed sentence>". OpenCode runs on Bun and does not retry either
// one itself (its retryable connection codes leave out EPROTO), so the session
// dies with the bare text as its error event.
var bunFetchTransportSamples = []struct {
	name string
	in   string
}{
	{"opencode EPROTO", "EPROTO: The TLS handshake failed. Does the server speak TLS on this port?"},
	{"opencode ECONNRESET", "ECONNRESET: The socket connection was closed unexpectedly. For more information, pass `verbose: true` in the second argument to fetch()"},
	{"with exit wrapper", "EPROTO: The TLS handshake failed. Does the server speak TLS on this port?; opencode exited with error: exit status 1"},
}

func TestClassifyBunFetchTransportFailuresAsProviderNetwork(t *testing.T) {
	t.Parallel()
	for _, tc := range bunFetchTransportSamples {
		for _, in := range []string{tc.in, strings.ToUpper(tc.in)} {
			if got := Classify(in); got != ReasonAgentProviderNetwork {
				t.Errorf("%s: Classify(%q) = %s, want %s", tc.name, in, got, ReasonAgentProviderNetwork)
			}
		}
	}
}

// Provider evidence classified by an earlier rule still wins.
func TestClassifyBunFetchTransportKeepsSpecificReason(t *testing.T) {
	t.Parallel()
	in := "API Error: 401 unauthorized; EPROTO: The TLS handshake failed. Does the server speak TLS on this port?"
	if got := Classify(in); got != ReasonAgentProviderAuthOrAccess {
		t.Errorf("Classify(%q) = %s, want %s", in, got, ReasonAgentProviderAuthOrAccess)
	}
}

// An installed daemon predating the witness files these under the catchall,
// which is off the retry allowlist; the server upgrades them.
func TestNormalizeDaemonReasonUpgradesBunFetchTransportFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range bunFetchTransportSamples {
		for _, legacy := range []string{string(ReasonAgentUnknown), string(ReasonAgentProcessFailure), "agent_error"} {
			if got := NormalizeDaemonReason(legacy, tc.in); got != ReasonAgentProviderNetwork {
				t.Errorf("%s: NormalizeDaemonReason(%q) = %s, want %s", tc.name, legacy, got, ReasonAgentProviderNetwork)
			}
		}
	}
}

// A legacy preparation failure whose setup-CLI stderr carries the sentence
// died before any agent ran, so it stays environment_prepare_failed.
func TestNormalizeDaemonReasonKeepsEnvironmentPrepareOverBunFetchTransport(t *testing.T) {
	t.Parallel()
	for _, prefix := range legacyEnvironmentPrepareWitnesses {
		in := prefix + " openclaw config: exit status 1: ECONNRESET: The socket connection was closed unexpectedly."
		for _, legacy := range []string{string(ReasonAgentUnknown), string(ReasonAgentProcessFailure), "agent_error"} {
			if got := NormalizeDaemonReason(legacy, in); got != ReasonEnvironmentPrepareFailed {
				t.Errorf("NormalizeDaemonReason(%q, %q) = %s, want %s", legacy, in, got, ReasonEnvironmentPrepareFailed)
			}
		}
	}
}
