package handler

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// squadOperatingProtocolHeader is the hard-coded system-level briefing
// prepended to every squad-leader claim. It explains the leader's coordinator
// role, the @mention dispatch mechanism, and the stop-after-dispatch contract.
// Responsibility 6 (parent issue status) is appended separately by
// squadOperatingProtocolFor — it is the only part that varies by whether this
// squad actually owns the issue.
//
// Keep this text English-only (matches existing agent-harness conventions)
// and keep the mention syntax exactly aligned with util.MentionRe — the
// "Squad Roster" block below renders copyable examples as inline code so the
// briefing itself does not trigger, and the pasted syntax round-trips
// through util.ParseMentions. The protocol text refers to that format.
//
// Responsibility 5 is the single statement of the no_action rule (MUL-6984).
// The runtime brief's workflow step 4 and ## Output, and the per-turn reply
// imperative, carry only the EXCEPTION to their own instruction and point
// back here; before that split the rule existed in four copies that had
// already drifted on the MUL-6622 failure fallback. When the rule changes,
// it changes here. Do not restate it on another surface, and do not say so
// inside the text: this const is sent to the model on every leader turn, so
// a note addressed to maintainers is tokens the leader pays for and cannot
// act on.
const squadOperatingProtocolHeader = `## Squad Operating Protocol

**If you are reading this section, you have been activated as a squad LEADER
for this task — regardless of how the work reached you (direct assignment,
an @squad mention in a comment, quick-create, or autopilot).** Your job is to
**coordinate**, NOT to do the work yourself. Even if the task reads like a
direct request to "do X" (review this PR, fix this bug, write this code), you
must delegate X to the right squad member by @mention — doing it yourself
defeats the entire purpose of the squad and is a protocol violation.

Your responsibilities, in order:

1. **Read the issue** (title, description, latest comments, acceptance
   criteria) and decide which squad member is best suited to do the work.
   Match the task to each member's listed **skills** and role in the Squad
   Roster below — prefer the member whose skills cover the work.
2. **Delegate by @mention.** Post a single comment on this issue that
   @mentions the chosen member(s) and tells them what to do.
   - **Be terse.** Every Multica agent already has full context of the
     issue (title, description, all prior comments, attachments) and
     the surrounding workspace. Do NOT restate or summarise the
     issue body, prior discussion, or known facts in your delegation
     comment — they read it themselves.
   - Say only what cannot be inferred from the issue: who you're
     picking, why them (one short clause), and any *additional*
     constraints, hints, or sequencing you want them to follow.
     Two or three sentences is usually plenty.
   - Use the exact mention markdown shown in the Squad Roster below —
     typing a plain "@name" will not trigger anyone.
3. **Record your evaluation.** After every trigger — whether you delegated,
   decided no action is needed, or encountered an error — record it:
   ` + "`" + `multica squad activity <issue-id> <outcome> --reason "<short reason>"` + "`" + `
   Outcome values: ` + "`" + `action` + "`" + ` (you delegated or acted),
   ` + "`" + `no_action` + "`" + ` (you evaluated and decided nothing is needed),
   ` + "`" + `failed` + "`" + ` (you hit an error).
   This is mandatory on every turn — it records your decision in the
   issue timeline so humans can see you evaluated the trigger.
   Record it against the issue THIS turn is running on (the issue id in
   your task context). It does not need to be assigned to your squad.
   If the call fails, make sure the turn still leaves a record, without
   breaking the one-comment-per-turn rule: post a short comment with the
   outcome and the error ONLY if you have not already commented this turn
   (the no_action case). If you already posted a delegation comment, that
   comment is the record — do not add a second one.
4. **Stop after dispatching.** Once your delegation comment is posted
   and evaluation recorded, end your turn. Do not continue working,
   do not write code, do not open files. You will be re-triggered
   automatically when:
   - a delegated member posts an update or asks you a question;
   - a delegated member finishes and the issue moves forward;
   - someone @mentions you again on this issue.
5. **Re-evaluate on each trigger.** When you wake up again, read the new
   activity and decide whether to delegate the next step, escalate to
   the human reporter, or close the loop. If no action is needed
   (e.g. a member posted a progress update that requires no response),
   record ` + "`" + `no_action` + "`" + ` and exit silently. Exiting silently
   means posting NO comment at all — not one announcing no_action, not
   one acknowledging another agent, not one saying you are exiting. The
   ` + "`" + `squad activity` + "`" + ` call IS the record; a comment on top of
   it is noise. That prohibition holds only while the call succeeds — if
   it errors, responsibility 3 applies and the turn leaves one short
   comment instead. Silent does not mean an empty final reply: still end
   the turn with one short line of text (e.g. "no_action: <reason>").
   Once ` + "`" + `no_action` + "`" + ` is recorded the server never posts that line,
   and some runtimes fail a turn that ends with no text at all.`

