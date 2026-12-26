package handler

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestDeleteWorkspace_ClearsWorkspaceTablesBeforeTheWorkspaceRow proves
// teardown does the work of the <table>_workspace_id_fkey keys that migrations
// 908-935 dropped (MUL-11574): by the time it deletes the workspace row, it has
// already deleted every row of workspaceFencedTables that pointed at it, and
// detached the feedback.
//
// A BEFORE DELETE trigger on the workspace row checks those tables, so the
// test also holds on a database that still has the keys, where a cascade
// would otherwise hide a missed table. It is scoped to this test's workspace,
// so the rest of the suite is unaffected.
func TestDeleteWorkspace_ClearsWorkspaceTablesBeforeTheWorkspaceRow(t *testing.T) {
	ctx := context.Background()
	slug := "residue-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	wsID := dbfx.Workspace(t, "Workspace teardown residue", slug)
	fx := testutil.New(testPool, wsID, testUserID)
	seedEveryWorkspaceFencedTable(t, fx)

	var feedbackID string
	fx.QueryRow(t, `SELECT id FROM feedback WHERE workspace_id = $1`, wsID).Scan(&feedbackID)
	installWorkspaceResidueGuard(t, wsID)

	if err := testHandler.deleteWorkspaceData(ctx, parseUUID(wsID), testUserID); err != nil {
		t.Fatalf("delete workspace: %v", err)
	}

	if n := fx.Count(t, `SELECT count(*) FROM workspace WHERE id = $1`, wsID); n != 0 {
		t.Fatal("workspace still exists after teardown")
	}
	var feedbackWorkspace *string
	fx.QueryRow(t, `SELECT workspace_id::text FROM feedback WHERE id = $1`, feedbackID).Scan(&feedbackWorkspace)
	if feedbackWorkspace != nil {
		t.Fatalf("feedback workspace_id = %s, want NULL: teardown keeps feedback and detaches it", *feedbackWorkspace)
	}
}

func TestWorkspaceDeletionRemovesOnlyOwnedStageOrder(t *testing.T) {
	type stage struct {
		workspace, parent, first, second string
	}
	seed := func() stage {
		t.Helper()
		ws := dbfx.Workspace(t, "Stage order", "order-"+uuid.NewString())
		fx := testutil.New(testPool, ws, testUserID)
		fx.Member(t, ws, testUserID, "owner")
		parent := fx.Issue(t, "Parent")
		first := fx.Issue(t, "First", testutil.Cols{"parent_issue_id": parent, "stage": 1, "number": 10})
		second := fx.Issue(t, "Second", testutil.Cols{"parent_issue_id": parent, "stage": 1, "number": 20})
		req := newRequest(http.MethodPost, "/api/issues/"+second+"/stage-order", map[string]string{"before_id": first})
		req.Header.Set("X-Workspace-ID", ws)
		testutil.Call(t, testHandler.MoveStageSibling, withURLParam(req, "id", second)).Want(http.StatusNoContent)
		return stage{ws, parent, first, second}
	}
	checkOrder := func(s stage) {
		t.Helper()
		if n := dbfx.Count(t, `SELECT count(*) FROM issue_stage_order
			WHERE (issue_id = $1 AND slot = 20) OR (issue_id = $2 AND slot = 10)`, s.first, s.second); n != 2 {
			t.Fatalf("workspace %s: got %d matching stage slots, want 2", s.workspace, n)
		}
		req := newRequest(http.MethodGet, "/api/issues/children?stage_order=true&parent_ids="+s.parent, nil)
		req.Header.Set("X-Workspace-ID", s.workspace)
		var result struct {
			IDs []string `json:"stage_order"`
		}
		testutil.Call(t, testHandler.ListChildrenByParents, req).Want(http.StatusOK).JSON(&result)
		if want := []string{s.second, s.first}; !slices.Equal(result.IDs, want) {
			t.Fatalf("workspace %s: stage order %v, want %v", s.workspace, result.IDs, want)
		}
	}

	target, neighbor := seed(), seed()
	checkOrder(target)
	checkOrder(neighbor)
	req := newRequest(http.MethodDelete, "/api/workspaces/"+target.workspace, nil)
	req.Header.Set("X-Workspace-ID", target.workspace)
	testutil.Call(t, testHandler.DeleteWorkspace, withURLParam(req, "id", target.workspace)).Want(http.StatusNoContent)

	if dbfx.Count(t, "SELECT count(*) FROM workspace WHERE id = $1", target.workspace) != 0 ||
		dbfx.Count(t, "SELECT count(*) FROM issue WHERE workspace_id = $1", target.workspace) != 0 {
		t.Fatal("workspace or its issues survived deletion")
	}
	// Joining back to issue would hide orphaned slots once the children are gone.
	if n := dbfx.Count(t, "SELECT count(*) FROM issue_stage_order WHERE issue_id IN ($1, $2)", target.first, target.second); n != 0 {
		t.Fatalf("%d stage slots survived workspace deletion", n)
	}
	checkOrder(neighbor)
}

