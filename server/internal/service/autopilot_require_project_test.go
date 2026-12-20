package service

import (
	"testing"
)

// A create_issue autopilot with no project would file an issue outside any
// project. When the workspace requires a project the run is skipped with
// project_required and nothing is created; setting a project lets it run.
func TestAutopilotCreateIssueNeedsProjectWhenWorkspaceRequiresOne(t *testing.T) {
	fx, owner := newPrincipalFixture(t)
	agentID := fx.privateAgentOwnedBy(t, owner, "require-project")
	autopilotID, triggerID := fx.autopilotWithTrigger(t, agentID, owner, owner)
	fx.Exec(t, `UPDATE autopilot SET execution_mode = 'create_issue', issue_title_template = 'ap issue' WHERE id = $1`, autopilotID)
	fx.Exec(t, `UPDATE workspace SET settings = settings || '{"require_issue_project": true}'::jsonb WHERE id = $1`, fx.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM issue WHERE workspace_id = $1`, fx.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM agent_task_queue WHERE agent_id = $1`, agentID)

	run := fx.dispatch(t, autopilotID, triggerID)
	if run.Status != "skipped" || run.ReasonCode.String != "project_required" {
		t.Fatalf("dispatch = %q (%q), want skipped with project_required", run.Status, run.ReasonCode.String)
	}
	if n := fx.Count(t, `SELECT count(*) FROM issue WHERE workspace_id = $1`, fx.WorkspaceID); n != 0 {
		t.Fatalf("skipped dispatch still created %d issues", n)
	}

	projectID := fx.Project(t, "autopilot project")
	fx.Exec(t, `UPDATE autopilot SET project_id = $2 WHERE id = $1`, autopilotID, projectID)
	run = fx.dispatch(t, autopilotID, triggerID)
	if run.Status == "skipped" {
		t.Fatalf("dispatch with a project was skipped: %q", run.FailureReason.String)
	}
	if n := fx.Count(t, `SELECT count(*) FROM issue WHERE workspace_id = $1 AND project_id = $2`, fx.WorkspaceID, projectID); n != 1 {
		t.Fatalf("dispatch with a project created %d issues in it, want 1", n)
	}
}
