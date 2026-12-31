package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// implicitRefusalFixture is an issue assigned to an agent, with a comment by
// that agent to reply to. The two implicit routes both lead to it.
type implicitRefusalFixture struct {
	agentID, issueID, parentID string
}

// newImplicitRefusalFixture creates the agent for ownerID. listed users get a
// "Specific members" entry; "workspace" opens it to everyone.
func newImplicitRefusalFixture(t *testing.T, ownerID string, listed ...string) implicitRefusalFixture {
	t.Helper()
	cols := testutil.Cols{"owner_id": ownerID}
	if len(listed) > 0 {
		cols["permission_mode"] = "public_to"
	}
	f := implicitRefusalFixture{agentID: dbfx.Agent(t, "Implicit route agent", testRuntimeID, cols)}
	for _, target := range listed {
		targetType, targetID := "member", target
		if target == "workspace" {
			targetType, targetID = "workspace", testWorkspaceID
		}
		dbfx.Exec(t, `INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1, $2, $3)`, f.agentID, targetType, targetID)
	}
	dbfx.Cleanup(t, `DELETE FROM agent_invocation_target WHERE agent_id = $1`, f.agentID)
	f.issueID = createCommentTriggerPreviewIssue(t, "Implicit route issue", "agent", f.agentID)
	f.parentID = dbfx.Comment(t, f.issueID, "Here is my plan.", testutil.Cols{"author_type": "agent", "author_id": f.agentID})
	return f
}

func (f implicitRefusalFixture) preview(t *testing.T, userID string, body map[string]any) CommentTriggerPreviewResponse {
	t.Helper()
	var got CommentTriggerPreviewResponse
	req := withURLParam(newRequestAs(userID, http.MethodPost, "/api/issues/"+f.issueID+"/comments/trigger-preview", body), "id", f.issueID)
	testutil.Call(t, testHandler.PreviewCommentTriggers, req).Want(http.StatusOK).JSON(&got)
	return got
}

func (f implicitRefusalFixture) create(t *testing.T, userID string, body map[string]any) CommentResponse {
	t.Helper()
	var got CommentResponse
	req := withURLParam(newRequestAs(userID, http.MethodPost, "/api/issues/"+f.issueID+"/comments", body), "id", f.issueID)
	testutil.Call(t, testHandler.CreateComment, req).Want(http.StatusCreated).JSON(&got)
	return got
}

func (f implicitRefusalFixture) edit(t *testing.T, userID, commentID, content string) CommentResponse {
	t.Helper()
	var got CommentResponse
	req := withURLParam(newRequestAs(userID, http.MethodPut, "/api/comments/"+commentID, map[string]any{"content": content}), "commentId", commentID)
	testutil.Call(t, testHandler.UpdateComment, req).Want(http.StatusOK).JSON(&got)
	return got
}

