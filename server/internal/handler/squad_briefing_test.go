package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestSquadOperatingProtocolScopesParentStatusOwnership is the guard for the
// MUL-5156 review finding: the briefing is injected on every leader path,
// including an @squad mention on an issue assigned to someone else. Status
// ownership must not ride along — a guest leader gets an explicit prohibition
// instead of the grant, so the model never has to infer the boundary.
func TestSquadOperatingProtocolScopesParentStatusOwnership(t *testing.T) {
	guest := squadOperatingProtocolFor(false, leaderNoWorkflow)
	compactGuest := strings.Join(strings.Fields(guest), " ")

	for _, want := range []string{
		"Do NOT change this issue's status",
		"not assigned to your squad",
		"never run `multica issue status` on it",
	} {
		if !strings.Contains(compactGuest, want) {
			t.Errorf("expected guest-leader protocol to contain %q\n--- protocol ---\n%s", want, guest)
		}
	}
	// The grant must be entirely absent — not merely qualified.
	for _, forbidden := range []string{
		"Own the parent issue status",
		"multica issue status <issue-id> in_review",
	} {
		if strings.Contains(compactGuest, forbidden) {
			t.Errorf("guest-leader protocol must not contain status grant %q\n--- protocol ---\n%s", forbidden, guest)
		}
	}

	// Everything that is not the status responsibility is identical, so a
	// guest leader still coordinates, delegates, and records activity.
	owner := strings.Join(strings.Fields(squadOperatingProtocolFor(true, leaderNoWorkflow)), " ")
	for _, shared := range []string{
		"## Squad Operating Protocol",
		"Delegate by @mention",
		"Record your evaluation",
		"Stop after dispatching",
		"Never both for the same work.",
		// The roster rule states absence without contradicting itself, and
		// sends the leader to a listed member before escalating.
		"Do NOT @mention anyone who is not listed in the Squad Roster below",
		"never read an absent row as proof that the squad has nobody",
		"If a listed member can do the work, delegate to them first",
		"name the missing capability in your comment for the issue's human reporter",
	} {
		if !strings.Contains(owner, shared) || !strings.Contains(compactGuest, shared) {
			t.Errorf("expected %q in both protocol variants", shared)
		}
	}

	// Both variants must keep the protocol header. The daemon no longer
	// derives IsSquadLeader from it (MUL-5811 — it reads is_leader_task /
	// squad_id off the claim), but it is still the section title the leader
	// rules in the brief and the per-turn prompt refer to by name.
	if !strings.Contains(guest, "## Squad Operating Protocol") {
		t.Error("guest-leader protocol lost its section header")
	}
}

// seedSquadForBriefing creates a squad with the seeded test agent as
// leader. Returns the loaded db.Squad and a cleanup-registered ID.
func seedSquadForBriefing(t *testing.T, leaderID string, name, instructions string) db.Squad {
	t.Helper()
	ctx := context.Background()

	var squadID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO squad (workspace_id, name, description, leader_id, creator_id, instructions)
		VALUES ($1, $2, '', $3, $4, $5)
		RETURNING id
	`, testWorkspaceID, name, leaderID, testUserID, instructions).Scan(&squadID); err != nil {
		t.Fatalf("create squad: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM squad WHERE id = $1`, squadID)
	})

	uuid := util.MustParseUUID(squadID)
	squad, err := testHandler.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
		ID:          uuid,
		WorkspaceID: util.MustParseUUID(testWorkspaceID),
	})
	if err != nil {
		t.Fatalf("load squad: %v", err)
	}
	return squad
}

func addAgentMember(t *testing.T, squadID pgtype.UUID, agentID, role string) {
	t.Helper()
	if _, err := testHandler.Queries.AddSquadMember(context.Background(), db.AddSquadMemberParams{
		SquadID:    squadID,
		MemberType: "agent",
		MemberID:   util.MustParseUUID(agentID),
		Role:       role,
	}); err != nil {
		t.Fatalf("add agent member: %v", err)
	}
}

