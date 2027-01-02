package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

// isACPResumeRejected reports whether an error returned by session/resume or
// session/load means the runtime refused the session id we asked it to restore.
//
// It is deliberately wider than isACPSessionNotFound, and deliberately scoped
// to that one RPC. session/resume and session/load have exactly one job — turn
// a recorded id into a live session — so a rejection there is about the id
// itself far more often than at set_model or prompt time, where the same words
// could be about the model, the provider or the network. Calling this outside
// the resume boundary would lose that context and start discarding healthy
// conversation pointers.
//
// It stays positive evidence, not exclusion. Treating EVERY resume error as a
// rejection is the tempting alternative and it is wrong: session/resume carries
// mcpServers, so an unreachable MCP server fails it, and so do a runtime
// handshake crash, an expired provider credential and a missing cwd. None of
// those is cured by starting over, and shouldRetryWithFreshSession's contract
// is that a false answer means "checked, and this was not a rejection". What
// this widens is the vocabulary, not the burden of proof: instead of three
// literal phrases it accepts any wording that names a session-shaped noun and
// says, right next to it, that the thing is unusable. That is what GH #8116
// slipped through — qodercli answers "Invalid session identifier <id>", which
// no literal in the original set matched, so a conversation pinned to a dead
// id retried it forever.
func isACPResumeRejected(err error) bool {
	var rpcErr *acpRPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	// No isACPSessionErrorCode gate here, unlike isACPSessionNotFound, and that
	// is a deliberate narrowing of what this fix depends on. The reported
	// qodercli frame is invalid_params (-32602) — inside the accepted set — but
	// that rests on the reporter's capture rather than anything we can
	// re-derive: a qodercli without a login answers session/resume with an auth
	// error long before it ever looks the id up, so the rejection path is
	// unreachable locally. Gating on the code would make the whole fix miss its
	// own bug if a runtime picks a code outside the set, and the code buys
	// nothing at this boundary anyway: a runtime that states the session is
	// unusable has said so whatever number it attaches. The wording carries the
	// decision — which is what isACPSessionNotFound's own doc already concedes
	// about the generic -32000 and -32603.
	//
	// Message and Data only. acpRPCError.Method holds "session/resume", whose
	// own "session" would otherwise satisfy the noun half of every error this
	// RPC can produce and quietly turn the predicate into the exclusion rule
	// the doc above rejects.
	text := strings.ToLower(rpcErr.Message + " " + rpcErr.Data)
	// A `data` that arrived as a JSON object is in the match text only in its
	// encoded form, and the encoding is exactly what hides Cursor's rejection:
	// {"message":"Session \"<id>\" not found"} carries the id
	// inside escaped quotes, so the literal phrases break mid-sentence and the
	// adjacency window cannot step over a backslash. Append the decoded values
	// of the object's string fields — the sentence the runtime actually
	// wrote — and let the same wording checks decide on them. The raw text
	// stays first: shapes the extractor does not understand (nested objects,
	// non-string fields) keep their current behaviour, and this widens only
	// the reading of what arrived, never the burden of proof.
	if spoken := acpRPCDataObjectStrings(rpcErr.Data); spoken != "" {
		text += " " + strings.ToLower(spoken)
	}
	// Delete request-shaped complaints before matching rather than returning
	// false on sight of one. A message can carry both — "invalid session
	// request: session not found" — and vetoing the whole string would throw
	// away a real rejection sitting next to a complaint about our own call.
	//
	// This runs BEFORE both wording checks, which is why the isACPSessionNotFound
	// literals are consulted through acpSessionNotFoundWording rather than by
	// calling the helper on the raw error: "unknown session" is one of those
	// literals, so "unknown session capability requested" would otherwise be
	// answered true before the scrub ever ran.
	text = acpSessionRequestComplaintRe.ReplaceAllString(text, " ")
	return acpSessionNotFoundWording(text) || acpSessionUnusableRe.MatchString(text)
}

