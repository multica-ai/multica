package handler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestSquadProtocolRulesForEveryLeader: these rules hold whatever the leader
// may do with the issue's status.
func TestSquadProtocolRulesForEveryLeader(t *testing.T) {
	for _, owns := range []bool{true, false} {
		for workflow := leaderNoWorkflow; workflow <= leaderWorkflowStepMoved; workflow++ {
			assertInstructions(t, squadOperatingProtocolFor(owns, workflow), []string{
				// The brief and the per-turn prompt refer to this heading.
				"## Squad Operating Protocol",
				"[@Name](mention://<type>/<UUID>)",
				// Delegation must not widen what people approved or leak chats.
				"never upgrade a suggestion into mandatory or user-approved scope",
				"never grant unapproved actions",
				"never copy private chat excerpts, private attachments",
				// A leader dispatches; it does not work around its members.
				"Do NOT do the implementation work yourself",
				// The one statement of the no_action rule (MUL-6984): silent in
				// comments, unless the record failed, and never an empty reply,
				// which some runtimes report as a failed turn (#12221).
				"multica squad activity <issue-id> <outcome> --reason",
				"posting NO comment at all",
				"holds only while the call succeeds",
				"does not mean an empty final reply",
			}, nil)
		}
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
		testPool.Exec(ctx, testutil.DeleteSquadByID, squadID)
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

// leaderBriefingForTest builds the leader briefing outside a project workflow.
func leaderBriefingForTest(t *testing.T, squad db.Squad, ownsIssueStatus, steer bool) string {
	t.Helper()
	out, err := buildSquadLeaderBriefing(t.Context(), testHandler.Queries, squad, ownsIssueStatus, leaderNoWorkflow, steer)
	if err != nil {
		t.Fatalf("build squad leader briefing: %v", err)
	}
	return out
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

// seededHumanMember returns the test fixture's human member in the workspace.
func seededHumanMember(t *testing.T) (userID, userName string) {
	t.Helper()
	if err := testPool.QueryRow(context.Background(), `
		SELECT u.id, u.name
		FROM member m JOIN "user" u ON u.id = m.user_id
		WHERE m.workspace_id = $1 ORDER BY m.created_at ASC LIMIT 1
	`, testWorkspaceID).Scan(&userID, &userName); err != nil {
		t.Fatalf("load seeded member: %v", err)
	}
	return
}

// TestBuildSquadLeaderBriefing_Roster: the leader routes by role and skills and
// pastes the mention of a row. The briefing itself must mention nobody, or
// reading it back would start every member.
func TestBuildSquadLeaderBriefing_Roster(t *testing.T) {
	leaderID, leaderName := seededLeaderAgent(t)
	squad := seedSquadForBriefing(t, leaderID, "Full Squad", "Always write tests.")
	skilled := createHandlerTestAgent(t, "Skilled Bot", []byte("[]"))
	addAgentMember(t, squad.ID, skilled, "backend")
	assignSkillToAgent(t, skilled, "statistical-analysis")
	assignSkillToAgent(t, skilled, "polars")
	plain := createHandlerTestAgent(t, "Plain Bot", []byte("[]"))
	addAgentMember(t, squad.ID, plain, "")
	userID, userName := seededHumanMember(t)
	addHumanMember(t, squad.ID, userID, "reviewer")

	out := leaderBriefingForTest(t, squad, true, false)
	assertInstructions(t, out, []string{"## Squad Roster", "## Squad Instructions (Full Squad) Always write tests."}, []string{"no other member"})
	if mentioned := util.ParseMentions(out); len(mentioned) != 0 {
		t.Errorf("the briefing itself mentions %#v", mentioned)
	}

	_, roster, _ := strings.Cut(out, "## Squad Roster")
	roster, _, _ = strings.Cut(roster, "## Squad Instructions")
	for _, member := range []struct{ name, kind, id, details string }{
		{leaderName, "agent", leaderID, ""},
		{"Skilled Bot", "agent", skilled, `role: "backend" — skills: polars, statistical-analysis`},
		{"Plain Bot", "agent", plain, "agent — no skills assigned"},
		{userName, "member", userID, `member (human), role: "reviewer" — ` + "`"}, // no skills segment
	} {
		mention := formatMention(member.name, member.kind, member.id)
		pasted := util.ParseMentions(mention)
		if len(pasted) != 1 || pasted[0].Type != member.kind || pasted[0].ID != member.id {
			t.Errorf("pasted %s = %#v, want one %s %s", mention, pasted, member.kind, member.id)
		}
		row := ""
		for line := range strings.Lines(roster) {
			if strings.Contains(line, "`"+mention+"`") {
				row = line
			}
		}
		if row == "" || !strings.Contains(row, member.details) {
			t.Errorf("row of %s = %q, want %q", member.name, row, member.details)
		}
	}

	solo := leaderBriefingForTest(t, seedSquadForBriefing(t, leaderID, "Solo Squad", ""), true, false)
	assertInstructions(t, solo, []string{"this squad has no other member you can delegate to"}, []string{"## Squad Instructions"})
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

// Only an archived agent is left besides the reader: both seats say nobody can
// take work, without naming the agent or claiming the squad has no other member.
func TestBuildSquadBriefing_SkipsArchivedAgent(t *testing.T) {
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

	out := leaderBriefingForTest(t, squad, true, false)
	self := createHandlerTestAgent(t, "Lone Member", []byte("[]"))
	addAgentMember(t, squad.ID, self, "")
	selfAgent, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(self))
	if err != nil {
		t.Fatalf("load member agent: %v", err)
	}
	memberOut, err := buildSquadMemberBriefing(ctx, testHandler.Queries, squad, selfAgent)
	if err != nil {
		t.Fatalf("build squad member briefing: %v", err)
	}

	for seat, tc := range map[string]struct{ brief, empty string }{
		"leader": {out, "Members: (none — this squad has no other member you can delegate to)"},
		"member": {memberOut, "Other members: (none you can hand off to)"},
	} {
		if !strings.Contains(tc.brief, tc.empty) {
			t.Errorf("%s briefing misses %q:\n%s", seat, tc.empty, tc.brief)
		}
		if strings.Contains(tc.brief, "Retired Bot") || strings.Contains(tc.brief, archived) {
			t.Errorf("%s briefing must not show the archived agent:\n%s", seat, tc.brief)
		}
	}
}

// A failed roster read is an error for both seats. It used to render as an
// empty or shortened roster, so the leader believed it had nobody to delegate
// to (GH #12787).
func TestBuildSquadBriefing_RosterReadFailureIsAnError(t *testing.T) {
	ctx := context.Background()
	leaderID, _ := seededLeaderAgent(t)
	squad := seedSquadForBriefing(t, leaderID, "Unreadable Squad", "")
	self := createHandlerTestAgent(t, "Reading Member", []byte("[]"))
	addAgentMember(t, squad.ID, self, "")
	addAgentMember(t, squad.ID, createHandlerTestAgent(t, "Unread Helper", []byte("[]")), "")
	userID, _ := seededHumanMember(t)
	addHumanMember(t, squad.ID, userID, "")
	selfAgent, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(self))
	if err != nil {
		t.Fatalf("load member agent: %v", err)
	}

	for _, query := range []string{"ListSquadMembers", "GetAgent", "GetUser"} {
		t.Run(query, func(t *testing.T) {
			readErr := errors.New("simulated read failure")
			q := db.New(failQueryDBTX{DBTX: testPool, failOn: "-- name: " + query + " :", err: readErr})
			if out, err := buildSquadLeaderBriefing(ctx, q, squad, true, leaderNoWorkflow, false); !errors.Is(err, readErr) || out != "" {
				t.Errorf("leader: err = %v, briefing = %q", err, out)
			}
			if out, err := buildSquadMemberBriefing(ctx, q, squad, selfAgent); !errors.Is(err, readErr) || out != "" {
				t.Errorf("member: err = %v, briefing = %q", err, out)
			}
		})
	}
}

// A member whose record is gone can never be read, so it is left out instead
// of failing every claim of the squad.
func TestBuildSquadLeaderBriefing_SkipsDeletedMember(t *testing.T) {
	leaderID, _ := seededLeaderAgent(t)
	squad := seedSquadForBriefing(t, leaderID, "Dangling Member Squad", "")
	helper := createHandlerTestAgent(t, "Remaining Helper", []byte("[]"))
	addAgentMember(t, squad.ID, helper, "")
	for _, memberType := range []string{"agent", "member"} {
		dbfx.SquadMember(t, util.UUIDToString(squad.ID), memberType, uuid.NewString())
	}

	_, roster, _ := strings.Cut(leaderBriefingForTest(t, squad, true, false), "\nMembers:\n")
	if strings.Count(roster, "mention://") != 1 || !strings.Contains(roster, "mention://agent/"+helper) {
		t.Errorf("roster must list only the remaining helper, got:\n%s", roster)
	}
}