func addHumanMember(t *testing.T, squadID pgtype.UUID, userID, role string) {
	t.Helper()
	if _, err := testHandler.Queries.AddSquadMember(context.Background(), db.AddSquadMemberParams{
		SquadID:    squadID,
		MemberType: "member",
		MemberID:   util.MustParseUUID(userID),
		Role:       role,
	}); err != nil {
		t.Fatalf("add human member: %v", err)
	}
}

// seededLeaderAgent loads the first seeded agent in the test workspace.
func seededLeaderAgent(t *testing.T) (id, name string) {
	t.Helper()
	if err := testPool.QueryRow(context.Background(), `
		SELECT id, name FROM agent WHERE workspace_id = $1 ORDER BY created_at ASC LIMIT 1
	`, testWorkspaceID).Scan(&id, &name); err != nil {
		t.Fatalf("load seeded agent: %v", err)
	}
	return id, name
}

// seededHumanMember returns the (member_row_id, user_id, user_name) of the
// test fixture's human member in the workspace.
func seededHumanMember(t *testing.T) (memberID, userID, userName string) {
	t.Helper()
	if err := testPool.QueryRow(context.Background(), `
		SELECT m.id, u.id, u.name
		FROM member m JOIN "user" u ON u.id = m.user_id
		WHERE m.workspace_id = $1 ORDER BY m.created_at ASC LIMIT 1
	`, testWorkspaceID).Scan(&memberID, &userID, &userName); err != nil {
		t.Fatalf("load seeded member: %v", err)
	}
	return
}

// TestSquadOperatingProtocolOwnsNoActionRule pins the protocol as the single
// statement of the no_action rule (MUL-6984). It used to be written four
// times — here, in the per-turn prompt, in the brief's workflow step 4, and in
// the brief's ## Output — and the four copies had already drifted: only some
// of them carried the MUL-6622 / GH #7487 escape hatch, which is what keeps a
// FAILED `squad activity` call from ending the turn in silence. The other
// three surfaces now point here, so this text has to carry the whole rule:
// the prohibition, its exact scope, and the failure fallback.
func TestSquadOperatingProtocolOwnsNoActionRule(t *testing.T) {
	for _, ownsParentStatus := range []bool{true, false} {
		protocol := squadOperatingProtocolFor(ownsParentStatus, leaderNoWorkflow)
		compact := strings.Join(strings.Fields(protocol), " ")

		for _, want := range []string{
			// the rule and how it is recorded
			"multica squad activity <issue-id> <outcome> --reason",
			"record `no_action` and exit silently",
			// what "silently" forbids — MUL-2168 was a leader posting
			// "no reply needed. Exiting silently."
			"posting NO comment at all",
			"not one saying you are exiting",
			// MUL-6622 / #7487: the prohibition lapses when the call fails,
			// because the server only rejects a leader comment once the
			// no_action activity exists.
			"holds only while the call succeeds",
			"responsibility 3 applies",
			// one comment, not two — the fallback must not collide with the
			// one-comment-per-turn rule
			"never post a second comment",
			// GH #12221: an empty final reply fails the turn on some
			// runtimes (Qoder: "Empty assistant completion"), and the failure
			// re-wakes the leader. The server already drops the final text
			// once no_action is recorded, so silence is about comments only.
			"Silent does not mean an empty final reply",
			"the server never posts that line",
		} {
			if !strings.Contains(compact, want) {
				t.Errorf("ownsParentStatus=%v: protocol missing %q\n--- protocol ---\n%s", ownsParentStatus, want, protocol)
			}
		}
	}
}