// isHermesResumeNotFound reports whether Hermes' gateway-backed ACP adapter
// (v0.22+) refused session/resume because its gateway does not know the
// session. It says so only as data={"details":"not_found"} under a bare -32603
// "Internal error" (GH #10071), so no wording check can see it.
//
// The scope is the safety argument, so all of it is checked here:
//
//   - Hermes only. The token is Hermes' own vocabulary and does not name a
//     session; from another runtime it could be about a model or a file.
//   - session/resume only. No prompt has been sent yet, so starting over cannot
//     repeat work. At session/prompt the same token does not prove that: the
//     adapter re-attaches after an event-stream gap and hands a refusal to the
//     waiting prompt, whose turn the gateway may already have accepted.
//   - An exact match on the parsed field. The same envelope carries codes that
//     are not about the id: {"details":"not_ready"} is a gateway still starting
//     (GH #9272), and retiring a pointer over that forks a healthy conversation.
func isHermesResumeNotFound(backend, rpc string, err error) bool {
	if backend != "hermes" || rpc != "session/resume" {
		return false
	}
	var rpcErr *acpRPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32603 {
		return false
	}
	var payload struct {
		Details string `json:"details"`
	}
	return json.Unmarshal([]byte(rpcErr.Data), &payload) == nil && payload.Details == "not_found"
}

// acpSessionUnusableRe matches a runtime saying the session id itself is no
// good. Two shapes, because that is how the wordings actually read:
//
//	Invalid session identifier "27d8031c-…"      (qodercli — verdict, then noun)
//	unknown session <id>                         (Reasonix — verdict, then noun)
//	Session not found                            (Hermes — noun, then verdict)
//	session ses_abc does not exist               (noun, id, then verdict)
//	No session found with id ses_abc             (Kiro — the "no <noun> found" shape)
//
// The verdict-first form demands the noun IMMEDIATELY after the verdict, and the
// noun-first form allows only an "id"/"identifier" word and one id-shaped token
// in between. That tightness is the whole safety argument, and a looser window
// is not a detail: the natural English for errors this RPC really does produce
// puts the same two halves a few words apart while meaning something entirely
// different — "unknown error while loading session", "invalid token for session
// abc", "invalid credentials for this session", "cwd does not exist for session
// abc". Those are auth and infrastructure failures, which Result.ResumeRejected
// is explicitly documented never to flag, and matching one does not merely waste
// a retry: it retires a live conversation's pointer and forks it irreversibly.
// TestIsACPResumeRejected pins every one of them as a negative.
//
// The "no <noun> found" alternative is deliberately spelled out here even
// though isACPSessionNotFound already matches that literal: that helper keeps
// its error-code gate, so relying on it for this shape would quietly reinstate
// the code dependency this predicate exists without. Kiro's real frame is
// -32603 and would pass the gate anyway; the point is that the wording alone
// decides, for every shape and not just the ones in the regex.
var acpSessionUnusableRe = regexp.MustCompile(
	`(no such|unknown|invalid|expired|unrecogni[sz]ed|nonexistent|missing)\s+(session|conversation|thread)` +
		`|no\s+(session|conversation|thread)\s+found` +
		`|(session|conversation|thread)(\s+(id|identifier))?(\s+"?[\w-]+"?)?\s+(is\s+)?(not found|does not exist|doesn't exist|no longer exists|expired|invalid|unknown|unrecogni[sz]ed)`)

// acpSessionRequestComplaintRe matches the one verdict-first shape that is NOT
// about the recorded session: a generic noun after it turns the phrase into a
// complaint about the call we just made. "Invalid session parameters: cwd must
// be absolute", "invalid session request" and "unknown session capability
// requested" all say our request was malformed, not that the transcript is
// gone — and a fresh session would fail identically, after the pointer had
// already been retired. Reaching one of these needs a client-side bug first,
// which is why it is a stop-list rather than a redesign.
var acpSessionRequestComplaintRe = regexp.MustCompile(
	`(no such|unknown|invalid|expired|unrecogni[sz]ed|nonexistent|missing)\s+(session|conversation|thread)\s+(params?|parameters?|request|requests|config|configuration|option|options|capability|capabilities|mode|setup)`)

