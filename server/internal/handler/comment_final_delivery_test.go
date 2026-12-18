package handler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestFinalDeliveryRecovery(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, tc := range []struct {
		name   string
		final  bool
		reason string
		want   int
	}{
		{"progress", false, "agent_error.process_failure", 1},
		{"late EOF", true, "agent_error.process_failure", 0},
		{"matching head", true, "agent_error.process_failure", 0},
		{"changed head", true, "agent_error.process_failure", 1},
		{"rate limited", true, "agent_error.provider_capacity_or_rate_limit", 0},
		{"deleted", true, "agent_error.process_failure", 1},
		{"quota", true, "agent_error.provider_quota_limit", 0},
		{"edited", true, "agent_error.process_failure", 1},
		{"new input", true, "agent_error.process_failure", 1},
		{"other failure", true, "runtime_recovery", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issue := dbfx.Issue(t, "Review", testutil.Cols{"status": "in_review"})
			runtime := dbfx.Runtime(t, "review")
			lead := dbfx.Agent(t, "coordinator", runtime)
			worker := dbfx.Agent(t, "reviewer", runtime)
			source := dbfx.Task(t, lead, testutil.Cols{
				"issue_id": issue, "runtime_id": runtime, "status": "completed",
				"accountable_user_id": testUserID, "originator_user_id": testUserID,
			})
			id := dbfx.Task(t, worker, testutil.Cols{
				"issue_id": issue, "runtime_id": runtime, "status": "running",
				"delegated_from_task_id": source, "accountable_user_id": testUserID, "originator_user_id": testUserID,
				"attempt": 1, "max_attempts": 1,
			})
			if tc.name == "matching head" || tc.name == "changed head" {
				seedDupRacePR(t, issue, 999839)
				dbfx.Exec(t, "UPDATE agent_task_queue SET context=jsonb_build_object('head_sha',$2::text) WHERE id=$1", id, dupRaceHeadB)
			}
			key := newCommentIdempotencyKey(t)
			post := func(want int) {
				req := newRequest("POST", "/api/issues/"+issue+"/comments", map[string]any{"content": "Independent review: PASS", "final_delivery": tc.final})
				req.Header.Set("X-Agent-ID", worker)
				req.Header.Set("X-Task-ID", id)
				req.Header.Set("Idempotency-Key", key)
				u := parseUUID(testUserID)
				req = req.WithContext(middleware.WithTaskRun(req.Context(), middleware.NewTaskRun(u, u, u, u)))
				testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", issue)).Want(want)
			}
			post(201)
			post(200)
			if tc.final {
				key = newCommentIdempotencyKey(t)
				post(409)
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1 AND author_type='agent'", id); n != 1 {
				t.Fatalf("got %d result comments", n)
			}
			if tc.name == "changed head" {
				dbfx.Exec(t, "UPDATE github_pull_request SET head_sha=$2 WHERE id IN (SELECT pull_request_id FROM issue_pull_request WHERE issue_id=$1)", issue, dupRaceHeadA)
			}
			if tc.name == "deleted" {
				dbfx.Exec(t, "UPDATE comment SET deleted_at=now() WHERE source_task_id=$1", id)
			}
			if tc.name == "edited" {
				dbfx.Exec(t, "UPDATE comment SET revision=revision+1 WHERE source_task_id=$1", id)
			}
			if tc.name == "new input" {
				newInput := dbfx.Comment(t, issue, "Please review the revised candidate")
				dbfx.Exec(t, "UPDATE agent_task_queue SET delivered_comment_ids=ARRAY[$2::uuid] WHERE id=$1", id, newInput)
			}
			message := "unexpected EOF"
			if tc.name == "quota" || tc.name == "rate limited" {
				message = "HTTP 429 RESOURCE_EXHAUSTED"
			}
			failed, err := testHandler.TaskService.FailTask(t.Context(), parseUUID(id), message, "", "", "", tc.reason, false, "", "")
			if err != nil {
				t.Fatal(err)
			}
			if failed.Status != "failed" {
				t.Fatalf("status %s", failed.Status)
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE trigger_evidence_kind='delegated_failure' AND delegated_from_task_id=$1", id); n != tc.want {
				t.Fatalf("got %d recovery tasks, want %d", n, tc.want)
			}
			if tc.name == "late EOF" {
				// A later human request on the same issue starts a distinct round.
				human := dbfx.Comment(t, issue, "Rework the new revision")
				next := dbfx.Task(t, lead, testutil.Cols{
					"issue_id": issue, "runtime_id": runtime, "status": "completed",
					"trigger_comment_id": human, "originator_source": "direct_human",
					"originator_user_id": testUserID, "accountable_user_id": testUserID,
				})
				work := dbfx.Task(t, worker, testutil.Cols{
					"issue_id": issue, "runtime_id": runtime, "status": "running",
					"delegated_from_task_id": next, "originator_source": "delegation",
					"originator_user_id": testUserID, "accountable_user_id": testUserID,
				})
				if _, err := testHandler.TaskService.FailTask(t.Context(), parseUUID(work), "unexpected EOF", "", "", "", "agent_error.process_failure", false, "", ""); err != nil {
					t.Fatal(err)
				}
				if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE trigger_evidence_kind='delegated_failure' AND delegated_from_task_id=$1", work); n != 1 {
					t.Fatalf("later round got %d recoveries, want 1", n)
				}
			}
		})
	}
}