// TestDeleteWorkspaceByIDClearsWorkspaceTables proves the cleanup statement
// tests use in place of the dropped cascades leaves nothing behind in
// workspaceFencedTables and detaches the feedback, whether the workspace row is
// still there or something else already deleted it.
func TestDeleteWorkspaceByIDClearsWorkspaceTables(t *testing.T) {
	ctx := context.Background()
	for _, rowGone := range []bool{false, true} {
		t.Run(fmt.Sprintf("workspace row gone=%v", rowGone), func(t *testing.T) {
			slug := "ws-cleanup-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
			wsID := dbfx.Workspace(t, "Workspace cleanup helper", slug)
			fx := testutil.New(testPool, wsID, testUserID)
			seedEveryWorkspaceFencedTable(t, fx)
			var feedbackID string
			fx.QueryRow(t, `SELECT id FROM feedback WHERE workspace_id = $1`, wsID).Scan(&feedbackID)

			if rowGone {
				fx.Exec(t, `DELETE FROM workspace WHERE id = $1`, wsID)
			}
			if _, err := testPool.Exec(ctx, testutil.DeleteWorkspaceByID, wsID); err != nil {
				t.Fatalf("delete workspace: %v", err)
			}

			for _, table := range workspaceFencedTables {
				if n := fx.Count(t, fmt.Sprintf(`SELECT count(*) FROM %s WHERE workspace_id = $1`, table), wsID); n != 0 {
					t.Errorf("%s: %d row(s) still point at the deleted workspace", table, n)
				}
			}
			if n := fx.Count(t, `SELECT count(*) FROM workspace WHERE id = $1`, wsID); n != 0 {
				t.Error("workspace still exists")
			}
			if n := fx.Count(t, `SELECT count(*) FROM feedback WHERE id = $1 AND workspace_id IS NULL`, feedbackID); n != 1 {
				t.Error("feedback was deleted or not detached; the dropped key set its workspace_id to NULL")
			}
		})
	}
}

// installWorkspaceResidueGuard makes deleting wsID's workspace row fail, naming
// every table of workspaceFencedTables that still has a row pointing at it.
func installWorkspaceResidueGuard(t *testing.T, wsID string) {
	t.Helper()
	ctx := context.Background()
	name := "test_ws_residue_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]

	var checks strings.Builder
	for _, table := range workspaceFencedTables {
		fmt.Fprintf(&checks,
			"IF EXISTS (SELECT 1 FROM %[1]s WHERE workspace_id = OLD.id) THEN left_tables := left_tables || '%[1]s'::text; END IF;\n",
			table)
	}
	ddl := fmt.Sprintf(`
CREATE FUNCTION %[1]s() RETURNS trigger LANGUAGE plpgsql AS $fn$
DECLARE
    left_tables text[] := '{}';
BEGIN
%[2]s
    IF cardinality(left_tables) > 0 THEN
        RAISE EXCEPTION 'workspace row deleted while these tables still point at it: %%', array_to_string(left_tables, ', ');
    END IF;
    RETURN OLD;
END
$fn$;
CREATE TRIGGER %[1]s BEFORE DELETE ON workspace
FOR EACH ROW WHEN (OLD.id = '%[3]s'::uuid) EXECUTE FUNCTION %[1]s();
`, name, checks.String(), wsID)
	if err := testutil.ExecDDL(ctx, testPool, ddl); err != nil {
		t.Fatalf("install residue guard: %v", err)
	}
	t.Cleanup(func() {
		if err := testutil.ExecDDL(context.Background(), testPool,
			fmt.Sprintf("DROP TRIGGER IF EXISTS %[1]s ON workspace; DROP FUNCTION IF EXISTS %[1]s();", name)); err != nil {
			t.Errorf("drop residue guard: %v", err)
		}
	})
}

