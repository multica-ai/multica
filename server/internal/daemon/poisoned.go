package daemon

import (
	"strings"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// FailureReason values for tasks whose session is "poisoned" — i.e.
// resuming the same conversation on a follow-up task would deterministically
// reproduce the same failure. Listed here so the server-side query
// GetLastTaskSession can filter them out and the next task starts from
// a fresh agent session instead of inheriting the bad state.
//
// Two flavors:
//   - Output-side: agent "completed" with output that is actually a known
//     fallback marker (gave up mid-thought, emitted a meta message) or the
//     provider's context-window-exhausted notice (GH #6402). Detected
//     via classifyPoisonedOutput.
//   - Error-side: the LLM API itself rejected the request with a 400
//     invalid_request_error (oversized payload, malformed image, etc.).
//     The bad message is already baked into the conversation history, so
//     every resume hits the same 400. Detected via classifyPoisonedError.
//   - Timeout-side: Codex reported semantic inactivity after the session got
//     stuck without agent progress. Resuming that Codex session can replay the
//     same stuck state, while a fresh manual rerun may succeed. Detected via
//     classifyResumeUnsafeTimeout.
//   - Transport-side: a Codex thread/resume response too large to read back.
//     The thread only grows, so every later resume overflows identically.
//     Detected via classifyResumeUnsafeTransport.
//
// MUL-2946: ReasonIterationLimit and ReasonAPIInvalidRequest are aliased
// to the canonical taskfailure values so the daemon and the in-flight
// classifier (used by every other failure path) share a single source
// of truth. agent_fallback_message and codex_semantic_inactivity are
// pre-existing operational reasons not in the canonical 21 — kept as
// string literals here until a follow-up PR migrates them or extends
// the taxonomy.
const (
	FailureReasonIterationLimit          = string(taskfailure.ReasonIterationLimit)
	FailureReasonAgentFallbackMsg        = "agent_fallback_message"
	FailureReasonAPIInvalidRequest       = string(taskfailure.ReasonAPIInvalidRequest)
	FailureReasonCodexSemanticInactivity = "codex_semantic_inactivity"
	FailureReasonCodexResumeOversized    = "codex_resume_oversized"
	FailureReasonOpenCodeClockSkew       = "opencode_clock_skew"
)

func classifyOpenCodeClockSkew(provider, errMsg string) (string, bool) {
	if provider == "opencode" && strings.HasPrefix(errMsg, agent.ErrOpenCodeClockSkew.Error()) {
		return FailureReasonOpenCodeClockSkew, true
	}
	return "", false
}

// poisonedOutputMaxLen caps how long an output can be and still be
// classified as a poisoned fallback. Real fallback messages are short,
// one-sentence affairs; a long output that happens to mention a marker
// is almost certainly a real conclusion (e.g. a code-review reply
// quoting these strings, like the one currently quoting them in
// MUL-1630). The cap intentionally errs on the side of NOT classifying
// — a missed poisoned task gets retried by user action, but a
// false-positive turns a successful task into a failure and a system
// comment.
const poisonedOutputMaxLen = 320

// poisonedMarkers maps the opening words of a known agent fallback terminal
// message to its failure_reason classifier. Match is case-insensitive and
// anchored to the start of the output: the fallback replaces the answer, so
// nothing precedes it, while an answer that quotes a marker has its own words or
// a quotation mark first. The cap above cannot tell a short answer apart.
var poisonedMarkers = []struct {
	Prefix string
	Reason string
}{
	{"i reached the iteration limit", FailureReasonIterationLimit},
	{"put your final update inside the content string", FailureReasonAgentFallbackMsg},
}

// classifyPoisonedOutput reports whether output matches a known agent
// fallback terminal message and, if so, returns the failure_reason that
// should be persisted on the task row. Long outputs are never
// classified: a real fallback is the agent's only utterance for the
// turn, so anything beyond ~one paragraph is treated as a real result
// even if it opens with a marker.
func classifyPoisonedOutput(output string) (string, bool) {
	// GH #6402: the provider's "this session's context window is full" notice,
	// reported as the run's successful answer. Same poisoning shape as the
	// markers below — resuming reproduces it forever, since a session already
	// over the limit cannot compact its way back under — but recognised by the
	// shared classifier so the server's /complete boundary applies the identical
	// rule to daemons too old to carry this check.
	//
	// Note what is NOT a condition here: how many tools the run executed. A
	// context window fills up mid-task far more often than on the first turn, so
	// gating on tools == 0 would miss the common case. The tool count governs
	// only whether a run may be REPLAYED, and nothing here replays anything —
	// agent_error.context_overflow is absent from retryableReasons, so the task
	// fails once, its session is retired, and the next trigger starts fresh.
	if taskfailure.ContextExhaustedCompletion(output) {
		return string(taskfailure.ReasonAgentContextOverflow), true
	}
	trimmed := strings.TrimSpace(output)
	if trimmed == "" || len(trimmed) > poisonedOutputMaxLen {
		return "", false
	}
	lowered := strings.ToLower(trimmed)
	for _, m := range poisonedMarkers {
		if strings.HasPrefix(lowered, m.Prefix) {
			return m.Reason, true
		}
	}
	return "", false
}

// classifyPoisonedError reports whether an agent error message indicates
// the LLM API itself rejected the request body — i.e. the conversation
// history contains content the API will not accept (oversized image,
// malformed base64, prompt-too-long, etc.). The conversation cannot be
// resumed: every retry replays the same body and reproduces the same 400.
// The classifier returns FailureReasonAPIInvalidRequest so GetLastTaskSession
// excludes the task from the (agent_id, issue_id) resume lookup, and the
// next task on the issue starts a fresh session instead of permanently
// inheriting the bad state.
func classifyPoisonedError(errMsg string) (string, bool) {
	errMsg = taskfailure.WithoutCodebuddyProtocolSummary(errMsg)
	if taskfailure.InvalidRequestReason(errMsg) == taskfailure.ReasonAPIInvalidRequest {
		return FailureReasonAPIInvalidRequest, true
	}
	return "", false
}

// classifyResumeUnsafeTransport reports whether a transport-level failure means
// the recorded session must not be resumed again.
//
// The one case today is a Codex thread/resume whose response overflowed our
// stdout line buffer. That session is not merely unlucky, it is finished: codex
// serializes the whole thread into that one response and its rollout file only
// ever grows, so every future resume of the same thread reproduces the same
// overflow. Leaving it as the (agent, issue) resume pointer is what turned this
// into a permanent stall (MUL-5722).
//
// This is the backstop for the in-turn recovery, not a replacement for it. The
// codex backend reports the same failure as Result.ResumeRejected, which lets
// the daemon retry the CURRENT turn on a fresh session (see
// shouldRetryWithFreshSession) — the outcome users actually want. But that
// retry is gated on tools == 0 and can itself fail, and either way the task
// lands here with the oversized thread still recorded. Classifying it keeps the
// NEXT task off that thread even when the current one could not be saved.
//
// Provider-specific on purpose, exactly like classifyResumeUnsafeTimeout below:
// no other backend replays its entire history through a single line, so for
// them an oversized line is a one-off event and the session is still good.
func classifyResumeUnsafeTransport(provider, errMsg string) (string, bool) {
	if strings.ToLower(strings.TrimSpace(provider)) != "codex" {
		return "", false
	}
	if agent.CodexResumeOverflowError(errMsg) {
		return FailureReasonCodexResumeOversized, true
	}
	return "", false
}

// classifyResumeUnsafeTimeout reports whether a timeout means the recorded
// session should not be resumed. Keep this intentionally provider-specific:
// ordinary daemon/backend timeouts are infrastructure-shaped and should keep
// the resume pointer so retries can continue the in-flight conversation.
func classifyResumeUnsafeTimeout(provider, errMsg string) (string, bool) {
	if strings.ToLower(strings.TrimSpace(provider)) != "codex" || errMsg == "" {
		return "", false
	}
	lowered := strings.ToLower(errMsg)
	if strings.Contains(lowered, strings.ToLower(agent.CodexSemanticInactivityMarker)) ||
		strings.Contains(lowered, strings.ToLower(agent.CodexFirstTurnNoProgressMarker)) {
		return FailureReasonCodexSemanticInactivity, true
	}
	return "", false
}