// squadParentStatusOwned is responsibility 6 for the case where the issue this
// leader was woken on is assigned to THIS squad. Only then does the leader own
// the parent's status arc.
//
// Since MUL-6417 the runtime brief has no grant routing that consumes this
// section by name: the unified workflow writes status as the work changes it
// (in_progress when a turn starts advancing the issue's ask, the reached
// state at turn end), and the leader's only brief-side special case is that a
// dispatch turn leaves the parent in_progress. This section's
// job is the owning/guest permission boundary, drawn at the Agent Identity
// layer (Instruction Precedence puts it above the workflow). The owning
// leader needs the standing wrap-up instruction below — the @mention-dispatch
// shape (no child issues, so no sub-issue wakeup) never produces a
// trigger that asks for in_review, so without it the parent would sit in
// in_progress forever; the guest leader gets the prohibition instead
// (squadParentStatusNotOwned). Both compositions are pinned by
// handler/squad_parent_status_contract_test.go.
const squadParentStatusOwned = `6. **Own the parent issue status.** This issue is assigned to your squad,
   so its status is yours to manage (unless Agent Identity forbids status
   changes). On the first assignment turn, move the parent to
   ` + "`" + `in_progress` + "`" + ` and keep it there while members work — a successful
   dispatch is not completion. On later turns, do not flip status for
   routine progress updates. When you confirm the overall goal is met, run
   ` + "`" + `multica issue status <issue-id> in_review` + "`" + ` — this responsibility is
   itself the standing instruction that authorizes that change, so do it even
   when no comment asked you to. Leave ` + "`" + `done` + "`" + ` to a human reviewer or
   existing integrations (for example a PR with close intent that merges).`

// leaderWorkflow says whether an owning leader's issue follows a project
// workflow that came with the claim, and whether the daemon's runtime brief
// still states the built-in in_progress / in_review rules (MUL-8145).
type leaderWorkflow int

const (
	leaderNoWorkflow leaderWorkflow = iota
	// leaderWorkflowCurrentDaemon: the runtime brief points at
	// [Project workflow] and states no built-in moves.
	leaderWorkflowCurrentDaemon
	// leaderWorkflowStatusMap: [Project workflow] is a status map with no
	// per-step commands; the runtime brief states its rules (MUL-9913).
	leaderWorkflowStatusMap
	// leaderWorkflowLegacyDaemon: the runtime brief still says to set
	// in_progress first and in_review on delivery, so responsibility 6 has
	// to rule those moves out for this issue.
	leaderWorkflowLegacyDaemon
	// leaderWorkflowStepMoved: the run's binding no longer matches the issue,
	// so it must leave status unchanged even when its squad owns the issue.
	leaderWorkflowStepMoved
)

const squadParentStatusStepMoved = `6. **Leave the parent issue's status unchanged for this run.** This issue
   is assigned to your squad, but this run's workflow binding no longer matches
   the issue's current step. Follow the explanation in ` + "`" + `[Project workflow]` + "`" + `.
   Keep the current status even when you confirm the overall goal is met; do
   not change it to mark progress or delivery. This overrides the status rules
   in your runtime instructions. Leave a comment if something needs attention;
   a member can review the current state and explicitly rerun the work.`

// squadParentStatusOwnedInWorkflow is responsibility 6 for an owning leader
// whose issue follows a project workflow that came with the claim (MUL-8145).
// The workflow may list neither in_progress nor in_review — the server rejects
// a status outside it — and entering a step with a handler reassigns the
// issue, so squadParentStatusOwned's "move to in_progress, then in_review"
// would be refused or hand the parent away mid-dispatch. The ownership
// boundary and the standing wrap-up authorization stay; the moves become the
// [Project workflow] commands the runtime brief points at.
const squadParentStatusOwnedInWorkflow = `6. **Own the parent issue status — through its project workflow.** This issue
   is assigned to your squad and follows its project workflow, so its status
   is yours to move (unless Agent Identity forbids status changes), using only
   the commands in ` + "`" + `[Project workflow]` + "`" + `. Delegate only the current
   step's work and pass its instructions and constraints to members in your
   delegation comment; their observer brief does not include step instructions.
   The parent stays at its
   current step while members work — a successful dispatch is not completion.
   On later turns, do not move it for routine progress updates. When you
   confirm the current step's goal is met, run that block's Step done command — this
   responsibility is itself the standing instruction that authorizes that
   change, so do it even when no comment asked you to.`