func TestFinalDeliveryRequiresActiveDelegation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	issue := dbfx.Issue(t, "Delivery scope")
	other := dbfx.Issue(t, "Unrelated")
	runtime := dbfx.Runtime(t, "scope")
	worker := dbfx.Agent(t, "worker", runtime)
	lead := dbfx.Agent(t, "lead", runtime)
	source := dbfx.Task(t, lead, testutil.Cols{"issue_id": issue, "status": "completed", "runtime_id": runtime})
	for _, tc := range []struct {
		name, status, target     string
		authenticated, delegated bool
		want                     int
	}{
		{"no task token", "running", issue, false, true, 403},
		{"not delegated", "running", issue, true, false, 409},
		{"wrong issue", "running", other, true, true, 409},
		{"terminal", "failed", issue, true, true, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cols := testutil.Cols{"issue_id": issue, "runtime_id": runtime, "status": tc.status}
			if tc.delegated {
				cols["delegated_from_task_id"] = source
			}
			id := dbfx.Task(t, worker, cols)
			req := newRequest("POST", "/api/issues/"+tc.target+"/comments", map[string]any{"content": "Result", "final_delivery": true})
			req.Header.Set("X-Agent-ID", worker)
			req.Header.Set("X-Task-ID", id)
			if tc.authenticated {
				u := parseUUID(testUserID)
				req = req.WithContext(middleware.WithTaskRun(req.Context(), middleware.NewTaskRun(u, u, u, u)))
			}
			testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", tc.target)).Want(tc.want)
			if dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", id) != 0 {
				t.Fatal("rejected delivery left a comment")
			}
		})
	}
}

// Exercise the server claim wire format through
// the same task type and prompt builder the daemon uses.
func TestFinalDeliveryClaimPrompt(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, tc := range []struct {
		name                      string
		delegated, recovery, want bool
	}{
		{"assignment", false, false, false},
		{"delegated", true, false, true},
		{"recovery", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := createClaimReclaimRuntime(t, context.Background(), "claim")
			worker, issue := createClaimReclaimAgentAndIssue(t, context.Background(), rt, "reviewer")
			cols := testutil.Cols{"issue_id": issue, "runtime_id": rt, "status": "queued", "accountable_user_id": testUserID, "originator_user_id": testUserID}
			if tc.delegated {
				lead := dbfx.Agent(t, "lead", rt)
				source := dbfx.Task(t, lead, testutil.Cols{"issue_id": issue, "runtime_id": rt, "status": "completed"})
				cols["delegated_from_task_id"] = source
				cols["originator_source"] = "delegation"
				if tc.recovery {
					cols["trigger_evidence_kind"] = "delegated_failure"
					cols["trigger_evidence_ref_id"] = source
				}
			}
			id := dbfx.Task(t, worker, cols)
			w := postBatchClaim(t, testWorkspaceID, []string{rt}, 1)
			var payload struct {
				Tasks []daemon.Task `json:"tasks"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil || len(payload.Tasks) != 1 || payload.Tasks[0].ID != id {
				t.Fatalf("claim returned %d tasks, HTTP %d, err %v", len(payload.Tasks), w.Code, err)
			}
			prompt := daemon.BuildPrompt(payload.Tasks[0], "codex")
			if strings.Contains(prompt, "--final-delivery") != tc.want {
				t.Fatalf("expected delivery instructions: %t", tc.want)
			}
		})
	}
}
