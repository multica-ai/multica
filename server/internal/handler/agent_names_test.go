package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func listAgentNames(t *testing.T, userID string) map[string]map[string]any {
	t.Helper()
	var rows []map[string]any
	testutil.Call(t, testHandler.ListAgentNames, newRequestAs(userID, http.MethodGet, "/api/agent-names", nil)).
		Want(http.StatusOK).JSON(&rows)
	byID := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		byID[row["id"].(string)] = row
	}
	return byID
}

// A plain member cannot list another member's private agent, but reads what it
// wrote (#12377). The names endpoint gives that agent's name and avatar and
// nothing else, and leaves the directory as it was.
func TestListAgentNamesNamesPrivateAgentForPlainMember(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := newPrivateProjectFixture(t)
	runtimeID := dbfx.Runtime(t, "agent-names")
	agentID := dbfx.Agent(t, "Release Bot", runtimeID, testutil.Cols{
		"owner_id": f.insider, "avatar_url": "https://example.com/release-bot.png",
		"instructions": "secret instructions",
	})
	issueID := dbfx.Issue(t, "agent names")
	dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID, "status": "completed"})

	var listed []map[string]any
	testutil.Call(t, testHandler.ListAgents, newRequestAs(f.outsider, http.MethodGet, "/api/agents?include_archived=true", nil)).
		Want(http.StatusOK).JSON(&listed)
	for _, a := range listed {
		if a["id"] == agentID {
			t.Fatal("the private agent entered the member's agent directory")
		}
	}

	row := listAgentNames(t, f.outsider)[agentID]
	if row == nil || row["name"] != "Release Bot" || row["avatar_url"] != "https://example.com/release-bot.png" {
		t.Fatalf("row = %v, want Release Bot with its avatar", row)
	}
	fields := make([]string, 0, len(row))
	for k := range row {
		fields = append(fields, k)
	}
	sort.Strings(fields)
	if got := strings.Join(fields, ","); got != "avatar_url,id,name" {
		raw, _ := json.Marshal(row)
		t.Fatalf("fields = %s, want only avatar_url,id,name: %s", got, raw)
	}

	// Callers whose directory already has the agent get nothing here.
	if row := listAgentNames(t, f.insider)[agentID]; row != nil {
		t.Fatalf("the agent's owner got %v, want nothing", row)
	}
	if row := listAgentNames(t, testUserID)[agentID]; row != nil {
		t.Fatalf("the workspace owner got %v, want nothing", row)
	}
}

// An agent is named only when the member meets it in content they can read:
// its existence is otherwise private (MUL-5409), and so is what happens in a
// private project or a private doc.
func TestListAgentNamesOnlyMetAgents(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := newPrivateProjectFixture(t)
	runtimeID := dbfx.Runtime(t, "agent-names-met")
	openIssue := dbfx.Issue(t, "open")
	secretIssue := dbfx.Issue(t, "secret", testutil.Cols{"project_id": f.projectID})
	doc := func(visibility string, owner any) string {
		return dbfx.Insert(t, "doc", testutil.Cols{
			"workspace_id": testWorkspaceID, "visibility": visibility, "owner_id": owner,
			"created_by_type": "member", "created_by_id": f.insider,
			"updated_by_type": "member", "updated_by_id": f.insider,
		})
	}
	openDoc, secretDoc := doc("workspace", nil), doc("private", f.insider)

	// Every agent also has a run with no issue or doc, such as a chat, which is
	// no way of meeting it.
	type act func(t *testing.T, agentID, issueID, docID string)
	for _, tc := range []struct {
		name string
		act  act
	}{
		{"assignee", func(t *testing.T, agentID, issueID, _ string) {
			dbfx.Exec(t, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, issueID, agentID)
		}},
		{"run on the issue", func(t *testing.T, agentID, issueID, _ string) {
			dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})
		}},
		{"comment", func(t *testing.T, agentID, issueID, _ string) {
			dbfx.Comment(t, issueID, "hi", testutil.Cols{"author_type": "agent", "author_id": agentID})
		}},
		{"issue an autopilot created", func(t *testing.T, agentID, issueID, _ string) {
			dbfx.Exec(t, `UPDATE issue SET creator_type = 'agent', creator_id = $2, origin_type = 'autopilot' WHERE id = $1`, issueID, agentID)
		}},
		{"doc run", func(t *testing.T, agentID, _, docID string) {
			dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "doc_id": docID})
		}},
		{"doc comment", func(t *testing.T, agentID, _, docID string) {
			dbfx.Insert(t, "doc_comment", testutil.Cols{
				"workspace_id": testWorkspaceID, "doc_id": docID, "author_type": "agent", "author_id": agentID, "content": "hi",
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, side := range []struct {
				name, issueID, docID string
				outsider             bool
			}{
				{"readable", openIssue, openDoc, true},
				{"hidden", secretIssue, secretDoc, false},
			} {
				agentID := dbfx.Agent(t, tc.name+" "+side.name, runtimeID, testutil.Cols{"owner_id": testUserID})
				dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "status": "completed"})
				if listAgentNames(t, f.outsider)[agentID] != nil {
					t.Fatalf("%s: an agent met nowhere is named", side.name)
				}
				tc.act(t, agentID, side.issueID, side.docID)
				if got := listAgentNames(t, f.outsider)[agentID] != nil; got != side.outsider {
					t.Fatalf("%s: named to the member = %v, want %v", side.name, got, side.outsider)
				}
				if listAgentNames(t, f.insider)[agentID] == nil {
					t.Fatalf("%s: not named to the member who can read it", side.name)
				}
			}
		})
	}
}

// A deleted comment no longer shows who wrote it, so it names nobody either.
func TestListAgentNamesIgnoresDeletedComments(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := newPrivateProjectFixture(t)
	runtimeID := dbfx.Runtime(t, "agent-names-deleted")
	agentID := dbfx.Agent(t, "Deleted commenter", runtimeID, testutil.Cols{"owner_id": testUserID})
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "status": "completed"})
	commentID := dbfx.Comment(t, dbfx.Issue(t, "deleted comment"), "hi", testutil.Cols{"author_type": "agent", "author_id": agentID, "source_task_id": taskID})
	if listAgentNames(t, f.outsider)[agentID] == nil {
		t.Fatal("the comment's author is not named")
	}
	dbfx.Exec(t, `UPDATE comment SET deleted_at = now() WHERE id = $1`, commentID)
	if listAgentNames(t, f.outsider)[agentID] != nil {
		t.Fatal("a deleted comment still names its author")
	}
}

// A guest's agent list already holds the names it may see; the shell still
// asks for the rest, and gets an empty answer rather than a 403.
func TestAgentNamesIsEmptyForGuests(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/agent-names", nil)
	if middleware.GuestMayRequest(req) {
		t.Fatal("guests reach the handler")
	}
	rec := httptest.NewRecorder()
	middleware.RefuseGuest(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "[]" {
		t.Fatalf("guest answer = %d %s, want 200 []", rec.Code, rec.Body.String())
	}
}
