package substratebridge

import (
	"errors"
	"strings"
)

// Failure classification: bridge-side failures map onto Multica's
// canonical failure reasons (pkg/taskfailure/failure.go) so the platform's
// retry semantics apply unchanged.
//
// The mapping below is exhaustive over the bridge's failure sites:
//
//	bridge failure                                      → reason
//	-------------------------------------------------  ------------------
//	template compile rejected (reserved name, size)      agent_error.config_invalid
//	ate template/actor create failed (permanent)         agent_error.substrate_create
//	ate actor create failed (transient plane)            runtime_offline
//	ResumeActor timeout / probe never healthy            runtime_offline
//	actor CRASHED during run                             runtime_offline (retryable:
//	                                                       fresh session retry path)
//	WS dial failed (actor never came up)                 runtime_offline
//	hello challenge MAC mismatch                        agent_error.protocol_violation
//	handshake identity mismatch                          agent_error.protocol_violation
//	initialize protocolVersion mismatch (W4)             agent_error.protocol_violation
//	stored revision does not match the render (W5)       agent_error.config_invalid
//	dial without a provisioned credential (S1)           agent_error.config_invalid
//	ACP initialize/session/prompt RPC error              ClassifyReason
//	                                                     (pkg/agent: provider_error /
//	                                                     provider_network / context_overflow…)
//	session/load resume rejected                         agent_error.session_resume_failed
//	daemon API 5xx/network while reporting               runtime_offline (retryable)
//	egress policy invalid (W2)                           agent_error.config_invalid
//	run exceeded RunTimeout                              timeout
//
// Multica's server (internal/service/task.go, retryableReasons) treats
// runtime_offline, runtime_recovery, timeout, codex_semantic_inactivity,
// agent_error.provider_network and skill_bundle_unavailable as retryable;
// everything else surfaces to the user without a retry. agent_error.
// context_overflow is deliberately NOT retryable (MUL-5378): the bridge
// maps ACP context-overflow errors there verbatim rather than glossing
// them into a retryable class.
const (
	reasonRuntimeOffline  = "runtime_offline"
	reasonTimeout         = "timeout"
	reasonConfigInvalid   = "agent_error.config_invalid"
	reasonProtocol        = "agent_error.protocol_violation"
	reasonSubstrateCreate = "agent_error.substrate_create"
	reasonSessionResume   = "agent_error.session_resume_failed"
)

// classifiedFailure is the bridge's decision about how to report a run
// failure to the daemon.
type classifiedFailure struct {
	Reason  string // canonical Multica failure reason
	Message string // human-readable detail for the issue surface
}

// classifyRunFailure maps a bridge failure to a canonical reason.
func classifyRunFailure(err error) classifiedFailure {
	if err == nil {
		return classifiedFailure{}
	}

	// W7: typed checks run before any substring fallback, so (a) the run
	// deadline maps to the documented timeout class — a prompt context
	// error is wrapped in errDeadlineExceeded by run.go, and (b) provider
	// error messages that merely contain the words "deadline exceeded"
	// or "timeout" cannot hijack the retryable classification.
	if errors.Is(err, errDeadlineExceeded) {
		return classifiedFailure{Reason: reasonTimeout, Message: err.Error()}
	}
	// Transport-level failures are typed: socket death and dial failures
	// are retryable runtime_offline; identity mismatches and oversized
	// frames are protocol-class failures (non-retryable).
	if errors.Is(err, errTransportClosed) {
		return classifiedFailure{Reason: reasonRuntimeOffline, Message: err.Error()}
	}
	if errors.Is(err, errIdentityMismatch) || errors.Is(err, errFrameTooLarge) || errors.Is(err, errProtocolMismatch) {
		return classifiedFailure{Reason: reasonProtocol, Message: err.Error()}
	}
	if transportRetryable(err) {
		return classifiedFailure{Reason: reasonRuntimeOffline, Message: err.Error()}
	}
	// Typed ACP errors pass through the daemon's own classification
	// vocabulary (pkg/agent ClassifyReason) via the agent_error namespace.
	var rpcErr *acpRPCError
	if errors.As(err, &rpcErr) {
		msg := rpcErr.Message
		switch {
		case strings.Contains(strings.ToLower(msg), "context") && strings.Contains(strings.ToLower(msg), "overflow"):
			return classifiedFailure{Reason: "agent_error.context_overflow", Message: msg}
		case strings.Contains(strings.ToLower(msg), "rate limit") || strings.Contains(strings.ToLower(msg), "429"):
			return classifiedFailure{Reason: "agent_error.provider_rate_limit", Message: msg}
		case isResumeRejected(err):
			return classifiedFailure{Reason: reasonSessionResume, Message: msg}
		default:
			return classifiedFailure{Reason: "agent_error.provider_error", Message: msg}
		}
	}
	// Substrate-plane resource errors.
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrAlreadyExists) || errors.Is(err, ErrFailedPrecond) {
		return classifiedFailure{Reason: reasonSubstrateCreate, Message: err.Error()}
	}
	// Validation failures from the compiler, including the W5
	// verify-on-reuse mismatch (a stored revision that does not match the
	// rendered config fails closed as config_invalid) and the S1 dial-time
	// backstop (a dial without a provisioned credential must not retry:
	// the credential cannot appear mid-run).
	if errors.Is(err, ErrReservedEnvName) || errors.Is(err, ErrEnvTooLarge) || errors.Is(err, ErrEgressInvalid) || errors.Is(err, ErrRevisionMismatch) || errors.Is(err, errDialCredentialMissing) || errors.Is(err, ErrDialCredConfig) {
		return classifiedFailure{Reason: reasonConfigInvalid, Message: err.Error()}
	}
	// Substring fallbacks last (W7): transient substrate-plane and
	// daemon-API availability problems that carry no typed sentinel.
	if isRetryableAteError(err) || daemonRetryable(err) {
		return classifiedFailure{Reason: reasonRuntimeOffline, Message: err.Error()}
	}
	// Default: the run failed in a way the retry semantics treat as
	// permanent (the user sees the failure; no retry).
	return classifiedFailure{Reason: "agent_error.internal_error", Message: err.Error()}
}

// errDeadlineExceeded marks a run/prompt timeout. Built by run.go.
var errDeadlineExceeded = errors.New("run deadline exceeded")

// errCancelled marks a run that ended because the daemon cancelled the
// task. It never reaches the daemon's fail path: the task is already
// terminal, so the bridge only acknowledges and moves on.
var errCancelled = errors.New("run cancelled by daemon")