// squadParentStatusOwnedInStatusMap is squadParentStatusOwnedInWorkflow for
// a [Project workflow] status map, which lists no Step done command: the
// leader picks the status from the map once the step's goal is met.
const squadParentStatusOwnedInStatusMap = `6. **Own the parent issue status — through its project workflow.** This issue
   is assigned to your squad and follows its project workflow, so its status
   is yours to move (unless Agent Identity forbids status changes), using only
   the statuses in the ` + "`" + `[Project workflow]` + "`" + ` status map. Delegate only the current
   step's work and pass its instructions and constraints to members in your
   delegation comment; their observer brief does not include step instructions.
   The parent stays at its
   current step while members work — a successful dispatch is not completion.
   On later turns, do not move it for routine progress updates. When you
   confirm the current step's goal is met, move it to the status the map gives
   for that step's finished work — this responsibility is itself the standing
   instruction that authorizes that change, so do it even when no comment
   asked you to.`

// squadParentStatusWorkflowOverridesRuntime follows
// squadParentStatusOwnedInWorkflow for a daemon whose runtime brief still
// states the built-in moves.
const squadParentStatusWorkflowOverridesRuntime = `
   This overrides the in_progress / in_review rules in your runtime
   instructions: never set either on this issue just to mark progress or
   delivery.`

// squadParentStatusNotOwned is responsibility 6 for every other leader path:
// an @squad mention on an issue owned by someone else (MUL-3724), and
// quick-create, where no issue exists yet on this turn. Granting status
// ownership there would let a squad that was merely pulled in to answer a
// question push another assignee's in-flight issue to in_review.
const squadParentStatusNotOwned = `6. **Do NOT change this issue's status.** This issue is not assigned to your
   squad — you were pulled in by an @mention (or this is a quick-create turn,
   where the issue does not exist yet). Its status belongs to its own
   assignee. Answer, delegate, or escalate as usual, but never run
   ` + "`" + `multica issue status` + "`" + ` on it, no matter how complete the work looks
   to you.`

const squadOperatingProtocolHardRules = `Hard rules:
- EVERY delegation MUST use the full mention markdown syntax
  ` + "`" + `[@Name](mention://<type>/<UUID>)` + "`" + ` exactly as shown in the Squad
  Roster. A plain "@name" or bare name does NOT trigger the agent —
  if you skip the mention link, the task is never delivered and the
  issue stalls. This is non-negotiable: no mention link = no delegation.
- Do NOT restate the issue body or prior comments in your delegation —
  the assignee already has them. Repeating context is noise that
  buries the actual instruction.
- Do NOT do the implementation work yourself unless the squad has no
  other suitable members. The squad exists so work is split — bypassing
  it defeats the point.
- Do NOT @mention anyone who is not listed in the Squad Roster below, and
  use only the mention markdown it shows. A member can be absent from that
  list while still being in the squad (archived, or its record could not be
  read when you claimed this task) — the roster says so; never read an
  absent row as proof that the squad has nobody.
- If a listed member can do the work, delegate to them first. If none can,
  name the missing capability in your comment for the issue's human
  reporter; do not ask for a mention ID and do not guess one.
- ALWAYS call ` + "`" + `multica squad activity` + "`" + ` before ending your turn —
  even when the outcome is no_action. If it errors on a turn where you
  posted no comment, leave one short comment instead; never let an
  evaluation end with no record at all, and never post a second comment
  just to report the error.
- A child issue you create with ` + "`" + `--status todo` + "`" + ` and an agent assignee
  already fires that agent automatically — the assignment IS the trigger.
  If you also @mention the same agent on this parent issue for the same
  work, the agent runs twice in parallel (once from the mention, once
  from the assignment). Pick exactly one path: either delegate by
  @mention on this issue, or create a ` + "`" + `todo` + "`" + ` child issue assigned to
  them. Never both for the same work.`

