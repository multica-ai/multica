// Package dispatch holds the canonical, cross-layer vocabulary for execution
// admission outcomes (MUL-4525). It is a leaf package (no internal deps) so both
// the service layer — which MAKES the admission/skip decision and therefore owns
// the reason at its source — and the handler layer — which serializes it to the
// wire — share one enum and can never drift.
//
// A ReasonCode is decided at the branch that blocks/skips a run and carried
// through to the response verbatim; it is never reverse-engineered from a
// human-readable failure string. Codes are stable, localizable by clients, and
// enumeration-safe: a code never reveals whether a private agent exists, its
// name, or its owner.
package dispatch

// ReasonCode is a stable, client-localizable admission/dispatch reason.
type ReasonCode string

const (
	// ReasonQueued / ReasonCoalesced / ReasonDeferred are the success-path codes.
	ReasonQueued    ReasonCode = "queued"
	ReasonCoalesced ReasonCode = "coalesced"
	ReasonDeferred  ReasonCode = "deferred"
	// ReasonRunSuppressed: an issue write would have started a run, and the
	// caller's suppress_run (the CLI's --no-start) held it back. Kept apart from
	// deferred, which backlog parking also reports, so a client can tell a run
	// the caller declined from one that was never on the table.
	ReasonRunSuppressed ReasonCode = "run_suppressed"
	// ReasonSteered: the comment went into the target's running turn.
	ReasonSteered ReasonCode = "steered"

	// ReasonInvocationNotAllowed: the acting principal may not trigger this
	// target under the invocation-permission model. Deliberately generic — it
	// does not distinguish "target is private" from "target does not exist".
	ReasonInvocationNotAllowed ReasonCode = "invocation_not_allowed"
	// ReasonTargetUnavailable: the target cannot run (archived agent, deleted /
	// archived squad, unresolvable leader, or no assignee).
	ReasonTargetUnavailable ReasonCode = "target_unavailable"
	// ReasonRuntimeOffline: the target is permitted and bound to a runtime, but
	// that runtime is not online at dispatch time. The task is not lost — the
	// user's fix is to bring the machine back, and queued work waits for it.
	ReasonRuntimeOffline ReasonCode = "runtime_offline"
	// ReasonRuntimeUnusable: the target is bound to a runtime whose machine is
	// reachable, but whose agent CLI cannot be executed there — the npm
	// placeholder stub left behind when a package's postinstall was blocked is
	// the case in the field (MUL-6164). Distinct from runtime_offline for the
	// same reason agent_runtime_required is: waiting changes nothing here. The
	// machine is already on, and the fix is a command the user runs on it, which
	// the daemon reports with this verdict so clients can show it.
	ReasonRuntimeUnusable ReasonCode = "runtime_unusable"
	// ReasonRuntimeAccessDenied: the target is permitted, but its agent owner
	// cannot execute it on the private runtime selected for the task. This is
	// distinct from invocation_not_allowed: the caller may invoke the agent,
	// while the runtime/agent ownership binding still prevents execution.
	ReasonRuntimeAccessDenied ReasonCode = "runtime_access_denied"
	// ReasonRuntimeProfileMissing: the target is bound to a reachable runtime
	// whose agent CLI runs fine, but a runtime profile that CLI needs in order
	// to speak Multica's protocol is not installed on that machine — DeepSeek
	// Harness, whose `multica` profile supplies the `--stdio` protocol, is the
	// case in the field. Blocked for the same reason as runtime_unusable
	// (MUL-6164): the machine is already on and waiting changes nothing. Kept
	// APART from runtime_unusable because the repair is different in kind — the
	// CLI is not broken and reinstalling it fixes nothing, so copy that says
	// "reinstall the CLI" sends the user to the wrong place entirely.
	ReasonRuntimeProfileMissing ReasonCode = "runtime_profile_missing"
	// ReasonAgentRuntimeRequired: the target is permitted but bound to no
	// runtime at all (agent.runtime_id IS NULL), which is where an agent lands
	// when its runtime is deleted (MUL-5559). Distinct from runtime_offline on
	// purpose: there is no machine to bring back, nothing will ever claim work
	// for this agent, and the only fix is binding it to a runtime. Clients that
	// collapse the two send the user looking for an offline computer that does
	// not exist.
	ReasonAgentRuntimeRequired ReasonCode = "agent_runtime_required"
	// ReasonAttributionBlocked: a fail-closed workspace could not resolve a
	// responsible human for the run, so it was refused.
	ReasonAttributionBlocked ReasonCode = "attribution_blocked"
	// ReasonStaleRuntimePick: the "current task" run a member picked can no
	// longer vouch for a continuation (deleted, never dispatched, or switched
	// strategies). The task is not lost — the client asks the member to
	// re-open the @ menu and pick again.
	ReasonStaleRuntimePick ReasonCode = "stale_runtime_pick"
	// ReasonAlreadyActive: a run is already active/pending for this target and
	// this trigger did not coalesce.
	ReasonAlreadyActive ReasonCode = "already_active"
	// ReasonSelfTriggerSuppressed: the target was intentionally not (re-)triggered
	// because doing so would be a self-trigger the guard suppresses, and no active
	// run remains to cover it — e.g. a squad leader's own @mention of its squad
	// whose latest task is already terminal. Not a permission block, but NOT
	// success: nothing new runs. (Named to avoid implying the NEW comment was
	// already processed.)
	ReasonSelfTriggerSuppressed ReasonCode = "self_trigger_suppressed"
	// ReasonIssueInTriage: the issue is waiting in Triage, which has no executor
	// to act on (MUL-7189 §2.3). Returned when a trigger would have had to
	// derive one from the issue — running its assignee again, or asking it to
	// perform an action. An @mention is not refused: naming an agent by hand is
	// a conversation, and it dispatches normally.
	//
	// It is a property of the ISSUE, not of the target, so it is
	// enumeration-safe by construction: every target on the same issue gets the
	// same code, and the caller already sees the issue. Nothing is queued and
	// nothing is pending — the trigger is answered by accepting the issue out of
	// Triage, not by waiting.
	ReasonIssueInTriage ReasonCode = "issue_in_triage"
	// ReasonProjectAccessBlocked: the run's member or the agent's owner cannot
	// access the issue's project: a private one without them (MUL-8472), or for
	// a guest anything outside its projects. The caller already sees the issue,
	// so the code reveals nothing new about it.
	ReasonProjectAccessBlocked ReasonCode = "project_access_blocked"
	// ReasonQuotaExceeded is a policy-neutral refusal for an exhausted
	// Cloud-provided autopilot interval.
	ReasonQuotaExceeded ReasonCode = "quota_exceeded"
	// ReasonHandedToLeader: a squad member handed the issue to another member,
	// but the squad's handoff guard (round or daily limit) sent it to the squad
	// leader instead. The leader's run covers the comment.
	ReasonHandedToLeader ReasonCode = "handed_to_leader"
	// ReasonInternalError: an unexpected server error prevented a clean decision.
	ReasonInternalError ReasonCode = "internal_error"
)