func TestBuildSquadLeaderBriefing_FullSquad(t *testing.T) {
	ctx := context.Background()
	leaderID, leaderName := seededLeaderAgent(t)

	squad := seedSquadForBriefing(t, leaderID, "Full Squad", "Always write tests.")

	helper1 := createHandlerTestAgent(t, "Helper One", []byte("[]"))
	helper2 := createHandlerTestAgent(t, "Helper Two", []byte("[]"))
	addAgentMember(t, squad.ID, helper1, "implementer")
	addAgentMember(t, squad.ID, helper2, "")

	memberRowID, userID, userName := seededHumanMember(t)
	_ = memberRowID
	addHumanMember(t, squad.ID, userID, "reviewer")

	out := buildSquadLeaderBriefing(ctx, testHandler.Queries, squad, true, leaderNoWorkflow, false)

	for _, want := range []string{
		"## Squad Operating Protocol",
		"## Squad Roster",
		"Leader (you):",
		leaderName,
		"## Squad Instructions (Full Squad)",
		"Always write tests.",
		"`[@Helper One](mention://agent/" + helper1 + ")`",
		"`[@Helper Two](mention://agent/" + helper2 + ")`",
		`role: "implementer"`,
		`role: "reviewer"`,
		"`[@" + userName + "](mention://member/" + userID + ")`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected briefing to contain %q\n--- briefing ---\n%s", want, out)
		}
	}
	// The roster preamble states its own semantics: this list is a claim-time
	// snapshot, and a member missing from it is not proof of absence.
	compact := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{
		"snapshot taken when you claimed this task",
		"a missing name does not mean the squad is empty",
		"do NOT ask for a mention ID and do not guess one",
		"name the capability that is missing in your comment",
		"the issue's human reporter (the issue author, not the member who triggered this run)",
		"On a turn with no issue yet, create the issue and hand the work to the squad",
		// A resumed leader accumulates one roster per run; only the current
		// run's copy is trustworthy.
		"Only the roster in your current run's instructions is authoritative",
		"copies left in this conversation by earlier runs are stale",
	} {
		if !strings.Contains(compact, want) {
			t.Errorf("expected briefing to contain %q\n--- briefing ---\n%s", want, out)
		}
	}

	// Every member resolved here, so no "not listed" diagnostics.
	if strings.Contains(out, "Members not listed:") {
		t.Errorf("complete roster must not report skipped members, got:\n%s", out)
	}

	// Helper Two has no role — must NOT render an empty role: "" segment.
	if strings.Contains(out, `Helper Two — agent, role: ""`) {
		t.Errorf("expected empty role to be omitted, got: %s", out)
	}
}

