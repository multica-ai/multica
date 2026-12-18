package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TestPrivateIssueTaskCompletionPrivacy verifies with two live WebSocket
// accounts that private-project issue ownership is never exposed on
// workspace-wide task:completed / task:failed / task:cancelled broadcasts,
// while authorized creators and requesters still receive member-private
// task:owner_completed signals without opening issue detail.
func TestPrivateIssueTaskCompletionPrivacy(t *testing.T) {
	ctx := context.Background()
	fx := workspaceFixture(t)
	ownerID := fx.User(t, "Private project owner", "private-issue-owner@example.test")
	fx.Member(t, testWorkspaceID, ownerID, "member")
	outsiderID := fx.User(t, "Private project outsider", "private-issue-outsider@example.test")
	fx.Member(t, testWorkspaceID, outsiderID, "member")

	var agentID, runtimeID string
	if err := testPool.QueryRow(ctx,
		`SELECT id, runtime_id FROM agent WHERE workspace_id = $1 AND name = 'Integration Test Agent'`,
		testWorkspaceID).Scan(&agentID, &runtimeID); err != nil {
		t.Fatalf("load fixture agent: %v", err)
	}

	privateProjectID := fx.Project(t, "Private Star Attribution Project", testutil.Cols{"visibility": "private"})
	fx.InsertNoID(t, "project_member", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"project_id":   privateProjectID,
		"user_id":      ownerID,
	}, "project_id = $1 AND user_id = $2", privateProjectID, ownerID)

	memberIssueID := fx.Issue(t, "Private member issue", testutil.Cols{
		"project_id":    privateProjectID,
		"assignee_type": "agent",
		"assignee_id":   agentID,
		"creator_type":  "member",
		"creator_id":    ownerID,
		"status":        "in_progress",
	})
	agentRequestedIssueID := fx.Issue(t, "Private agent-created requested issue", testutil.Cols{
		"project_id":        privateProjectID,
		"assignee_type":     "agent",
		"assignee_id":       agentID,
		"creator_type":      "agent",
		"creator_id":        agentID,
		"requester_user_id": ownerID,
		"status":            "in_progress",
	})

	hub := realtime.NewHub()
	go hub.Run()
	bus := events.New()
	audience := newPrivateProjectAudience(db.New(testPool))
	registerListeners(bus, hub, audience)
	router, h := NewRouterWithOptions(testPool, hub, bus, analytics.NoopClient{}, nil, RouterOptions{})
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	ownerConn, _ := realtimeMembershipConn(t, server, ownerID, testWorkspaceID)
	outsiderConn, outsiderToken := realtimeMembershipConn(t, server, outsiderID, testWorkspaceID)

	// Confirm the outsider genuinely cannot read the private issue over HTTP.
	req, err := http.NewRequest(http.MethodGet, server.URL+"/api/issues/"+memberIssueID, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+outsiderToken)
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("outsider GET private issue status = %d, want 404", resp.StatusCode)
	}

	insertRunningTask := func(issueID string) string {
		return fx.Insert(t, "agent_task_queue", testutil.Cols{
			"agent_id":      agentID,
			"runtime_id":    runtimeID,
			"issue_id":      issueID,
			"status":        "running",
			"dispatched_at": testutil.Raw("now()"),
			"started_at":    testutil.Raw("now()"),
		})
	}

	completedMemberTask := insertRunningTask(memberIssueID)
	failedMemberTask := insertRunningTask(memberIssueID)
	cancelledMemberTask := insertRunningTask(memberIssueID)
	completedRequestedTask := insertRunningTask(agentRequestedIssueID)

	result, _ := json.Marshal(map[string]string{"output": "Done"})
	if _, err := h.TaskService.CompleteTask(ctx, util.MustParseUUID(completedMemberTask), result, "", "", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask(member): %v", err)
	}
	if _, err := h.TaskService.FailTask(ctx, util.MustParseUUID(failedMemberTask), "boom", "", "", "", "agent_error", false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}
	if _, err := h.TaskService.CancelTask(ctx, util.MustParseUUID(cancelledMemberTask)); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	if _, err := h.TaskService.CompleteTask(ctx, util.MustParseUUID(completedRequestedTask), result, "", "", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask(requested): %v", err)
	}

	// Sentinel workspace event marks the end of delivery for both sockets.
	bus.Publish(events.Event{Type: protocol.EventWorkspaceUpdated, WorkspaceID: testWorkspaceID, Payload: map[string]string{}})
	ownerFrames := readChatPrivacyFrames(t, ownerConn, protocol.EventWorkspaceUpdated)
	outsiderFrames := readChatPrivacyFrames(t, outsiderConn, protocol.EventWorkspaceUpdated)

	// Outsider still sees task:completed / task:failed / task:cancelled for agent
	// presence, but ZERO user attribution and ZERO task:owner_completed frames.
	seenOutsiderTypes := map[string]bool{}
	for _, f := range outsiderFrames {
		seenOutsiderTypes[f.Type] = true
		if f.Type == protocol.EventTaskOwnerCompleted {
			t.Errorf("outsider received task:owner_completed: %s", f.raw)
		}
		for _, forbidden := range []string{ownerID, "issue_creator_id", "issue_requester_id"} {
			if strings.Contains(f.raw, forbidden) {
				t.Errorf("outsider frame %s leaked %q: %s", f.Type, forbidden, f.raw)
			}
		}
	}
	for _, want := range []string{protocol.EventTaskCompleted, protocol.EventTaskFailed, protocol.EventTaskCancelled} {
		if !seenOutsiderTypes[want] {
			t.Errorf("outsider lost %s needed for agent presence; saw %v", want, seenOutsiderTypes)
		}
	}

	// Authorized owner receives task:owner_completed for both completed private
	// issues (member-created and agent-created with requester), and never for
	// failed or cancelled tasks.
	ownerCompletedTasks := map[string]bool{}
	for _, f := range ownerFrames {
		if f.Type != protocol.EventTaskOwnerCompleted {
			continue
		}
		var decoded struct {
			Payload struct {
				TaskID  string `json:"task_id"`
				IssueID string `json:"issue_id"`
			} `json:"payload"`
		}
		if err := json.Unmarshal([]byte(f.raw), &decoded); err != nil {
			t.Fatalf("decode task:owner_completed: %v", err)
		}
		ownerCompletedTasks[decoded.Payload.TaskID] = true
	}
	if !ownerCompletedTasks[completedMemberTask] {
		t.Errorf("owner missed task:owner_completed for member-created private issue (got %v)", ownerCompletedTasks)
	}
	if !ownerCompletedTasks[completedRequestedTask] {
		t.Errorf("owner missed task:owner_completed for agent-created requested private issue (got %v)", ownerCompletedTasks)
	}
	if ownerCompletedTasks[failedMemberTask] || ownerCompletedTasks[cancelledMemberTask] {
		t.Errorf("failed/cancelled tasks must not emit task:owner_completed (got %v)", ownerCompletedTasks)
	}

	// Removing the creator from the private project must also stop future
	// task:owner_completed delivery for that issue.
	fx.Exec(t, `DELETE FROM project_member WHERE project_id = $1 AND user_id = $2`, privateProjectID, ownerID)
	bus.Publish(events.Event{Type: protocol.EventProjectMembersChanged, WorkspaceID: testWorkspaceID, Payload: map[string]any{"project_id": privateProjectID}})

	postRemovalTask := insertRunningTask(memberIssueID)
	if _, err := h.TaskService.CompleteTask(ctx, util.MustParseUUID(postRemovalTask), result, "", "", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask(post-removal): %v", err)
	}
	bus.Publish(events.Event{Type: protocol.EventWorkspaceUpdated, WorkspaceID: testWorkspaceID, Payload: map[string]string{}})
	postRemovalFrames := readChatPrivacyFrames(t, ownerConn, protocol.EventWorkspaceUpdated)
	for _, f := range postRemovalFrames {
		if f.Type == protocol.EventTaskOwnerCompleted && strings.Contains(f.raw, postRemovalTask) {
			t.Errorf("removed private-project creator still received task:owner_completed: %s", f.raw)
		}
	}
}