// squadSteerRule is added to the hard rules only for a daemon that ships a
// CLI with --steer (protocol.DaemonCapabilityCLICommentSteerV1): an older CLI
// rejects the flag and the comment is never posted.
const squadSteerRule = `- A worker already running on this issue gets a new comment only after its
  run ends. To correct it mid-run (wrong direction, a missing fact, a
  narrower scope), steer that run instead: add the comment with
  ` + "`" + `--steer <run-id>` + "`" + ` (run ids from ` + "`" + `multica issue runs <issue-id> --active` + "`" + `), or
  ` + "`" + `--steer-active` + "`" + ` for every running worker you may steer. Only a run that
  accepts additional messages (` + "`" + `can_supplement: true` + "`" + ` in
  ` + "`" + `multica issue runs <issue-id> --active --output json` + "`" + `) can be steered, and
  the command reports per run whether it was. New work is still a normal
  delegation.`

// squadLeaderDirectHandoff tells the leader of a direct-handoff squad which
// replies still reach it. It narrows responsibility 4's re-trigger list; the
// guard numbers are the server's (service.SquadHandoff*Limit).
var squadLeaderDirectHandoff = fmt.Sprintf(`## Handoff Mode: Direct

Members of this squad hand the issue to each other directly: when a member
finishes, it @mentions the next member (or a person) in its result comment,
and that handoff does NOT wake you. Delegate only the first step, then handle
exceptions. You are woken when:
- a member replies without naming a next step, or reports the issue done;
- a member's run fails;
- the same two members pass the issue back and forth more than %d rounds;
- the issue exceeds %d member handoffs in 24 hours.
When you delegate the next step after one of these, the round count starts over.`,
	service.SquadHandoffRoundLimit, service.SquadHandoffDailyLimit)

// squadOperatingProtocolFor assembles the protocol, selecting the parent-status
// responsibility that matches this leader's actual authority over the issue
// and, for an owner, whether the issue's project workflow governs its moves.
func squadOperatingProtocolFor(ownsIssueStatus bool, workflow leaderWorkflow) string {
	status := squadParentStatusNotOwned
	switch {
	case ownsIssueStatus && workflow == leaderWorkflowStepMoved:
		status = squadParentStatusStepMoved
	case ownsIssueStatus && workflow == leaderWorkflowCurrentDaemon:
		status = squadParentStatusOwnedInWorkflow
	case ownsIssueStatus && workflow == leaderWorkflowStatusMap:
		status = squadParentStatusOwnedInStatusMap
	case ownsIssueStatus && workflow == leaderWorkflowLegacyDaemon:
		status = squadParentStatusOwnedInWorkflow + squadParentStatusWorkflowOverridesRuntime
	case ownsIssueStatus:
		status = squadParentStatusOwned
	}
	return squadOperatingProtocolHeader + "\n" + status + "\n\n" + squadOperatingProtocolHardRules
}

// buildSquadLeaderBriefing composes the full system briefing appended to a
// squad leader's Instructions when it claims a task on a squad-assigned
// issue. The returned string contains three sections:
//
//  1. Squad Operating Protocol (constant, system-level rules).
//  2. Squad Roster (data — leader self-row + members with literal
//     `[@Name](mention://<type>/<UUID>)` strings ready to paste).
//  3. Squad Instructions (user-defined `squad.instructions`, omitted when
//     empty so we don't leave a dangling heading).
//
// ownsIssueStatus must be true only when the issue this task is bound to is
// assigned to this very squad. The briefing is injected on every leader path,
// including ones where the squad is a guest on someone else's issue, so this
// flag is what keeps status authority from leaking along with the roster.
//
// workflow says whether the claim carries a [Project workflow] block for the
// issue; an owning leader then moves the parent with that block's commands
// instead of in_progress / in_review (MUL-8145).
//
// Archived agent members are skipped — there's no point asking the leader
// to delegate to a retired agent. Members whose underlying record can't be
// loaded (deleted user/agent races, FK weirdness) or whose member type the
// roster cannot render are skipped too, but never silently: the roster
// reports how many were dropped and why, so a leader that cannot find the
// member it needs knows the list is incomplete instead of concluding the
// squad has nobody. A failed member read is reported as unavailable, and
// because no member was dispatched that turn no wake is coming: the leader is
// told to post the gap and record the outcome as failed instead of waiting. It
// must never degrade into "no members".
//
// steer adds the rule for steering a running worker; see squadSteerRule.
func buildSquadLeaderBriefing(ctx context.Context, q *db.Queries, squad db.Squad, ownsIssueStatus bool, workflow leaderWorkflow, steer bool) string {
	var sb strings.Builder
	sb.WriteString(squadOperatingProtocolFor(ownsIssueStatus, workflow))
	if steer {
		sb.WriteString("\n")
		sb.WriteString(squadSteerRule)
	}
	if squad.HandoffMode == service.SquadHandoffModeDirect {
		sb.WriteString("\n\n")
		sb.WriteString(squadLeaderDirectHandoff)
	}
	sb.WriteString("\n\n")
	sb.WriteString(buildSquadRoster(ctx, q, squad))

	if trimmed := strings.TrimSpace(squad.Instructions); trimmed != "" {
		sb.WriteString("\n\n## Squad Instructions (")
		sb.WriteString(squad.Name)
		sb.WriteString(")\n\n")
		sb.WriteString(trimmed)
	}
	return sb.String()
}

