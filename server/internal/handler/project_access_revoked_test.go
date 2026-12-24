package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Whoever loses a project is told so directly: they are no longer among the
// people its own events go to.
func TestLosingAProjectIsAnnouncedToThoseWhoLostIt(t *testing.T) {
	h := *testHandler
	h.Bus = events.New()
	told := map[string]int{}
	h.Bus.Subscribe(protocol.EventProjectAccessRevoked, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		if e.WorkspaceID != testWorkspaceID || e.MemberPrivateUserID == "" || len(payload) != 1 || payload["project_id"] == "" {
			t.Errorf("event = %+v, want a private one naming only the project", e)
		}
		told[e.MemberPrivateUserID]++
	})
	stays := createPlainMember(t, uuid.NewString()+"@example.com")
	leaves := createPlainMember(t, uuid.NewString()+"@example.com")
	guest := createPlainMember(t, uuid.NewString()+"@example.com")
	dbfx.Exec(t, `UPDATE member SET role = 'guest' WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, guest)
	remove := func(projectID, userID string) {
		t.Helper()
		req := withURLParams(newRequest(http.MethodDelete, "/api/projects/"+projectID+"/members/"+userID, nil), "id", projectID, "userId", userID)
		testutil.Call(t, h.RemoveProjectMember, req).Want(http.StatusNoContent)
	}

	open := dbfx.Project(t, "Announce open")
	addProjectMemberRow(t, open, leaves)
	remove(open, leaves)
	if len(told) != 0 {
		t.Fatalf("leaving a project everyone sees told %v", told)
	}

	for _, body := range []map[string]any{
		{"visibility": projectaccess.VisibilityPrivate, "member_ids": []string{stays}},
		{"visibility": projectaccess.VisibilityPrivate, "member_ids": []string{stays}, "lead_type": "member", "lead_id": testUserID},
	} {
		clear(told)
		projectID := dbfx.Project(t, "Announce private")
		dbfx.Cleanup(t, `DELETE FROM project_member WHERE project_id = $1`, projectID)
		testutil.Call(t, h.UpdateProject, withURLParam(newRequest(http.MethodPut, "/api/projects/"+projectID, body), "id", projectID)).Want(http.StatusOK)
		if told[leaves] != 1 || told[stays] != 0 || told[testUserID] != 0 || told[guest] != 0 {
			t.Fatalf("making it private told %v, want %s and not its members or guests", told, leaves)
		}
		clear(told)
		remove(projectID, stays)
		if len(told) != 1 || told[stays] != 1 {
			t.Fatalf("removing %s told %v", stays, told)
		}
	}
}

type projectReadFailureDB struct{ dbExecutor }

func (d projectReadFailureDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.HasPrefix(sql, "-- name: GetProjectInWorkspace ") {
		return issueCountFailureRow{}
	}
	return d.dbExecutor.QueryRow(ctx, sql, args...)
}

// Clients drop a project on a 404, so a failed read must not answer with one.
func TestGetProjectFailedReadIsNotAMissingProject(t *testing.T) {
	projectID := dbfx.Project(t, "Failed read")
	h := *testHandler
	h.Queries = db.New(projectReadFailureDB{testPool})
	get := func(h *Handler) *testutil.Response {
		return testutil.Call(t, h.GetProject, withURLParam(newRequest(http.MethodGet, "/api/projects/"+projectID, nil), "id", projectID))
	}
	get(testHandler).Want(http.StatusOK)
	if body := get(&h).Want(http.StatusInternalServerError).Map(); body["error"] != "failed to load project" {
		t.Fatalf("failed read = %v", body)
	}
	dbfx.Exec(t, `DELETE FROM project WHERE id = $1`, projectID)
	get(testHandler).Want(http.StatusNotFound)
}