// seedEveryWorkspaceFencedTable writes at least one row into each table of
// workspaceFencedTables for fx's workspace. Rows that teardown reaches through
// an owner (an issue, a comment, an autopilot, a Lark installation) hang off
// one, and activity comes both with and without an issue.
func seedEveryWorkspaceFencedTable(t *testing.T, fx *testutil.Fixture) {
	t.Helper()
	ws, user := fx.WorkspaceID, fx.UserID
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]

	fx.Member(t, ws, user, "owner")
	runtimeID := fx.Runtime(t, "Residue runtime", testutil.Cols{"status": "offline"})
	agentID := fx.Agent(t, "Residue agent", runtimeID)
	issueID := fx.Issue(t, "Residue issue")
	commentID := fx.Comment(t, issueID, "Residue comment")
	projectID := fx.Insert(t, "project", testutil.Cols{"workspace_id": ws, "title": "Residue project"})
	autopilotID := fx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": ws, "title": "Residue autopilot", "assignee_id": agentID,
		"created_by_type": "member", "created_by_id": user,
	})
	triggerID := fx.Insert(t, "autopilot_trigger", testutil.Cols{"autopilot_id": autopilotID, "kind": "webhook"})
	taskID := fx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID, "status": "completed"})
	larkInstallationID := fx.Insert(t, "lark_installation", testutil.Cols{
		"workspace_id": ws, "agent_id": agentID, "app_id": "residue-" + suffix,
		"app_secret_encrypted": []byte("secret"), "bot_open_id": "ou_residue", "installer_user_id": user,
	})
	installation := int64(uuid.New().ID())

	rows := []struct {
		table string
		cols  testutil.Cols
	}{
		{"activity_log", testutil.Cols{"workspace_id": ws, "issue_id": issueID, "action": "created"}},
		{"activity_log", testutil.Cols{"workspace_id": ws, "action": "agent_env_revealed"}},
		{"attachment", testutil.Cols{
			"workspace_id": ws, "issue_id": issueID, "uploader_type": "member", "uploader_id": user,
			"filename": "residue.txt", "url": "https://example.com/residue.txt",
			"content_type": "text/plain", "size_bytes": 1,
		}},
		{"chat_session", testutil.Cols{"workspace_id": ws, "agent_id": agentID, "creator_id": user}},
		{"comment_reaction", testutil.Cols{
			"workspace_id": ws, "comment_id": commentID, "actor_type": "member", "actor_id": user, "emoji": "+1",
		}},
		{"daemon_token", testutil.Cols{
			"workspace_id": ws, "token_hash": "residue-" + suffix, "daemon_id": "residue-daemon",
			"expires_at": testutil.Raw("now() + interval '1 hour'"),
		}},
		{"feedback", testutil.Cols{"workspace_id": ws, "user_id": user, "message": "residue"}},
		{"github_installation", testutil.Cols{"workspace_id": ws, "installation_id": installation, "account_login": "residue"}},
		{"github_pull_request", testutil.Cols{
			"workspace_id": ws, "installation_id": installation, "repo_owner": "residue", "repo_name": "residue",
			"pr_number": 1, "title": "Residue", "state": "open", "html_url": "https://example.com/pr/1",
			"pr_created_at": testutil.Raw("now()"), "pr_updated_at": testutil.Raw("now()"),
		}},
		{"inbox_item", testutil.Cols{
			"workspace_id": ws, "issue_id": issueID, "recipient_type": "member", "recipient_id": user,
			"type": "mentioned", "title": "Residue",
		}},
		{"issue_label", testutil.Cols{"workspace_id": ws, "name": "residue", "color": "#000000"}},
		{"issue_reaction", testutil.Cols{
			"workspace_id": ws, "issue_id": issueID, "actor_type": "member", "actor_id": user, "emoji": "+1",
		}},
		{"notification_preference", testutil.Cols{"workspace_id": ws, "user_id": user}},
		{"pinned_item", testutil.Cols{"workspace_id": ws, "user_id": user, "item_type": "issue", "item_id": issueID}},
		{"project_resource", testutil.Cols{
			"workspace_id": ws, "project_id": projectID, "resource_type": "github_repo",
			"resource_ref": testutil.Raw(`'{"url": "https://github.com/example/residue"}'::jsonb`),
		}},
		{"skill", testutil.Cols{"workspace_id": ws, "name": "residue-skill"}},
		{"squad", testutil.Cols{"workspace_id": ws, "name": "Residue squad", "leader_id": agentID, "creator_id": user}},
		{"task_token", testutil.Cols{
			"workspace_id": ws, "token_hash": "residue-" + suffix, "task_id": taskID, "agent_id": agentID,
			"user_id": user, "expires_at": testutil.Raw("now() + interval '1 hour'"),
		}},
		{"webhook_delivery", testutil.Cols{
			"workspace_id": ws, "autopilot_id": autopilotID, "trigger_id": triggerID, "provider": "generic",
		}},
		{"workspace_invitation", testutil.Cols{
			"workspace_id": ws, "inviter_id": user, "invitee_email": "residue-" + suffix + "@example.com", "role": "member",
		}},
	}
	for _, row := range rows {
		fx.Insert(t, row.table, row.cols)
	}
	tokenHash := "residue-" + suffix
	fx.InsertNoID(t, "lark_binding_token", testutil.Cols{
		"workspace_id": ws, "token_hash": tokenHash, "installation_id": larkInstallationID,
		"lark_open_id": "ou_residue_user", "expires_at": testutil.Raw("now() + interval '10 minutes'"),
	}, "token_hash = $1", tokenHash)

	for _, table := range workspaceFencedTables {
		if fx.Count(t, fmt.Sprintf(`SELECT count(*) FROM %s WHERE workspace_id = $1`, table), ws) == 0 {
			t.Fatalf("seed left %s empty", table)
		}
	}
}