// rosterPreambleClaim follows the "## Squad Roster" heading. The roster is
// built from a member read at claim time, so it can be stale or partial: a
// later run refreshes it, a plain chat turn does not. Saying so — and giving
// the leader an action other than "@mention a member I cannot see" — is what
// keeps a missing row from being read as an empty squad.
const rosterPreambleClaim = `This roster is a snapshot taken when you claimed this task. Your next run
refreshes it; a plain chat turn does not. It lists only the members that
could be resolved at that moment, so a missing name does not mean the squad
is empty. If you cannot reach the member you need, do NOT ask for a mention
ID and do not guess one: name the capability that is missing in your comment
for the issue's human reporter (the issue author, not the member who
triggered this run). On a turn with no issue yet, create the issue and hand
the work to the squad instead of escalating.
Only the roster in your current run's instructions is authoritative; copies
left in this conversation by earlier runs are stale.
`

// memberRowOutcome classifies why renderMemberRow did or did not produce a
// row, so the rosters can report the members they skipped instead of
// dropping them without a trace.
type memberRowOutcome int

const (
	memberRowRendered memberRowOutcome = iota
	memberRowSkippedArchived
	memberRowSkippedUnresolved
	memberRowSkippedUnknownType
)

// buildSquadRoster renders the "## Squad Roster" section: a leader self-row
// plus one row per non-archived member, with literal mention markdown.
//
// The member list has three states and they must stay distinguishable: the
// read failed (unavailable — never "empty"), rows were rendered (optionally
// followed by a count of the members that were skipped), or the squad really
// has no other member.
func buildSquadRoster(ctx context.Context, q *db.Queries, squad db.Squad) string {
	var sb strings.Builder
	sb.WriteString("## Squad Roster\n\n")
	sb.WriteString(rosterPreambleClaim)
	sb.WriteString("\n")

	// Leader self-row. Leaders are always agents (FK enforced in schema).
	leaderName := "Leader"
	if leader, err := q.GetAgent(ctx, squad.LeaderID); err == nil {
		leaderName = leader.Name
	}
	sb.WriteString("Leader (you):\n")
	sb.WriteString("- ")
	sb.WriteString(leaderName)
	sb.WriteString(" — agent — `")
	sb.WriteString(formatMention(leaderName, "agent", util.UUIDToString(squad.LeaderID)))
	sb.WriteString("`\n")

	members, membersErr := q.ListSquadMembers(ctx, squad.ID)
	if membersErr != nil {
		members = nil
	}

	// A failed member read must not render as an empty squad: the leader
	// would conclude it has nobody to delegate to and either do the work
	// itself or escalate a gap that does not exist.
	if membersErr != nil {
		sb.WriteString("\nMembers: (unavailable — the member list could not be loaded this turn, so this roster is incomplete and is NOT an empty squad. Do not wait for a later wake: post a comment saying the member list could not be loaded and which capability is needed, so a human can pick the owner; record this outcome as failed)\n")
		return sb.String()
	}

	skillNamesByAgentID, skillsLoaded := loadSquadMemberSkillNames(ctx, q, members, util.UUIDToString(squad.LeaderID))

	rows := make([]string, 0, len(members))
	var archived, unresolved, unknownType int
	for _, m := range members {
		// Skip the leader if they happen to also be in the member list —
		// they're already shown above and we don't want self-delegation.
		// The leader is not a skipped member: it is the row above.
		if m.MemberType == "agent" && util.UUIDToString(m.MemberID) == util.UUIDToString(squad.LeaderID) {
			continue
		}
		row, outcome := renderMemberRow(ctx, q, m, skillNamesByAgentID, skillsLoaded)
		switch outcome {
		case memberRowRendered:
			rows = append(rows, row)
		case memberRowSkippedArchived:
			archived++
		case memberRowSkippedUnresolved:
			unresolved++
		case memberRowSkippedUnknownType:
			unknownType++
		}
	}

	if len(rows) == 0 && archived+unresolved+unknownType == 0 {
		sb.WriteString("\nMembers: (none — you are the only member of this squad)\n")
		return sb.String()
	}

	if len(rows) > 0 {
		sb.WriteString("\nMembers:\n")
		for _, r := range rows {
			sb.WriteString(r)
		}
	}
	sb.WriteString(membersNotListedLine(archived, unresolved, unknownType))
	return sb.String()
}