// acpRPCDataObjectStrings renders a JSON-RPC error `data` that arrived as a
// JSON object as the values of its top-level string fields, joined with
// spaces. Runtimes shape that object differently — Cursor wraps the provider
// message in {"message": ...}, kimi-cli in {"session_id": ...} — and the JSON
// encoding of an embedded id breaks the wording match on the raw form:
// `Session \"<id>\" not found` puts a backslash where every literal and the
// adjacency window expect a quote or whitespace. Extracting the values hands
// the matcher the sentence the runtime actually wrote, decoded. Anything that
// is not a flat JSON object — a plain string (already verbatim in the match
// text), a nested structure, a non-object JSON value — returns "", and the
// caller keeps matching on the raw text alone.
func acpRPCDataObjectStrings(data string) string {
	if !strings.HasPrefix(data, "{") {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal([]byte(data), &obj) != nil {
		return ""
	}
	values := make([]string, 0, len(obj))
	for _, v := range obj {
		if s, ok := v.(string); ok && s != "" {
			values = append(values, s)
		}
	}
	return strings.Join(values, " ")
}

// setupFailureWithholdsSessionID reports whether a run that failed during setup
// — after session/new, before session/prompt — must report an empty SessionID
// instead of the id it just created.
//
// True exactly when the session is fresh. Such a session has no transcript
// behind it: no prompt was ever sent, so there is no conversation to continue
// and withholding the id costs one extra session/new next turn. Publishing it
// bets that every ACP runtime persists a never-prompted session, and qodercli
// does not — it exits without writing one, leaving the daemon pinned to an id
// that does not exist and every later message in that chat failing to resume it
// forever (GH #8116).
//
// A RESUMED session is the opposite case and keeps today's behaviour: its
// transcript predates this run, so the id stays unless the runtime actively
// rejected it.
func setupFailureWithholdsSessionID(opts ExecOptions) bool {
	return opts.ResumeSessionID == ""
}

// classifyACPResumeFailure turns an error from session/resume or session/load
// into this turn's terminal status, message and resume-rejection flag. Every
// ACP backend that resumes shares it so the six that used to return a bare
// failed Result cannot drift apart from each other again.
//
// Cancellation and timeout are checked FIRST, and that ordering is deliberate.
// A user who cancels mid-resume, or a turn that runs out of budget, must never
// be reported as a rejected session: ResumeRejected licenses the daemon to
// abandon the recorded conversation and re-run the whole task from a fresh one,
// which is the opposite of what a cancel asked for. When a real rejection and a
// cancel race, reading it as a cancel is the recoverable mistake — the pointer
// survives, and the next turn resumes, gets the same rejection with no cancel
// in flight, and self-heals then.
func classifyACPResumeFailure(runCtx context.Context, backend, rpc string, err error, timeout time.Duration, logger *slog.Logger) (status, errText string, rejected bool) {
	switch runCtx.Err() {
	case context.DeadlineExceeded:
		if timeout > 0 {
			return "timeout", fmt.Sprintf("%s timed out after %s during %s", backend, timeout, rpc), false
		}
		return "timeout", fmt.Sprintf("%s timed out during %s", backend, rpc), false
	case context.Canceled:
		return "aborted", "execution cancelled", false
	}
	errText = fmt.Sprintf("%s %s failed: %v", backend, rpc, err)
	if !isACPResumeRejected(err) && !isHermesResumeNotFound(backend, rpc, err) {
		return "failed", errText, false
	}
	if logger != nil {
		logger.Warn("resumed session rejected by the runtime; the daemon will retry from a fresh session",
			"backend", backend,
			"rpc", rpc,
			"error", err,
		)
	}
	return "failed", errText, true
}

// acpTurnPromptWithFallback selects the prompt text for an ACP turn. When the
// daemon expected a resumed session (opts.ResumeExpected) and the session did
// not land on the requested conversation (silent session rebind on
// session/load or session/resume, or an in-process fresh fallback), it swaps
// in opts.FreshFallbackPrompt (restoring full identity/git/apps baselines
// omitted by the session context ledger) and prepends
// opts.ResumeContinuityNotice if non-empty.
func acpTurnPromptWithFallback(prompt string, opts ExecOptions, resumeLanded bool) string {
	if !opts.ResumeExpected || resumeLanded {
		return prompt
	}
	base := prompt
	if opts.FreshFallbackPrompt != nil {
		if fallback, _ := opts.FreshFallbackPrompt(); fallback != "" {
			base = fallback
		}
	}
	if opts.ResumeContinuityNotice != "" {
		return opts.ResumeContinuityNotice + base
	}
	return base
}