// assignSkillToAgent creates a workspace skill and attaches it to the agent.
func assignSkillToAgent(t *testing.T, agentID, skillName string) {
	t.Helper()
	ctx := context.Background()
	var skillID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO skill (workspace_id, name, description, content, created_by)
		VALUES ($1, $2, '', '', $3)
		RETURNING id
	`, testWorkspaceID, skillName, testUserID).Scan(&skillID); err != nil {
		t.Fatalf("create skill %s: %v", skillName, err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(ctx, `DELETE FROM agent_skill WHERE agent_id = $1 AND skill_id = $2`, agentID, skillID); err != nil {
			t.Errorf("cleanup agent skill %s/%s: %v", agentID, skillName, err)
		}
		if _, err := testPool.Exec(ctx, testutil.DeleteSkillByID, skillID); err != nil {
			t.Errorf("cleanup skill %s: %v", skillName, err)
		}
	})
	if _, err := testPool.Exec(ctx,
		`INSERT INTO agent_skill (agent_id, skill_id) VALUES ($1, $2)`,
		agentID, skillID,
	); err != nil {
		t.Fatalf("assign skill %s to agent: %v", skillName, err)
	}
}

// TestBuildSquadLeaderBriefing_MemberSkillsInRoster locks in the delegation
// fix: an agent member's assigned skills appear in the leader roster so the
// leader can route by capability. Agents with no skills get an explicit
// marker; human members never carry a skills segment.
func TestBuildSquadLeaderBriefing_MemberSkillsInRoster(t *testing.T) {
	ctx := context.Background()
	leaderID, _ := seededLeaderAgent(t)
	squad := seedSquadForBriefing(t, leaderID, "Skilled Squad", "")

	skilled := createHandlerTestAgent(t, "Skilled Bot", []byte("[]"))
	addAgentMember(t, squad.ID, skilled, "backend")
	// ListAgentSkillNamesByAgentIDs orders by name ASC → "polars" before "stat…".
	assignSkillToAgent(t, skilled, "polars")
	assignSkillToAgent(t, skilled, "statistical-analysis")

	plain := createHandlerTestAgent(t, "Plain Bot", []byte("[]"))
	addAgentMember(t, squad.ID, plain, "")

	memberRowID, userID, userName := seededHumanMember(t)
	_ = memberRowID
	addHumanMember(t, squad.ID, userID, "reviewer")

	out := buildSquadLeaderBriefing(ctx, testHandler.Queries, squad, true, leaderNoWorkflow, false)

	if !strings.Contains(out, "skills: polars, statistical-analysis") {
		t.Errorf("expected skilled member skills in roster, got:\n%s", out)
	}
	if !strings.Contains(out, "Plain Bot — agent — no skills assigned") {
		t.Errorf("expected no-skills marker for skill-less agent, got:\n%s", out)
	}
	if strings.Contains(out, userName+" — member (human), role: \"reviewer\" — skills:") ||
		strings.Contains(out, userName+" — member (human), role: \"reviewer\" — no skills") {
		t.Errorf("human member must not render a skills segment, got:\n%s", out)
	}
}

// TestBuildSquadLeaderBriefing_OnlyLeader is the regression guard for the
// "empty squad" wording: a squad that genuinely has no other member must
// still say so, and must not be confused with the unavailable state below.
func TestBuildSquadLeaderBriefing_OnlyLeader(t *testing.T) {
	ctx := context.Background()
	leaderID, _ := seededLeaderAgent(t)
	squad := seedSquadForBriefing(t, leaderID, "Solo Squad", "")

	out := buildSquadLeaderBriefing(ctx, testHandler.Queries, squad, true, leaderNoWorkflow, false)
	if !strings.Contains(out, "Members: (none — you are the only member of this squad)") {
		t.Errorf("expected lone-leader fallback line, got:\n%s", out)
	}
	if strings.Contains(out, "Members: (unavailable") {
		t.Errorf("a readable empty member list must not render as unavailable, got:\n%s", out)
	}
	if strings.Contains(out, "Members not listed:") {
		t.Errorf("an empty squad has no skipped members to report, got:\n%s", out)
	}
	// No user instructions → no Squad Instructions section.
	if strings.Contains(out, "## Squad Instructions") {
		t.Errorf("expected no Squad Instructions section when empty, got:\n%s", out)
	}
}

// TestBuildSquadLeaderBriefing_SkipsArchivedAgent pins the difference between
// "this member is gone" and "this member is not in the list you were given".
// The archived agent is dropped from the rows, but its absence is counted out
// loud; before this, the leader saw an empty roster section and concluded the
// squad had nobody to delegate to.
func TestBuildSquadLeaderBriefing_SkipsArchivedAgent(t *testing.T) {
	ctx := context.Background()
	leaderID, _ := seededLeaderAgent(t)
	squad := seedSquadForBriefing(t, leaderID, "Archive Squad", "")

	archived := createHandlerTestAgent(t, "Retired Bot", []byte("[]"))
	addAgentMember(t, squad.ID, archived, "")
	if _, err := testPool.Exec(ctx,
		`UPDATE agent SET archived_at = now(), archived_by = $1 WHERE id = $2`,
		testUserID, archived,
	); err != nil {
		t.Fatalf("archive agent: %v", err)
	}

	out := buildSquadLeaderBriefing(ctx, testHandler.Queries, squad, true, leaderNoWorkflow, false)
	if strings.Contains(out, "Retired Bot") {
		t.Errorf("archived agent should not appear in roster:\n%s", out)
	}
	if strings.Contains(out, archived) {
		t.Errorf("archived agent UUID should not appear in roster:\n%s", out)
	}
	if !strings.Contains(out, "Members not listed: 1 archived") {
		t.Errorf("archived member must be counted in the not-listed note, got:\n%s", out)
	}
	if strings.Contains(out, "Members: (none") {
		t.Errorf("a squad with one archived member must not read as empty, got:\n%s", out)
	}
}

// failingSquadMemberLookupDBTX fails only the squad member list query, so a
// test can drive the briefing through a member read error without taking down
// the agent/user lookups around it.
type failingSquadMemberLookupDBTX struct {
	db.DBTX
}

func (f failingSquadMemberLookupDBTX) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "FROM squad_member WHERE squad_id") {
		return nil, errors.New("simulated squad_member read failure")
	}
	return f.DBTX.Query(ctx, sql, args...)
}

// TestBuildSquadLeaderBriefing_MemberReadFailureIsUnavailable is the guard for
// P2: a failed ListSquadMembers used to be swallowed into "no members", which
// reads to the leader as "my squad has nobody" — the exact wrong conclusion.
func TestBuildSquadLeaderBriefing_MemberReadFailureIsUnavailable(t *testing.T) {
	ctx := context.Background()
	leaderID, _ := seededLeaderAgent(t)
	squad := seedSquadForBriefing(t, leaderID, "Unreadable Squad", "")

	helper := createHandlerTestAgent(t, "Unreachable Helper", []byte("[]"))
	addAgentMember(t, squad.ID, helper, "")

	queries := db.New(failingSquadMemberLookupDBTX{DBTX: testPool})
	out := buildSquadLeaderBriefing(ctx, queries, squad, true, leaderNoWorkflow, false)
	if !strings.Contains(out, "Members: (unavailable") {
		t.Errorf("expected the unavailable member line, got:\n%s", out)
	}
	if strings.Contains(out, "Members: (none") {
		t.Errorf("a failed member read must never render as an empty squad, got:\n%s", out)
	}
	if !strings.Contains(out, "could not be loaded this turn") {
		t.Errorf("unavailable line must tell the leader the squad is not empty, got:\n%s", out)
	}
	// The leader has nobody to wait for: this turn dispatched no member, so
	// the fix must give it an action, not a later wake that never comes.
	if !strings.Contains(out, "Do not wait for a later wake") || !strings.Contains(out, "record this outcome as failed") {
		t.Errorf("unavailable line must give this turn an action, got:\n%s", out)
	}
	if strings.Contains(out, "retry after the next wake") {
		t.Errorf("an unavailable roster has no member left to wake the leader, got:\n%s", out)
	}
}

// TestBuildSquadMemberBriefing_MemberReadFailureIsUnavailable keeps the member
// seat's unavailable branch alive: without it the member reads a failed member
// read as "nobody to hand off to" and the leader is never woken.
func TestBuildSquadMemberBriefing_MemberReadFailureIsUnavailable(t *testing.T) {
	ctx := context.Background()
	leaderID, _ := seededLeaderAgent(t)
	squad := seedSquadForBriefing(t, leaderID, "Unreadable Member Squad", "")

	helper := createHandlerTestAgent(t, "Blind Member", []byte("[]"))
	addAgentMember(t, squad.ID, helper, "implementer")
	self, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(helper))
	if err != nil {
		t.Fatalf("load member agent: %v", err)
	}

	queries := db.New(failingSquadMemberLookupDBTX{DBTX: testPool})
	out := buildSquadMemberBriefing(ctx, queries, squad, self)
	if !strings.Contains(out, "Other members: (unavailable") {
		t.Errorf("expected the unavailable member line, got:\n%s", out)
	}
	if strings.Contains(out, "Other members: (none)") {
		t.Errorf("a failed member read must never render as nobody to hand off to, got:\n%s", out)
	}
	// Direct-mode members cannot name an owner when the list is missing: the
	// brief has to say the reply itself is the signal.
	if !strings.Contains(out, "without naming a next owner") || !strings.Contains(out, "say which capability is missing") {
		t.Errorf("unavailable member line must leave the reply as the wake, got:\n%s", out)
	}
}

// TestBuildSquadMemberBriefing_SkippedMemberIsCounted is the same guard for
// the other silent path: the only other member is archived, so the member
// seat renders no rows. That must be counted, never rendered as "(none)".
func TestBuildSquadMemberBriefing_SkippedMemberIsCounted(t *testing.T) {
	ctx := context.Background()
	leaderID, _ := seededLeaderAgent(t)
	squad := seedSquadForBriefing(t, leaderID, "Archived Member Squad", "")

	selfID := createHandlerTestAgent(t, "Lone Member", []byte("[]"))
	addAgentMember(t, squad.ID, selfID, "")
	archived := createHandlerTestAgent(t, "Retired Teammate", []byte("[]"))
	addAgentMember(t, squad.ID, archived, "")
	if _, err := testPool.Exec(ctx,
		`UPDATE agent SET archived_at = now(), archived_by = $1 WHERE id = $2`,
		testUserID, archived,
	); err != nil {
		t.Fatalf("archive agent: %v", err)
	}
	self, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(selfID))
	if err != nil {
		t.Fatalf("load member agent: %v", err)
	}

	out := buildSquadMemberBriefing(ctx, testHandler.Queries, squad, self)
	if strings.Contains(out, "Other members: (none)") {
		t.Errorf("a squad whose only other member is archived must not read as empty, got:\n%s", out)
	}
	if !strings.Contains(out, "could not be listed") {
		t.Errorf("skipped member must be counted out loud, got:\n%s", out)
	}
	if strings.Contains(out, "Retired Teammate") || strings.Contains(out, archived) {
		t.Errorf("archived member must not be named or mentioned, got:\n%s", out)
	}
}

// TestBuildSquadLeaderBriefing_MentionsRoundTrip is the contract test
// guaranteeing every roster mention is copyable inline code: the briefing
// itself must not trigger ParseMentions, but pasting the unwrapped syntax
// must round-trip to its (type, id). If this ever breaks, the leader's
// dispatch comments will silently fail to trigger anyone.
func TestBuildSquadLeaderBriefing_MentionsRoundTrip(t *testing.T) {
	ctx := context.Background()
	leaderID, leaderName := seededLeaderAgent(t)
	squad := seedSquadForBriefing(t, leaderID, "Mention Round Trip", "")

	helper := createHandlerTestAgent(t, "Round Trip Bot", []byte("[]"))
	addAgentMember(t, squad.ID, helper, "")

	memberRowID, userID, userName := seededHumanMember(t)
	_ = memberRowID
	addHumanMember(t, squad.ID, userID, "")

	out := buildSquadLeaderBriefing(ctx, testHandler.Queries, squad, true, leaderNoWorkflow, false)
	if triggered := util.ParseMentions(out); len(triggered) != 0 {
		t.Errorf("briefing code examples must not trigger ParseMentions, got %#v", triggered)
	}

	wants := []struct {
		id, kind, name string
	}{
		{leaderID, "agent", leaderName},
		{helper, "agent", "Round Trip Bot"},
		{userID, "member", userName},
	}
	for _, w := range wants {
		md := formatMention(w.name, w.kind, w.id)
		if !strings.Contains(out, "`"+md+"`") {
			t.Errorf("expected copyable inline-code mention %s in roster:\n%s", md, out)
		}
		pasted := util.ParseMentions(md)
		if len(pasted) != 1 || pasted[0].Type != w.kind || pasted[0].ID != w.id {
			t.Errorf("pasted %s mention for id %s = %#v, want [{Type:%s ID:%s}]", w.kind, w.id, pasted, w.kind, w.id)
		}
	}
}

// claimAndDecodeAgent runs ClaimTaskByRuntime for the given runtime and
// returns the agent block of the response. Fails the test on non-200.
func claimAndDecodeAgent(t *testing.T, runtimeID string) *TaskAgentData {
	t.Helper()
	// Claims require an online runtime, and other tests may leave the shared
	// TestMain runtime offline, so make sure it is online first.
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent_runtime SET status = 'online', last_seen_at = now() WHERE id = $1`, runtimeID,
	); err != nil {
		t.Fatalf("refresh runtime heartbeat: %v", err)
	}
	w := httptest.NewRecorder()
	req := newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/claim", nil)
	req = withURLParam(req, "runtimeId", runtimeID)
	testHandler.ClaimTaskByRuntime(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ClaimTaskByRuntime: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Task *struct {
			Agent *TaskAgentData `json:"agent"`
		} `json:"task"`
	}
	body := w.Body.String()
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Task == nil || resp.Task.Agent == nil {
		t.Fatalf("expected task.agent in response, got: %s", body)
	}
	return resp.Task.Agent
}

