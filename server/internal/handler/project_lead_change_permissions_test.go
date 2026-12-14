package handler

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// The lead of an existing workspace-visible project decides who may switch
// its workflow (canManageProjectWorkflow), so it is not a field any member
// may set. Workspace owners and admins may change it, and so may the member
// who currently leads the project, to hand it on or step down. A project with
// no lead, or an agent lead, is changed by owners and admins only. Agent runs
// never change it. Choosing the lead of a new project stays open to whoever
// creates it.
func TestWorkspaceProjectLeadChangePermissions(t *testing.T) {
	marker := fmt.Sprintf("plc%d", time.Now().UnixNano())
	lead := createPlainMember(t, marker+"-lead@multica.test")
	other := createPlainMember(t, marker+"-other@multica.test")
	admin := createWorkspaceAdmin(t, marker+"-admin@multica.test")
	agent := dbfx.Agent(t, marker+" agent", testRuntimeID)

	for _, tc := range []struct {
		name    string
		initial string // "lead", "none" or "agent"
		actor   string // "lead", "other", "admin", "owner"
		body    map[string]any
		want    int
	}{
		{"member takes another member's project", "lead", "other", map[string]any{"lead_type": "member", "lead_id": "$other"}, http.StatusForbidden},
		{"member hands another member's project to an agent", "lead", "other", map[string]any{"lead_type": "agent", "lead_id": "$agent"}, http.StatusForbidden},
		{"member clears another member's lead", "lead", "other", map[string]any{"lead_type": nil, "lead_id": nil}, http.StatusForbidden},
		{"member changes only lead_id", "lead", "other", map[string]any{"lead_id": "$other"}, http.StatusForbidden},
		{"member appoints themselves to a project with no lead", "none", "other", map[string]any{"lead_type": "member", "lead_id": "$other"}, http.StatusForbidden},
		{"member replaces an agent lead", "agent", "other", map[string]any{"lead_type": "member", "lead_id": "$other"}, http.StatusForbidden},
		{"lead hands the project on", "lead", "lead", map[string]any{"lead_type": "member", "lead_id": "$other"}, http.StatusOK},
		{"lead hands the project to an agent", "lead", "lead", map[string]any{"lead_type": "agent", "lead_id": "$agent"}, http.StatusOK},
		{"lead steps down", "lead", "lead", map[string]any{"lead_type": nil, "lead_id": nil}, http.StatusOK},
		{"admin changes the lead", "lead", "admin", map[string]any{"lead_type": "member", "lead_id": "$other"}, http.StatusOK},
		{"admin leads a project with no lead", "none", "admin", map[string]any{"lead_type": "member", "lead_id": "$admin"}, http.StatusOK},
		{"owner replaces an agent lead", "agent", "owner", map[string]any{"lead_type": "member", "lead_id": "$lead"}, http.StatusOK},
		{"member edits another field", "lead", "other", map[string]any{"title": marker + " renamed"}, http.StatusOK},
		{"member sends the lead unchanged", "lead", "other", map[string]any{"lead_type": "member", "lead_id": "$lead", "title": marker + " same lead"}, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ids := map[string]string{"$lead": lead, "$other": other, "$admin": admin, "$agent": agent}
			actors := map[string]string{"lead": lead, "other": other, "admin": admin, "owner": testUserID}
			projectID := dbfx.Project(t, marker+" "+tc.name)
			switch tc.initial {
			case "lead":
				dbfx.Exec(t, `UPDATE project SET lead_type = 'member', lead_id = $1 WHERE id = $2`, lead, projectID)
			case "agent":
				dbfx.Exec(t, `UPDATE project SET lead_type = 'agent', lead_id = $1 WHERE id = $2`, agent, projectID)
			}
			before := projectLeadRef(t, projectID)
			body := map[string]any{}
			for k, v := range tc.body {
				if s, ok := v.(string); ok && ids[s] != "" {
					v = ids[s]
				}
				body[k] = v
			}
			updateProjectAs(t, actors[tc.actor], projectID, body).Want(tc.want)
			if tc.want != http.StatusOK && projectLeadRef(t, projectID) != before {
				t.Fatalf("refused update changed the lead from %q to %q", before, projectLeadRef(t, projectID))
			}
		})
	}
}