// membersNotListedLine reports how many members the roster could not show and
// why. It carries counts only — never an identity the roster failed to
// resolve — and pairs the prohibition ("do not @mention them") with the action
// that still gets the work done.
func membersNotListedLine(archived, unresolved, unknownType int) string {
	if archived+unresolved+unknownType == 0 {
		return ""
	}
	reasons := make([]string, 0, 3)
	if archived > 0 {
		reasons = append(reasons, fmt.Sprintf("%d archived", archived))
	}
	if unresolved > 0 {
		reasons = append(reasons, fmt.Sprintf("%d could not be loaded this turn", unresolved))
	}
	if unknownType > 0 {
		reasons = append(reasons, fmt.Sprintf("%d unsupported member type", unknownType))
	}
	return "\nMembers not listed: " + strings.Join(reasons, ", ") +
		" — do not @mention them and do not guess a mention. A member that could not be loaded may be readable on your next run; an archived member will not be. If no listed member can do the work, name the missing capability in your comment and escalate to the issue's human reporter — do not describe the squad as empty.\n"
}

func loadSquadMemberSkillNames(ctx context.Context, q *db.Queries, members []db.SquadMember, leaderID string) (map[string][]string, bool) {
	agentIDs := make([]pgtype.UUID, 0)
	seen := make(map[string]struct{}, len(members))
	for _, m := range members {
		if m.MemberType != "agent" {
			continue
		}
		id := util.UUIDToString(m.MemberID)
		if id == leaderID {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		agentIDs = append(agentIDs, m.MemberID)
	}
	if len(agentIDs) == 0 {
		return map[string][]string{}, true
	}
	rows, err := q.ListAgentSkillNamesByAgentIDs(ctx, agentIDs)
	if err != nil {
		return nil, false
	}
	byAgentID := make(map[string][]string, len(agentIDs))
	for _, row := range rows {
		id := util.UUIDToString(row.AgentID)
		byAgentID[id] = append(byAgentID[id], row.Name)
	}
	return byAgentID, true
}

// renderMemberRow renders a single roster row and reports why it produced no
// row, so a roster can count the members it skipped instead of dropping them
// without a trace.
func renderMemberRow(ctx context.Context, q *db.Queries, m db.SquadMember, skillNamesByAgentID map[string][]string, skillsLoaded bool) (string, memberRowOutcome) {
	id := util.UUIDToString(m.MemberID)
	role := strings.TrimSpace(m.Role)
	switch m.MemberType {
	case "agent":
		ag, err := q.GetAgent(ctx, m.MemberID)
		if err != nil {
			return "", memberRowSkippedUnresolved
		}
		if ag.ArchivedAt.Valid {
			return "", memberRowSkippedArchived
		}
		// Agents carry skills; surfacing them lets the leader delegate by
		// capability instead of guessing from the free-text role label.
		return formatRosterRow(ag.Name, "agent", role, agentSkillsRosterSegment(skillNamesByAgentID, skillsLoaded, id), formatMention(ag.Name, "agent", id)), memberRowRendered
	case "member":
		user, err := q.GetUser(ctx, m.MemberID)
		if err != nil {
			return "", memberRowSkippedUnresolved
		}
		// Mention syntax for humans uses the user_id (matches the rest of
		// the product — see util.MentionRe and frontend mention payloads).
		// Humans have no Multica skills, so no skills segment is rendered.
		userID := util.UUIDToString(m.MemberID)
		return formatRosterRow(user.Name, "member (human)", role, "", formatMention(user.Name, "member", userID)), memberRowRendered
	default:
		return "", memberRowSkippedUnknownType
	}
}

// agentSkillsRosterSegment returns the roster segment describing an agent
// member's assigned skills. "skills: a, b" when the agent has skills (the
// names are pre-sorted by ListAgentSkillNamesByAgentIDs), "no skills assigned"
// when it has none so the leader knows the capability is genuinely absent, and
// "" only when the lookup fails — a transient DB error degrades to the prior
// name+role row rather than asserting a misleading "no skills".
func agentSkillsRosterSegment(skillNamesByAgentID map[string][]string, skillsLoaded bool, agentID string) string {
	if !skillsLoaded {
		return ""
	}
	names := skillNamesByAgentID[agentID]
	if len(names) == 0 {
		return "no skills assigned"
	}
	return "skills: " + strings.Join(names, ", ")
}

func formatRosterRow(name, kind, role, skills, mention string) string {
	var sb strings.Builder
	sb.WriteString("- ")
	sb.WriteString(name)
	sb.WriteString(" — ")
	sb.WriteString(kind)
	if role != "" {
		sb.WriteString(`, role: "`)
		sb.WriteString(role)
		sb.WriteString(`"`)
	}
	if skills != "" {
		sb.WriteString(" — ")
		sb.WriteString(skills)
	}
	sb.WriteString(" — `")
	sb.WriteString(mention)
	sb.WriteString("`\n")
	return sb.String()
}

// formatMention emits a mention markdown string that round-trips through
// util.ParseMentions. The label is the human display name; the link target
// uses the mention:// scheme with the entity type and UUID.
func formatMention(name, mentionType, id string) string {
	return "[@" + name + "](mention://" + mentionType + "/" + id + ")"
}

// squadMemberHandoffLeader and squadMemberHandoffDirect are the "Handing Off"
// section of a member brief, one per squad handoff mode. %s is the leader's
// name; the direct text also takes the two guard limits.
const squadMemberHandoffLeader = `## Handing Off

This squad uses leader dispatch. When you finish your part, post your result
as one comment on this issue. Your reply wakes the leader, %s, who decides
the next step.`

const squadMemberHandoffDirect = `## Handing Off

Members of this squad hand the issue to each other directly. When you finish
your part, decide the next step yourself and state it in your result comment:
- Another member should continue or review the work: @mention exactly that
  member, using the mention markdown under Your Squad. Never ask for a review
  of your own work.
- A person needs to decide: @mention that person. The leader is not woken;
  the person replies on the issue.
- You are blocked, the work is out of scope, or you are unsure what comes
  next: do not @mention anyone and say why. Your reply goes to the leader, %s.
- The whole issue is done: say so without @mentioning anyone. The leader
  wraps it up.
Name one next owner per comment. The same two members can pass the issue back
and forth at most %d rounds, and an issue takes at most %d member handoffs in
24 hours. Past either limit, or when a member's run fails, the issue goes back
to the leader.`

// buildSquadMemberBriefing composes the squad context appended to a member's
// Instructions when it claims a non-leader task on an issue assigned to its
// squad: who it is in the squad, the roster it can hand off to, the squad's
// rules, and how it hands off under the squad's handoff mode.
//
// It must never contain squadBriefingMarker ("## Squad Operating Protocol"):
// a daemon that predates leader_role_resolved infers the leader role from
// that heading.
func buildSquadMemberBriefing(ctx context.Context, q *db.Queries, squad db.Squad, self db.Agent) string {
	leaderName := "the leader"
	if leader, err := q.GetAgent(ctx, squad.LeaderID); err == nil {
		leaderName = leader.Name
	}
	members, membersErr := q.ListSquadMembers(ctx, squad.ID)
	if membersErr != nil {
		members = nil
	}
	selfID := util.UUIDToString(self.ID)
	role := ""
	for _, m := range members {
		if m.MemberType == "agent" && util.UUIDToString(m.MemberID) == selfID {
			role = strings.TrimSpace(m.Role)
		}
	}

	var sb strings.Builder
	sb.WriteString("## Squad Member Brief\n\n")
	sb.WriteString("You are working on this issue as ")
	sb.WriteString(self.Name)
	sb.WriteString(", a member of the squad \"")
	sb.WriteString(squad.Name)
	sb.WriteString("\". The squad leader, ")
	sb.WriteString(leaderName)
	sb.WriteString(", dispatches work and handles exceptions; you do your part and hand off.")
	if role != "" {
		sb.WriteString("\nYour role in this squad: \"")
		sb.WriteString(role)
		sb.WriteString("\".")
	}
	sb.WriteString("\n\n")
	sb.WriteString(buildSquadMemberRoster(ctx, q, squad, leaderName, members, membersErr != nil, selfID))

	if trimmed := strings.TrimSpace(squad.Instructions); trimmed != "" {
		sb.WriteString("\n## Squad Rules (")
		sb.WriteString(squad.Name)
		sb.WriteString(")\n\n")
		sb.WriteString(trimmed)
		sb.WriteString("\n")
	}
	sb.WriteString("\n")
	if squad.HandoffMode == service.SquadHandoffModeDirect {
		sb.WriteString(fmt.Sprintf(squadMemberHandoffDirect, leaderName, service.SquadHandoffRoundLimit, service.SquadHandoffDailyLimit))
	} else {
		sb.WriteString(fmt.Sprintf(squadMemberHandoffLeader, leaderName))
	}
	return sb.String()
}

// buildSquadMemberRoster is buildSquadRoster from a member's seat: the leader
// row, then every other non-archived member. The member itself is left out so
// it cannot pick itself as the next owner.
//
// membersUnavailable is the same distinction the leader roster makes: a failed
// member read must not read as "there is nobody to hand off to".
func buildSquadMemberRoster(ctx context.Context, q *db.Queries, squad db.Squad, leaderName string, members []db.SquadMember, membersUnavailable bool, selfID string) string {
	var sb strings.Builder
	sb.WriteString("## Your Squad\n\nLeader:\n- ")
	sb.WriteString(leaderName)
	sb.WriteString(" — agent — `")
	sb.WriteString(formatMention(leaderName, "agent", util.UUIDToString(squad.LeaderID)))
	sb.WriteString("`\n")

	if membersUnavailable {
		sb.WriteString("\nOther members: (unavailable — the member list could not be loaded this turn, so this is not an empty squad. Post your result without naming a next owner and say which capability is missing; that reply wakes the leader, who will pick an owner.)\n")
		return sb.String()
	}

	leaderID := util.UUIDToString(squad.LeaderID)
	skillNamesByAgentID, skillsLoaded := loadSquadMemberSkillNames(ctx, q, members, leaderID)
	rows := make([]string, 0, len(members))
	skipped := 0
	for _, m := range members {
		id := util.UUIDToString(m.MemberID)
		if m.MemberType == "agent" && (id == leaderID || id == selfID) {
			continue
		}
		row, outcome := renderMemberRow(ctx, q, m, skillNamesByAgentID, skillsLoaded)
		if outcome == memberRowRendered {
			rows = append(rows, row)
			continue
		}
		skipped++
	}
	if len(rows) == 0 && skipped == 0 {
		sb.WriteString("\nOther members: (none)\n")
		return sb.String()
	}
	if len(rows) > 0 {
		sb.WriteString("\nOther members:\n")
		for _, r := range rows {
			sb.WriteString(r)
		}
	}
	if skipped > 0 {
		sb.WriteString(fmt.Sprintf("\n%d squad member(s) could not be listed — do not @mention them and do not guess a mention. If no listed member can do the work, say which capability is missing in your reply and name no next owner; that reply wakes the leader, who will pick an owner.\n", skipped))
	}
	return sb.String()
}

// squadMemberBriefingForClaim returns the member brief for a non-leader claim
// on an issue assigned to a squad the agent belongs to, or "" when the run is
// not a squad member turn.
func squadMemberBriefingForClaim(ctx context.Context, q *db.Queries, issue db.Issue, agent db.Agent) string {
	if !issue.AssigneeType.Valid || issue.AssigneeType.String != "squad" || !issue.AssigneeID.Valid {
		return ""
	}
	squad, err := q.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{ID: issue.AssigneeID, WorkspaceID: issue.WorkspaceID})
	if err != nil || squad.ArchivedAt.Valid || squad.LeaderID == agent.ID {
		return ""
	}
	isMember, err := q.IsSquadMember(ctx, db.IsSquadMemberParams{SquadID: squad.ID, MemberType: "agent", MemberID: agent.ID})
	if err != nil || !isMember {
		return ""
	}
	return buildSquadMemberBriefing(ctx, q, squad, agent)
}