// queueSquadIssueTaskFor creates an issue assigned to the squad and a queued
// task for the given (agentID, runtimeID). Returns the issue + task IDs.
func queueSquadIssueTaskFor(t *testing.T, squadID, agentID, runtimeID string, issueNumber int) (issueID, taskID string) {
	t.Helper()
	ctx := context.Background()
	if err := testPool.QueryRow(ctx, `
INSERT INTO issue (
workspace_id, title, status, priority, creator_id, creator_type,
assignee_type, assignee_id, number, position
) VALUES ($1, 'Squad briefing claim test', 'todo', 'medium', $2, 'member',
'squad', $3, $4, 0)
RETURNING id
`, testWorkspaceID, testUserID, squadID, issueNumber).Scan(&issueID); err != nil {
		t.Fatalf("create squad-assigned issue: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(ctx, `DELETE FROM issue WHERE id = $1`, issueID) })

	if err := testPool.QueryRow(ctx, `
INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, priority, is_leader_task, squad_id)
VALUES ($1, $2, $3, 'queued', 0,
        ($1::uuid = (SELECT leader_id FROM squad WHERE id = $4::uuid)),
        $4::uuid)
RETURNING id
`, agentID, runtimeID, issueID, squadID).Scan(&taskID); err != nil {
		t.Fatalf("queue task: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE id = $1`, taskID) })
	return
}

// TestClaimTask_LeaderGetsBriefing — when the squad leader claims a task on
// a squad-assigned issue, the response's agent.instructions must include
// the Operating Protocol + Roster + user instructions.
func TestClaimTask_LeaderGetsBriefing(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	var leaderID, runtimeID string
	if err := testPool.QueryRow(ctx,
		`SELECT id, runtime_id FROM agent WHERE workspace_id = $1 ORDER BY created_at ASC LIMIT 1`,
		testWorkspaceID,
	).Scan(&leaderID, &runtimeID); err != nil {
		t.Fatalf("get leader agent: %v", err)
	}

	squad := seedSquadForBriefing(t, leaderID, "Briefing Claim Squad", "Be terse.")

	helper := createHandlerTestAgent(t, "Briefing Helper", []byte("[]"))
	addAgentMember(t, squad.ID, helper, "implementer")

	queueSquadIssueTaskFor(t, util.UUIDToString(squad.ID), leaderID, runtimeID, 95001)

	agent := claimAndDecodeAgent(t, runtimeID)
	for _, want := range []string{
		"## Squad Operating Protocol",
		"## Squad Roster",
		"Leader (you):",
		"## Squad Instructions (Briefing Claim Squad)",
		"Be terse.",
		"`[@Briefing Helper](mention://agent/" + helper + ")`",
	} {
		if !strings.Contains(agent.Instructions, want) {
			t.Errorf("expected agent.instructions to contain %q\n--- instructions ---\n%s", want, agent.Instructions)
		}
	}
}

// TestClaimTask_NonLeaderGetsNoBriefing — when a non-leader squad member
// claims a task on a squad-assigned issue, NO briefing is injected.
func TestClaimTask_NonLeaderGetsNoBriefing(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	var leaderID string
	if err := testPool.QueryRow(ctx,
		`SELECT id FROM agent WHERE workspace_id = $1 ORDER BY created_at ASC LIMIT 1`,
		testWorkspaceID,
	).Scan(&leaderID); err != nil {
		t.Fatalf("get leader agent: %v", err)
	}

	squad := seedSquadForBriefing(t, leaderID, "Non-Leader Squad", "Squad guidance.")

	// Create a second agent (NOT the leader) with its own runtime so the
	// claim path picks its task without ambiguity.
	helperID := createHandlerTestAgent(t, "Non Leader Helper", []byte("[]"))
	addAgentMember(t, squad.ID, helperID, "")
	var helperRuntime string
	if err := testPool.QueryRow(ctx,
		`SELECT runtime_id FROM agent WHERE id = $1`, helperID,
	).Scan(&helperRuntime); err != nil {
		t.Fatalf("get helper runtime: %v", err)
	}

	queueSquadIssueTaskFor(t, util.UUIDToString(squad.ID), helperID, helperRuntime, 95002)

	agent := claimAndDecodeAgent(t, helperRuntime)
	for _, mustNot := range []string{
		"Squad Operating Protocol",
		"Squad Roster",
		"Squad Instructions (Non-Leader Squad)",
	} {
		if strings.Contains(agent.Instructions, mustNot) {
			t.Errorf("non-leader claim should NOT contain %q\n--- instructions ---\n%s", mustNot, agent.Instructions)
		}
	}
}

// Avoid "imported and not used: pgtype" if helpers above are the only users.
var _ pgtype.UUID