// Self-appointing used to make any member the lead, and with it someone who
// may switch the project's workflow. The workflow switch stays closed to them.
func TestSelfAppointedLeadCannotSwitchProjectWorkflow(t *testing.T) {
	marker := fmt.Sprintf("plw%d", time.Now().UnixNano())
	lead := createPlainMember(t, marker+"-lead@multica.test")
	other := createPlainMember(t, marker+"-other@multica.test")
	projectID := createWorkflowTestProject(t, marker+" workflow project")
	dbfx.Exec(t, `UPDATE project SET lead_type = 'member', lead_id = $1 WHERE id = $2`, lead, projectID)

	updateProjectAs(t, other, projectID, map[string]any{"lead_type": "member", "lead_id": other}).Want(http.StatusForbidden)
	req := withURLParam(asUser(workflowRequest("POST", "/api/projects/"+projectID+"/workflow", map[string]any{"workflow_id": nil, "dry_run": true}), other), "id", projectID)
	testutil.Call(t, testHandler.SetProjectWorkflow, req).Want(http.StatusForbidden)
}

// An agent run does not change the lead of an existing project, not even one
// its own human leads, and not on behalf of a workspace owner.
func TestAgentRunCannotChangeExistingProjectLead(t *testing.T) {
	marker := fmt.Sprintf("pla%d", time.Now().UnixNano())
	lead := createPlainMember(t, marker+"-lead@multica.test")
	for _, human := range []string{"lead", "owner"} {
		t.Run(human, func(t *testing.T) {
			userID := lead
			if human == "owner" {
				userID = testUserID
			}
			projectID := dbfx.Project(t, marker+" agent "+human)
			dbfx.Exec(t, `UPDATE project SET lead_type = 'member', lead_id = $1 WHERE id = $2`, userID, projectID)
			agent := dbfx.Agent(t, marker+" "+human+" agent", testRuntimeID, testutil.Cols{"owner_id": userID})
			task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": testRuntimeID, "status": "running",
				"originator_user_id": userID, "accountable_user_id": userID})
			req := withURLParam(asUser(newRequest(http.MethodPut, "/api/projects/"+projectID, map[string]any{"lead_type": nil, "lead_id": nil}), userID), "id", projectID)
			req.Header.Set("X-Actor-Source", "task_token")
			req.Header.Set("X-Agent-ID", agent)
			req.Header.Set("X-Task-ID", task)
			testutil.Call(t, testHandler.UpdateProject, req).Want(http.StatusForbidden)
			if got := projectLeadRef(t, projectID); got != "member:"+userID {
				t.Fatalf("lead = %q after a refused agent update", got)
			}
		})
	}
}

// Whoever creates a project still picks its lead, anyone in the workspace.
func TestCreateProjectNamesAnyLead(t *testing.T) {
	marker := fmt.Sprintf("plcr%d", time.Now().UnixNano())
	creator := createPlainMember(t, marker+"-creator@multica.test")
	lead := createPlainMember(t, marker+"-lead@multica.test")
	req := asUser(newRequest(http.MethodPost, "/api/projects", map[string]any{"title": marker + " new", "lead_type": "member", "lead_id": lead}), creator)
	var created ProjectResponse
	testutil.Call(t, testHandler.CreateProject, req).Want(http.StatusCreated).JSON(&created)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM project WHERE id = $1`, created.ID)
	})
	if got := projectLeadRef(t, created.ID); got != "member:"+lead {
		t.Fatalf("new project lead = %q, want member:%s", got, lead)
	}
}

func projectLeadRef(t *testing.T, projectID string) string {
	t.Helper()
	var leadType, leadID *string
	if err := testPool.QueryRow(context.Background(),
		`SELECT lead_type, lead_id::text FROM project WHERE id = $1`, projectID).Scan(&leadType, &leadID); err != nil {
		t.Fatalf("load project lead: %v", err)
	}
	if leadType == nil || leadID == nil {
		return ""
	}
	return *leadType + ":" + *leadID
}