func (f implicitRefusalFixture) wantNoSideEffects(t *testing.T) {
	t.Helper()
	var tasks, notices int
	dbfx.QueryRow(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, f.issueID).Scan(&tasks)
	dbfx.QueryRow(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND author_type = 'system'`, f.issueID).Scan(&notices)
	if tasks != 0 || notices != 0 {
		t.Fatalf("tasks = %d, system comments = %d, want neither", tasks, notices)
	}
}

// GH #13117: a comment that names no agent, from a member who may not invoke
// the one it would reach, said nothing before or after sending.
func TestCommentImplicitRefusal(t *testing.T) {
	owner := seedSecurityTestOwner(t, "implicit-owner")
	member := seedSecurityTestOwner(t, "implicit-member")
	for _, tc := range []struct {
		name, author string
		listed       []string
	}{
		{"plain member, private agent", member, nil},
		{"plain member, not on the agent's list", member, []string{owner}},
		{"workspace owner, private agent", testUserID, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newImplicitRefusalFixture(t, owner, tc.listed...)
			for _, route := range []struct {
				source commentAgentTriggerSource
				body   map[string]any
			}{
				{commentTriggerSourceIssueAssignee, map[string]any{"content": "Is this still running?"}},
				{commentTriggerSourceThreadParent, map[string]any{"content": "Please continue.", "parent_id": f.parentID}},
			} {
				want := CommentTriggerOutcome{
					TargetType: "agent", TargetID: f.agentID,
					Status: DispatchBlocked, ReasonCode: ReasonInvocationNotAllowed, Source: route.source,
				}
				check := func(step string, got []CommentTriggerOutcome) {
					t.Helper()
					if len(got) != 1 || got[0] != want {
						t.Fatalf("%s %s = %+v, want [%+v]", route.source, step, got, want)
					}
				}
				preview := f.preview(t, tc.author, route.body)
				if len(preview.Agents) != 0 {
					t.Fatalf("%s preview agents = %+v, want none", route.source, preview.Agents)
				}
				check("preview", preview.Blocked)
				created := f.create(t, tc.author, route.body)
				check("create", created.TriggerOutcomes)
				if !created.NoAgentRoute {
					t.Fatalf("%s create lost no_agent_route", route.source)
				}
				check("edit", f.edit(t, tc.author, created.ID, "Reworded.").TriggerOutcomes)
			}
			f.wantNoSideEffects(t)
		})
	}
}

// Whoever may invoke the agent starts it as before, with nothing to warn about.
func TestCommentImplicitRefusalSparesAllowedAuthors(t *testing.T) {
	owner := seedSecurityTestOwner(t, "implicit-allowed-owner")
	member := seedSecurityTestOwner(t, "implicit-allowed-member")
	for _, tc := range []struct {
		name, author string
		listed       []string
	}{
		{"agent owner", owner, nil},
		{"listed member", member, []string{member}},
		{"workspace-wide agent", member, []string{"workspace"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newImplicitRefusalFixture(t, owner, tc.listed...)
			for _, body := range []map[string]any{
				{"content": "Is this still running?"},
				{"content": "Please continue.", "parent_id": f.parentID},
			} {
				preview := f.preview(t, tc.author, body)
				requirePreviewAgents(t, preview, f.agentID)
				if len(preview.Blocked) != 0 {
					t.Fatalf("blocked = %+v, want none", preview.Blocked)
				}
			}
			if got := f.create(t, tc.author, map[string]any{"content": "Go on."}); len(got.TriggerOutcomes) != 0 {
				t.Fatalf("trigger_outcomes = %+v, want none", got.TriggerOutcomes)
			}
			if n := queuedTaskCountForAgentIssue(t, f.issueID, f.agentID); n != 1 {
				t.Fatalf("queued tasks = %d, want 1", n)
			}
		})
	}
}

// A guest starts no agent, whatever its access, so the response must neither
// warn on every comment nor differ between an open agent and a private one.
func TestCommentImplicitRefusalSkipsGuests(t *testing.T) {
	g := newGuestFixture(t)
	for name, listed := range map[string][]string{"private agent": nil, "workspace-wide agent": {"workspace"}} {
		t.Run(name, func(t *testing.T) {
			f := newImplicitRefusalFixture(t, testUserID, listed...)
			dbfx.Exec(t, `UPDATE issue SET project_id = $1 WHERE id = $2`, g.shared, f.issueID)
			for _, body := range []map[string]any{
				{"content": "Any news?"},
				{"content": "Thanks.", "parent_id": f.parentID},
			} {
				created := f.create(t, g.guest, body)
				edited := f.edit(t, g.guest, created.ID, "Reworded.")
				if len(created.TriggerOutcomes) != 0 || len(edited.TriggerOutcomes) != 0 {
					t.Fatalf("guest outcomes: create = %+v, edit = %+v, want none", created.TriggerOutcomes, edited.TriggerOutcomes)
				}
			}
			f.wantNoSideEffects(t)
		})
	}
}
