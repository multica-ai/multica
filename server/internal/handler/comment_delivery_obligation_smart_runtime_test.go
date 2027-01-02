package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func seedSmartAgentWithWorkspaceAccess(t *testing.T, name string) string {
	t.Helper()
	agentID := dbfx.Agent(t, name, "", testutil.Cols{
		"share_runtime":   false,
		"recommended_cli": "codex",
	})
	dbfx.Exec(t, `UPDATE agent SET permission_mode='public_to' WHERE id=$1`, agentID)
	dbfx.Insert(t, "agent_invocation_target", testutil.Cols{
		"agent_id":    agentID,
		"target_type": "workspace",
		"target_id":   testWorkspaceID,
	})
	return agentID
}

func TestSmartRuntimeCommentDeliveryObligationDefersAndDrains(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	runtimeID := dbfx.Runtime(t, "smart obligation runtime", testutil.Cols{"provider": "codex"})
	agentID := seedSmartAgentWithWorkspaceAccess(t, "smart obligation recipient")
	issueID := dbfx.Issue(t, "smart obligation defer and drain", testutil.Cols{"status": "in_progress"})
	dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)
	seedDupRacePR(t, issueID, 9995971)

	root := dbfx.Comment(t, issueID, "Initial request on old head")
	blocker := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":            runtimeID,
		"issue_id":              issueID,
		"trigger_comment_id":    root,
		"status":                "queued",
		"runtime_config_source": "recommended_match",
		"context":               map[string]any{"head_sha": dupRaceHeadA},
	})

	var accepted CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content":   "[@Target](mention://agent/" + agentID + ") Check the updated PR",
		"parent_id": root,
	}), "id", issueID)).Want(http.StatusCreated).JSON(&accepted)
	if len(accepted.TriggerOutcomes) != 1 || accepted.TriggerOutcomes[0].Status != DispatchDeferred {
		t.Fatalf("expected deferred outcome, got %+v", accepted.TriggerOutcomes)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID); n != 1 {
		t.Fatalf("expected 1 retained obligation, got %d", n)
	}

	dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now(), delivered_comment_ids=ARRAY[trigger_comment_id] WHERE id=$1`, blocker)
	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID)
	if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
		t.Fatalf("drain deferred smart obligation: %v", err)
	}

	var followUpID, followUpRuntime, followUpStatus, followUpHead string
	dbfx.QueryRow(t, `
		SELECT id::text, runtime_id::text, status, COALESCE(context->>'head_sha', '')
		FROM agent_task_queue
		WHERE issue_id=$1 AND agent_id=$2 AND trigger_comment_id=$3
		ORDER BY created_at DESC LIMIT 1
	`, issueID, agentID, accepted.ID).Scan(&followUpID, &followUpRuntime, &followUpStatus, &followUpHead)
	if followUpID == "" {
		t.Fatalf("drain did not enqueue follow-up task for comment %s", accepted.ID)
	}
	if followUpRuntime != runtimeID || followUpStatus != "queued" || followUpHead != dupRaceHeadB {
		t.Fatalf("unexpected follow-up task: runtime=%s (want %s) status=%s head=%q (want %q)", followUpRuntime, runtimeID, followUpStatus, followUpHead, dupRaceHeadB)
	}

	dbfx.Exec(t, `
		UPDATE agent_task_queue
		SET status='completed',
		    completed_at=now(),
		    dispatched_at=now(),
		    delivered_comment_ids=ARRAY[$2::uuid],
		    context = COALESCE(context, '{}'::jsonb) || jsonb_build_object('delivered_comment_revisions', jsonb_build_object($2::text, $3::bigint))
		WHERE id=$1
	`, followUpID, accepted.ID, accepted.Revision)
	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID)
	if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
		t.Fatalf("settle delivered smart obligation: %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID); n != 0 {
		t.Fatalf("settled obligation still present (%d rows)", n)
	}
}

func TestSmartRuntimeCommentDeliveryPersistsRuntimeRequesterAcrossDeferDrainAndSurvivorRepair(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	other := dbfx.User(t, "Requester Member", "smart-obligation-requester@example.test")
	dbfx.Member(t, testWorkspaceID, other, "member")
	firstRuntime := dbfx.Runtime(t, "member A codex", testutil.Cols{"provider": "codex"})
	secondRuntime := dbfx.Runtime(t, "member B codex", testutil.Cols{"provider": "codex", "owner_id": other})
	agentID := seedSmartAgentWithWorkspaceAccess(t, "smart requester recipient")

	t.Run("defer and drain preserves runtime_requester_user_id", func(t *testing.T) {
		issueID := dbfx.Issue(t, "smart requester defer drain", testutil.Cols{"status": "in_progress"})
		dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
		dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)
		seedDupRacePR(t, issueID, 9995972)

		root := dbfx.Comment(t, issueID, "Initial task")
		blocker := dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id":            firstRuntime,
			"issue_id":              issueID,
			"trigger_comment_id":    root,
			"status":                "queued",
			"originator_user_id":    testUserID,
			"accountable_user_id":   testUserID,
			"runtime_config_source": "recommended_match",
			"context":               map[string]any{"head_sha": dupRaceHeadA},
		})

		var accepted CommentResponse
		testutil.Call(t, testHandler.CreateComment, withURLParam(newRequestAsUser(other, http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
			"content":                 "[@Target](mention://agent/" + agentID + ") Run this on my machine",
			"parent_id":               root,
			"runtime_originator_mode": "requester",
		}), "id", issueID)).Want(http.StatusCreated).JSON(&accepted)
		if len(accepted.TriggerOutcomes) != 1 || accepted.TriggerOutcomes[0].Status != DispatchDeferred {
			t.Fatalf("expected deferred outcome, got %+v", accepted.TriggerOutcomes)
		}

		var storedRequester string
		dbfx.QueryRow(t, `SELECT COALESCE(runtime_requester_user_id::text, '') FROM comment_delivery_obligation WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID).Scan(&storedRequester)
		if storedRequester != other {
			t.Fatalf("obligation runtime_requester_user_id=%q, want %q", storedRequester, other)
		}

		dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now(), delivered_comment_ids=ARRAY[trigger_comment_id] WHERE id=$1`, blocker)
		dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID)
		if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
			t.Fatalf("drain requester obligation: %v", err)
		}

		var taskRuntime, taskOwner string
		dbfx.QueryRow(t, `
			SELECT runtime_id::text, COALESCE(originator_user_id::text, '')
			FROM agent_task_queue
			WHERE issue_id=$1 AND agent_id=$2 AND trigger_comment_id=$3
		`, issueID, agentID, accepted.ID).Scan(&taskRuntime, &taskOwner)
		if taskRuntime != secondRuntime || taskOwner != other {
			t.Fatalf("drained task runtime=%q owner=%q, want runtime=%q owner=%q", taskRuntime, taskOwner, secondRuntime, other)
		}
	})

	t.Run("survivor repair preserves runtime_requester_user_id", func(t *testing.T) {
		issueID := dbfx.Issue(t, "smart requester survivor repair", testutil.Cols{"status": "in_progress"})
		dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
		dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)

		var commentB CommentResponse
		testutil.Call(t, testHandler.CreateComment, withURLParam(newRequestAsUser(other, http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
			"content":                 "[@Target](mention://agent/" + agentID + ") Survivor on member B machine",
			"runtime_originator_mode": "requester",
		}), "id", issueID)).Want(http.StatusCreated).JSON(&commentB)

		var commentA CommentResponse
		testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
			"content":                 "[@Target](mention://agent/" + agentID + ") Override onto member A machine",
			"parent_id":               commentB.ID,
			"runtime_originator_mode": "requester",
		}), "id", issueID)).Want(http.StatusCreated).JSON(&commentA)

		// Claim the coalesced task on member A's runtime so editing commentA cancels
		// the claimed batch and retriggers survivor commentB without request-scoped routing.
		claimed, err := testHandler.TaskService.ClaimTaskForRuntime(ctx, parseUUID(firstRuntime))
		if err != nil || claimed == nil {
			t.Fatalf("claim coalesced task on member A runtime: task=%v err=%v", claimed, err)
		}

		testutil.Call(t, testHandler.DeleteComment, withURLParam(newRequest(http.MethodDelete, "/api/comments/"+commentA.ID, nil), "commentId", commentA.ID)).Want(http.StatusNoContent)

		var survivorRuntime, survivorOwner string
		dbfx.QueryRow(t, `
			SELECT runtime_id::text, COALESCE(originator_user_id::text, '')
			FROM agent_task_queue
			WHERE issue_id=$1 AND agent_id=$2 AND trigger_comment_id=$3 AND status='queued'
		`, issueID, agentID, commentB.ID).Scan(&survivorRuntime, &survivorOwner)
		if survivorRuntime != secondRuntime || survivorOwner != other {
			t.Fatalf("retriggered survivor task runtime=%q owner=%q, want runtime=%q owner=%q", survivorRuntime, survivorOwner, secondRuntime, other)
		}
	})
}

func TestSmartRuntimeCommentDeliveryPersistsRuntimeSourceTaskAndRejectsStalePick(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	machineA := dbfx.Runtime(t, "smart machine A", testutil.Cols{"provider": "codex"})
	machineB := dbfx.Runtime(t, "smart machine B", testutil.Cols{"provider": "codex"})
	dbfx.Exec(t, `UPDATE agent_runtime SET last_seen_at = now() - interval '10 minutes' WHERE id=$1`, machineA)
	dbfx.Exec(t, `UPDATE agent_runtime SET last_seen_at = now() WHERE id=$1`, machineB)

	agentID := seedSmartAgentWithWorkspaceAccess(t, "smart pinned source task")
	issueID := dbfx.Issue(t, "smart pinned source task issue", testutil.Cols{"status": "in_progress"})
	dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)
	seedDupRacePR(t, issueID, 9995973)

	histCommentA := dbfx.Comment(t, issueID, "Historical run on machine A")
	sourceTaskA := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":            machineA,
		"issue_id":              issueID,
		"trigger_comment_id":    histCommentA,
		"status":                "completed",
		"dispatched_at":         testutil.Raw("now() - interval '10 minutes'"),
		"started_at":            testutil.Raw("now() - interval '10 minutes'"),
		"completed_at":          testutil.Raw("now() - interval '9 minutes'"),
		"runtime_config_source": "recommended_match",
		"context":               map[string]any{"head_sha": dupRaceHeadA},
	})
	histCommentB := dbfx.Comment(t, issueID, "More recent run on machine B")
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":            machineB,
		"issue_id":              issueID,
		"trigger_comment_id":    histCommentB,
		"status":                "completed",
		"dispatched_at":         testutil.Raw("now() - interval '5 minutes'"),
		"started_at":            testutil.Raw("now() - interval '5 minutes'"),
		"completed_at":          testutil.Raw("now() - interval '4 minutes'"),
		"runtime_config_source": "recommended_match",
		"context":               map[string]any{"head_sha": dupRaceHeadA},
	})

	// Keep blocker in the same comment thread (histCommentA) at old head_sha so the reply defers durably.
	blocker := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":            machineB,
		"issue_id":              issueID,
		"trigger_comment_id":    histCommentA,
		"status":                "queued",
		"runtime_config_source": "recommended_match",
		"context":               map[string]any{"head_sha": dupRaceHeadA},
	})

	var accepted CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content":                 "[@Target](mention://agent/" + agentID + ") Continue historical run A",
		"parent_id":               histCommentA,
		"runtime_source_task_ids": map[string]string{agentID: sourceTaskA},
	}), "id", issueID)).Want(http.StatusCreated).JSON(&accepted)
	if len(accepted.TriggerOutcomes) != 1 || accepted.TriggerOutcomes[0].Status != DispatchDeferred {
		t.Fatalf("expected deferred outcome for explicit source task pick, got %+v", accepted.TriggerOutcomes)
	}

	var storedSourceTask string
	dbfx.QueryRow(t, `SELECT COALESCE(runtime_source_task_id::text, '') FROM comment_delivery_obligation WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID).Scan(&storedSourceTask)
	if storedSourceTask != sourceTaskA {
		t.Fatalf("obligation runtime_source_task_id=%q, want %q", storedSourceTask, sourceTaskA)
	}

	dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', dispatched_at=now(), completed_at=now(), delivered_comment_ids=ARRAY[trigger_comment_id] WHERE id=$1`, blocker)
	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID)
	if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
		t.Fatalf("drain pinned source task obligation: %v", err)
	}

	var followUpRuntime, stickySource string
	dbfx.QueryRow(t, `
		SELECT runtime_id::text, COALESCE(context->>'sticky_runtime_source_task_id', '')
		FROM agent_task_queue
		WHERE issue_id=$1 AND agent_id=$2 AND trigger_comment_id=$3
	`, issueID, agentID, accepted.ID).Scan(&followUpRuntime, &stickySource)
	if followUpRuntime != machineA {
		t.Fatalf("drained pinned continuation landed on runtime %s, want %s (must not drift to newer machineB %s)", followUpRuntime, machineA, machineB)
	}
	if stickySource != sourceTaskA {
		t.Fatalf("sticky_runtime_source_task_id=%q, want %q", stickySource, sourceTaskA)
	}

	// Stale/undispatched explicit pick must be rejected fail-closed with
	// ReasonStaleRuntimePick and leave no retained obligation row.
	staleIssueID := dbfx.Issue(t, "smart stale source task pick", testutil.Cols{"status": "in_progress"})
	dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, staleIssueID)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, staleIssueID)
	undispatchedSource := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":            machineA,
		"issue_id":              staleIssueID,
		"status":                "cancelled",
		"runtime_config_source": "recommended_match",
	})
	var staleResp CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+staleIssueID+"/comments", map[string]any{
		"content":                 "[@Target](mention://agent/" + agentID + ") Use cancelled undispatched run",
		"runtime_source_task_ids": map[string]string{agentID: undispatchedSource},
	}), "id", staleIssueID)).Want(http.StatusCreated).JSON(&staleResp)
	if len(staleResp.TriggerOutcomes) != 1 || staleResp.TriggerOutcomes[0].Status != DispatchBlocked || staleResp.TriggerOutcomes[0].ReasonCode != ReasonStaleRuntimePick {
		t.Fatalf("expected blocked/%s for undispatched pick, got %+v", ReasonStaleRuntimePick, staleResp.TriggerOutcomes)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id=$1`, staleResp.ID); n != 0 {
		t.Fatalf("stale pick retained %d obligations, want 0", n)
	}
}

func TestSmartRuntimeCommentDeliveryWithdrawalAtActualWrite(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	type raceCase struct {
		name           string
		path           string
		action         string
		requesterOther bool
	}
	cases := []raceCase{
		{name: "enqueue/delete comment", path: "enqueue", action: "delete comment"},
		{name: "enqueue/cancel agent", path: "enqueue", action: "cancel agent"},
		{name: "merge sticky/edit note", path: "merge", action: "edit note"},
		{name: "merge switch/delete comment", path: "merge", action: "delete comment", requesterOther: true},
		{name: "planned/delete comment", path: "planned", action: "delete comment"},
	}

	other := dbfx.User(t, "Smart Write Race Member", "smart-write-race@example.test")
	dbfx.Member(t, testWorkspaceID, other, "member")
	firstRuntime := dbfx.Runtime(t, "smart write race runtime A", testutil.Cols{"provider": "codex"})
	otherRuntime := dbfx.Runtime(t, "smart write race runtime B", testutil.Cols{"provider": "codex", "owner_id": other})

	for idx, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agentID := seedSmartAgentWithWorkspaceAccess(t, "smart write race "+tc.name)
			issueID := dbfx.Issue(t, "smart write race "+tc.name)
			seedDupRacePR(t, issueID, 9995974+idx)
			root := dbfx.Comment(t, issueID, "Old-head input")
			blocker := dbfx.Task(t, agentID, testutil.Cols{
				"runtime_id":            firstRuntime,
				"issue_id":              issueID,
				"trigger_comment_id":    root,
				"status":                "queued",
				"runtime_config_source": "recommended_match",
				"context":               map[string]any{"head_sha": dupRaceHeadA},
			})
			dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)

			var accepted CommentResponse
			payload := map[string]any{
				"content":   "[@Target](mention://agent/" + agentID + ") Process smart input",
				"parent_id": root,
			}
			reqUser := testUserID
			if tc.requesterOther {
				reqUser = other
				payload["runtime_originator_mode"] = "requester"
			}
			testutil.Call(t, testHandler.CreateComment, withURLParam(newRequestAsUser(reqUser, http.MethodPost, "/api/issues/"+issueID+"/comments", payload), "id", issueID)).Want(http.StatusCreated).JSON(&accepted)
			if len(accepted.TriggerOutcomes) != 1 || accepted.TriggerOutcomes[0].Status != DispatchDeferred {
				t.Fatalf("input was not accepted: %+v", accepted.TriggerOutcomes)
			}

			statement := "CreateAgentTask"
			switch tc.path {
			case "enqueue":
				dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now(), delivered_comment_ids=ARRAY[trigger_comment_id] WHERE id=$1`, blocker)
			case "merge":
				statement = "MergeCommentIntoPendingTask"
				dbfx.Exec(t, `UPDATE agent_task_queue SET context=jsonb_build_object('head_sha',$2::text) WHERE id=$1`, blocker, dupRaceHeadB)
			case "planned":
				statement = "RegisterPlannedCommentForActiveTask"
				dbfx.Exec(t, `UPDATE agent_task_queue SET status='dispatched', dispatched_at=now(), context=jsonb_build_object('head_sha',$2::text) WHERE id=$1`, blocker, dupRaceHeadB)
			}

			barrier := &commentWriteBarrierDB{Pool: testPool, statement: statement, entered: make(chan struct{}), release: make(chan struct{})}
			h := New(db.New(barrier), testPool, testHandler.Hub, events.New(), service.NewEmailService(), nil, nil, analytics.NoopClient{}, Config{})
			h.TxStarter = barrier
			h.TaskService.TxStarter = barrier

			issue, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issueID))
			if err != nil {
				t.Fatal(err)
			}
			agent, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(agentID))
			if err != nil {
				t.Fatal(err)
			}
			source := commentDeliverySourceForTest(t, parseUUID(accepted.ID))
			trigger := commentAgentTrigger{Agent: agent, Source: commentTriggerSourceMentionAgent, AlreadyPending: tc.path == "merge"}
			if tc.requesterOther {
				trigger.RuntimeRequester = parseUUID(other)
				_ = otherRuntime
			}

			writerDone := make(chan struct{})
			go func() {
				defer close(writerDone)
				h.resolveCommentTriggerEnqueue(context.WithValue(t.Context(), commentWriteRoleKey{}, "writer"), issue, trigger, source)
			}()
			var release sync.Once
			unblock := func() { release.Do(func() { close(barrier.release) }) }
			t.Cleanup(func() {
				unblock()
				select {
				case <-writerDone:
				case <-time.After(10 * time.Second):
					t.Error("writer did not stop")
				}
			})
			select {
			case <-barrier.entered:
			case <-writerDone:
				t.Fatal("writer exited before the actual mutation")
			case <-time.After(5 * time.Second):
				t.Fatal("writer did not reach actual mutation")
			}

			cancelCtx, stop := context.WithTimeout(context.WithValue(t.Context(), commentWriteRoleKey{}, "cancel"), 8*time.Second)
			defer stop()
			cancelResult := make(chan error, 1)
			go func() {
				var err error
				switch tc.action {
				case "cancel agent":
					_, err = h.TaskService.CancelTasksForAgent(cancelCtx, agent.ID)
				default:
					recorder := httptest.NewRecorder()
					if tc.action == "edit note" {
						body := map[string]any{"content": "/note Withdrawn", "expected_revision": accepted.Revision}
						h.UpdateComment(recorder, withURLParam(newRequestAsUser(reqUser, http.MethodPatch, "/api/comments/"+accepted.ID, body).WithContext(cancelCtx), "commentId", accepted.ID))
						if recorder.Code != http.StatusOK {
							err = fmt.Errorf("edit status=%d: %s", recorder.Code, recorder.Body.String())
						}
					} else {
						h.DeleteComment(recorder, withURLParam(newRequestAsUser(reqUser, http.MethodDelete, "/api/comments/"+accepted.ID, nil).WithContext(cancelCtx), "commentId", accepted.ID))
						if recorder.Code != http.StatusNoContent {
							err = fmt.Errorf("delete status=%d: %s", recorder.Code, recorder.Body.String())
						}
					}
				}
				cancelResult <- err
			}()

			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			var cancelErr error
			cancelFinished := false
		waitBoundary:
			for {
				select {
				case cancelErr = <-cancelResult:
					cancelFinished = true
					break waitBoundary
				case <-ticker.C:
					wp, cp := barrier.writerPID.Load(), barrier.cancelPID.Load()
					if wp != 0 && cp != 0 {
						var blocked bool
						if err := testPool.QueryRow(t.Context(), `SELECT $1::integer=ANY(pg_blocking_pids($2::integer))`, int32(wp), int32(cp)).Scan(&blocked); err != nil {
							t.Fatal(err)
						}
						if blocked {
							break waitBoundary
						}
					}
				case <-cancelCtx.Done():
					t.Fatal("withdrawal neither committed nor waited for the guarded writer")
				}
			}
			unblock()
			select {
			case <-writerDone:
			case <-time.After(10 * time.Second):
				t.Fatal("writer did not finish")
			}
			if !cancelFinished {
				select {
				case cancelErr = <-cancelResult:
				case <-time.After(10 * time.Second):
					t.Fatal("withdrawal did not finish")
				}
			}
			if cancelErr != nil {
				t.Fatal(cancelErr)
			}
			if commentCoveredByAnyActiveTask(t, issueID, agentID, accepted.ID) {
				t.Fatal("withdrawn smart input became active after withdrawal completed")
			}
			if value := barrier.mutatedTaskID.Load(); value != nil {
				if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status IN ('queued','dispatched','running','waiting_local_directory')`, value.(string)); n != 0 {
					t.Fatal("a mutated smart task survived withdrawal after its comment reference was cleared")
				}
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID); n != 0 {
				t.Fatalf("withdrawn smart input retained %d obligations", n)
			}
		})
	}
}

func TestSmartRuntimeCommentDeliveryFinalRefusalAndStrategySwitch(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()

	t.Run("final refusal drops obligation when smart agent loses recommended_cli", func(t *testing.T) {
		rtID := dbfx.Runtime(t, "smart refusal runtime", testutil.Cols{"provider": "codex"})
		agentID := seedSmartAgentWithWorkspaceAccess(t, "smart refusal agent")
		issueID := dbfx.Issue(t, "smart refusal issue", testutil.Cols{"status": "in_progress"})
		dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
		dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)
		seedDupRacePR(t, issueID, 9995980)

		root := dbfx.Comment(t, issueID, "Initial request")
		blocker := dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id":            rtID,
			"issue_id":              issueID,
			"trigger_comment_id":    root,
			"status":                "queued",
			"runtime_config_source": "recommended_match",
			"context":               map[string]any{"head_sha": dupRaceHeadA},
		})

		var accepted CommentResponse
		testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
			"content":   "[@Target](mention://agent/" + agentID + ") Deferred input before CLI removed",
			"parent_id": root,
		}), "id", issueID)).Want(http.StatusCreated).JSON(&accepted)
		if len(accepted.TriggerOutcomes) != 1 || accepted.TriggerOutcomes[0].Status != DispatchDeferred {
			t.Fatalf("expected deferred outcome, got %+v", accepted.TriggerOutcomes)
		}

		dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now(), delivered_comment_ids=ARRAY[trigger_comment_id] WHERE id=$1`, blocker)
		dbfx.Exec(t, `UPDATE agent SET recommended_cli='' WHERE id=$1`, agentID)
		dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID)

		if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
			t.Fatalf("drain refused smart obligation: %v", err)
		}
		if commentCoveredByAnyActiveTask(t, issueID, agentID, accepted.ID) {
			t.Fatal("refused smart obligation spawned an active task")
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID); n != 0 {
			t.Fatalf("final refusal retained %d obligations, want 0", n)
		}
	})

	t.Run("smart agent switched to fixed while deferred drains onto fixed runtime", func(t *testing.T) {
		smartRT := dbfx.Runtime(t, "switch smart runtime", testutil.Cols{"provider": "codex"})
		fixedRT := dbfx.Runtime(t, "switch fixed runtime", testutil.Cols{"provider": "claude"})
		agentID := seedSmartAgentWithWorkspaceAccess(t, "smart switch agent")
		issueID := dbfx.Issue(t, "smart switch issue", testutil.Cols{"status": "in_progress"})
		dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
		dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)
		seedDupRacePR(t, issueID, 9995981)

		root := dbfx.Comment(t, issueID, "Initial smart run")
		blocker := dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id":            smartRT,
			"issue_id":              issueID,
			"trigger_comment_id":    root,
			"status":                "queued",
			"runtime_config_source": "recommended_match",
			"context":               map[string]any{"head_sha": dupRaceHeadA},
		})

		var accepted CommentResponse
		testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
			"content":                 "[@Target](mention://agent/" + agentID + ") Deferred requester pick before strategy switch",
			"parent_id":               root,
			"runtime_originator_mode": "requester",
		}), "id", issueID)).Want(http.StatusCreated).JSON(&accepted)
		if len(accepted.TriggerOutcomes) != 1 || accepted.TriggerOutcomes[0].Status != DispatchDeferred {
			t.Fatalf("expected deferred outcome, got %+v", accepted.TriggerOutcomes)
		}

		// Switch strategy while deferred: smart (share_runtime=false) -> fixed (share_runtime=true, runtime_id=fixedRT).
		dbfx.Exec(t, `UPDATE agent SET share_runtime=true, runtime_id=$2, recommended_cli='', updated_at=now() WHERE id=$1`, agentID, fixedRT)
		dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now(), delivered_comment_ids=ARRAY[trigger_comment_id] WHERE id=$1`, blocker)
		dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID)

		if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
			t.Fatalf("drain after smart->fixed switch: %v", err)
		}

		var followUpID, followUpRuntime, configSource string
		dbfx.QueryRow(t, `
			SELECT id::text, runtime_id::text, COALESCE(runtime_config_source, '')
			FROM agent_task_queue
			WHERE issue_id=$1 AND agent_id=$2 AND trigger_comment_id=$3 AND status='queued'
		`, issueID, agentID, accepted.ID).Scan(&followUpID, &followUpRuntime, &configSource)
		if followUpID == "" || followUpRuntime != fixedRT || configSource != "shared" {
			t.Fatalf("switched fixed task id=%q runtime=%q (want %q) source=%q (want shared)", followUpID, followUpRuntime, fixedRT, configSource)
		}

		dbfx.Exec(t, `
			UPDATE agent_task_queue
			SET status='completed',
			    completed_at=now(),
			    dispatched_at=now(),
			    delivered_comment_ids=ARRAY[$2::uuid],
			    context = COALESCE(context, '{}'::jsonb) || jsonb_build_object('delivered_comment_revisions', jsonb_build_object($2::text, $3::bigint))
			WHERE id=$1
		`, followUpID, accepted.ID, accepted.Revision)
		dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID)
		if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
			t.Fatalf("settle switched fixed obligation: %v", err)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id=$1 AND agent_id=$2`, accepted.ID, agentID); n != 0 {
			t.Fatalf("settled obligation still present after strategy switch (%d rows)", n)
		}
	})
}

func claimTaskByRuntimeAsUser(t *testing.T, userID, runtimeID string) *AgentTaskResponse {
	t.Helper()
	w := httptest.NewRecorder()
	req := withURLParam(newRequestAsUser(userID, http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil), "runtimeId", runtimeID)
	testHandler.ClaimTaskByRuntime(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("claim task for runtime %s: status=%d body=%s", runtimeID, w.Code, w.Body.String())
	}
	var resp struct {
		Task *AgentTaskResponse `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode claim response: %v", err)
	}
	return resp.Task
}

func startTaskAsUser(t *testing.T, userID, taskID string) {
	t.Helper()
	w := httptest.NewRecorder()
	req := withURLParam(newRequestAsUser(userID, http.MethodPost, "/api/daemon/tasks/"+taskID+"/start", nil), "taskId", taskID)
	testHandler.StartTask(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("start task %s: status=%d body=%s", taskID, w.Code, w.Body.String())
	}
}

func completeTaskAsUser(t *testing.T, userID, taskID, output string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := withURLParam(newRequestAsUser(userID, http.MethodPost, "/api/daemon/tasks/"+taskID+"/complete", map[string]any{"output": output}), "taskId", taskID)
	testHandler.CompleteTask(w, req)
	return w
}

func TestSmartRuntimeExplicitSourceDoesNotFoldIntoOtherMemberQueuedTask(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	other := dbfx.User(t, "Member B QA01 Direct", "smart-qa01-direct@example.test")
	dbfx.Member(t, testWorkspaceID, other, "member")
	runtimeA := dbfx.Runtime(t, "qa01 direct runtime A", testutil.Cols{"provider": "codex"})
	runtimeB := dbfx.Runtime(t, "qa01 direct runtime B", testutil.Cols{"provider": "codex", "owner_id": other})
	agentID := seedSmartAgentWithWorkspaceAccess(t, "qa01 direct agent")
	issueID := dbfx.Issue(t, "qa01 direct issue", testutil.Cols{"status": "in_progress"})
	dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)

	root := dbfx.Comment(t, issueID, "Initial request on A")
	sourceTaskA := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":            runtimeA,
		"issue_id":              issueID,
		"trigger_comment_id":    root,
		"status":                "completed",
		"dispatched_at":         testutil.Raw("now() - interval '10 minutes'"),
		"started_at":            testutil.Raw("now() - interval '10 minutes'"),
		"completed_at":          testutil.Raw("now() - interval '9 minutes'"),
		"runtime_config_source": "recommended_match",
	})

	var commentB CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(newRequestAsUser(other, http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content":                 "[@Target](mention://agent/" + agentID + ") Use member B runtime",
		"parent_id":               root,
		"runtime_originator_mode": "requester",
	}), "id", issueID)).Want(http.StatusCreated).JSON(&commentB)
	if len(commentB.TriggerOutcomes) != 1 || commentB.TriggerOutcomes[0].Status != DispatchQueued {
		t.Fatalf("expected member B comment queued, got %+v", commentB.TriggerOutcomes)
	}

	var commentA CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content":                 "[@Target](mention://agent/" + agentID + ") Continue on member A task",
		"parent_id":               root,
		"runtime_source_task_ids": map[string]string{agentID: sourceTaskA},
	}), "id", issueID)).Want(http.StatusCreated).JSON(&commentA)
	if len(commentA.TriggerOutcomes) != 1 || commentA.TriggerOutcomes[0].Status != DispatchDeferred {
		t.Fatalf("expected member A explicit source to defer instead of coalescing into B, got %+v", commentA.TriggerOutcomes)
	}
	var storedSource string
	dbfx.QueryRow(t, `SELECT COALESCE(runtime_source_task_id::text, '') FROM comment_delivery_obligation WHERE comment_id=$1 AND agent_id=$2`, commentA.ID, agentID).Scan(&storedSource)
	if storedSource != sourceTaskA {
		t.Fatalf("obligation runtime_source_task_id=%q, want %q", storedSource, sourceTaskA)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND runtime_id=$2 AND (trigger_comment_id=$3 OR $3=ANY(coalesced_comment_ids))`, issueID, runtimeB, commentA.ID); n != 0 {
		t.Fatalf("member A comment folded into member B runtime (%d tasks)", n)
	}

	claimedB, err := testHandler.TaskService.ClaimTaskForRuntime(ctx, parseUUID(runtimeB))
	if err != nil || claimedB == nil {
		t.Fatalf("claim member B task: task=%v err=%v", claimedB, err)
	}
	if uuidToString(claimedB.TriggerCommentID) != commentB.ID {
		t.Fatalf("member B claimed trigger_comment_id=%s, want %s", uuidToString(claimedB.TriggerCommentID), commentB.ID)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND (trigger_comment_id=$2 OR $2=ANY(coalesced_comment_ids))`, uuidToString(claimedB.ID), commentA.ID); n != 0 {
		t.Fatal("member B claimed task unexpectedly carried member A comment")
	}
	dbfx.Exec(t, `
		UPDATE agent_task_queue
		SET status='running',
		    started_at=now(),
		    delivered_comment_ids=ARRAY[trigger_comment_id],
		    context = COALESCE(context, '{}'::jsonb) || jsonb_build_object('delivered_comment_revisions', jsonb_build_object($2::text, $3::bigint))
		WHERE id=$1
	`, uuidToString(claimedB.ID), commentB.ID, commentB.Revision)
	if w := completeTaskAsUser(t, other, uuidToString(claimedB.ID), "done"); w.Code != http.StatusOK {
		t.Fatalf("complete member B task: status=%d body=%s", w.Code, w.Body.String())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='completed'`, uuidToString(claimedB.ID)); n != 1 {
		t.Fatal("member B task did not transition to completed")
	}

	if extraB, err := testHandler.TaskService.ClaimTaskForRuntime(ctx, parseUUID(runtimeB)); err != nil || extraB != nil {
		t.Fatalf("member B must not claim member A continuation: task=%v err=%v", extraB, err)
	}
	var followUpRuntime, stickySource string
	dbfx.QueryRow(t, `
		SELECT runtime_id::text, COALESCE(context->>'sticky_runtime_source_task_id', '')
		FROM agent_task_queue
		WHERE issue_id=$1 AND agent_id=$2 AND trigger_comment_id=$3 AND status='queued'
	`, issueID, agentID, commentA.ID).Scan(&followUpRuntime, &stickySource)
	if followUpRuntime != runtimeA || stickySource != sourceTaskA {
		t.Fatalf("member A follow-up runtime=%q (want %q) sticky_source=%q (want %q)", followUpRuntime, runtimeA, stickySource, sourceTaskA)
	}
	claimedA, err := testHandler.TaskService.ClaimTaskForRuntime(ctx, parseUUID(runtimeA))
	if err != nil || claimedA == nil {
		t.Fatalf("claim member A continuation: task=%v err=%v", claimedA, err)
	}
	if uuidToString(claimedA.TriggerCommentID) != commentA.ID || uuidToString(claimedA.RuntimeID) != runtimeA {
		t.Fatalf("unexpected member A claim: trigger=%s runtime=%s", uuidToString(claimedA.TriggerCommentID), uuidToString(claimedA.RuntimeID))
	}
}

func TestSmartRuntimeDeferredExplicitSourceDrainDoesNotFoldIntoOtherMemberQueuedTask(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	other := dbfx.User(t, "Member B QA01 Drain", "smart-qa01-drain@example.test")
	dbfx.Member(t, testWorkspaceID, other, "member")
	runtimeA := dbfx.Runtime(t, "qa01 drain runtime A", testutil.Cols{"provider": "codex"})
	runtimeB := dbfx.Runtime(t, "qa01 drain runtime B", testutil.Cols{"provider": "codex", "owner_id": other})
	agentID := seedSmartAgentWithWorkspaceAccess(t, "qa01 drain agent")
	issueID := dbfx.Issue(t, "qa01 drain issue", testutil.Cols{"status": "in_progress"})
	dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)
	seedDupRacePR(t, issueID, 9995982)

	root := dbfx.Comment(t, issueID, "Initial request on A")
	sourceTaskA := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":            runtimeA,
		"issue_id":              issueID,
		"trigger_comment_id":    root,
		"status":                "completed",
		"dispatched_at":         testutil.Raw("now() - interval '10 minutes'"),
		"started_at":            testutil.Raw("now() - interval '10 minutes'"),
		"completed_at":          testutil.Raw("now() - interval '9 minutes'"),
		"runtime_config_source": "recommended_match",
		"context":               map[string]any{"head_sha": dupRaceHeadA},
	})
	blocker := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":            runtimeA,
		"issue_id":              issueID,
		"trigger_comment_id":    root,
		"status":                "queued",
		"runtime_config_source": "recommended_match",
		"context":               map[string]any{"head_sha": dupRaceHeadA},
	})

	var commentA CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content":                 "[@Target](mention://agent/" + agentID + ") Deferred continuation on A",
		"parent_id":               root,
		"runtime_source_task_ids": map[string]string{agentID: sourceTaskA},
	}), "id", issueID)).Want(http.StatusCreated).JSON(&commentA)
	if len(commentA.TriggerOutcomes) != 1 || commentA.TriggerOutcomes[0].Status != DispatchDeferred {
		t.Fatalf("expected deferred outcome on old PR head, got %+v", commentA.TriggerOutcomes)
	}

	dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', dispatched_at=now(), completed_at=now(), delivered_comment_ids=ARRAY[trigger_comment_id] WHERE id=$1`, blocker)

	var commentB CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(newRequestAsUser(other, http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content":                 "[@Target](mention://agent/" + agentID + ") Current-head run on B",
		"parent_id":               root,
		"runtime_originator_mode": "requester",
	}), "id", issueID)).Want(http.StatusCreated).JSON(&commentB)
	if len(commentB.TriggerOutcomes) != 1 || commentB.TriggerOutcomes[0].Status != DispatchQueued {
		t.Fatalf("expected member B comment queued, got %+v", commentB.TriggerOutcomes)
	}

	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE comment_id=$1 AND agent_id=$2`, commentA.ID, agentID)
	if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
		t.Fatalf("drain while member B queued: %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND runtime_id=$2 AND (trigger_comment_id=$3 OR $3=ANY(coalesced_comment_ids))`, issueID, runtimeB, commentA.ID); n != 0 {
		t.Fatalf("drain folded member A comment into member B runtime (%d tasks)", n)
	}
	var retainedSource string
	dbfx.QueryRow(t, `SELECT COALESCE(runtime_source_task_id::text, '') FROM comment_delivery_obligation WHERE comment_id=$1 AND agent_id=$2`, commentA.ID, agentID).Scan(&retainedSource)
	if retainedSource != sourceTaskA {
		t.Fatalf("obligation lost runtime_source_task_id after defer: got %q want %q", retainedSource, sourceTaskA)
	}

	claimedB, err := testHandler.TaskService.ClaimTaskForRuntime(ctx, parseUUID(runtimeB))
	if err != nil || claimedB == nil {
		t.Fatalf("claim member B task: task=%v err=%v", claimedB, err)
	}
	if uuidToString(claimedB.TriggerCommentID) != commentB.ID {
		t.Fatalf("member B claimed trigger_comment_id=%s, want %s", uuidToString(claimedB.TriggerCommentID), commentB.ID)
	}
	dbfx.Exec(t, `
		UPDATE agent_task_queue
		SET status='running',
		    started_at=now(),
		    delivered_comment_ids=ARRAY[trigger_comment_id],
		    context = COALESCE(context, '{}'::jsonb) || jsonb_build_object('delivered_comment_revisions', jsonb_build_object($2::text, $3::bigint))
		WHERE id=$1
	`, uuidToString(claimedB.ID), commentB.ID, commentB.Revision)
	if w := completeTaskAsUser(t, other, uuidToString(claimedB.ID), "done"); w.Code != http.StatusOK {
		t.Fatalf("complete member B task: status=%d body=%s", w.Code, w.Body.String())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='completed'`, uuidToString(claimedB.ID)); n != 1 {
		t.Fatal("member B task did not transition to completed")
	}

	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at='-infinity' WHERE comment_id=$1 AND agent_id=$2`, commentA.ID, agentID)
	if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
		t.Fatalf("drain after member B completed: %v", err)
	}
	if extraB, err := testHandler.TaskService.ClaimTaskForRuntime(ctx, parseUUID(runtimeB)); err != nil || extraB != nil {
		t.Fatalf("member B must not claim drained member A task: task=%v err=%v", extraB, err)
	}
	var followUpRuntime, stickySource string
	dbfx.QueryRow(t, `
		SELECT runtime_id::text, COALESCE(context->>'sticky_runtime_source_task_id', '')
		FROM agent_task_queue
		WHERE issue_id=$1 AND agent_id=$2 AND trigger_comment_id=$3 AND status='queued'
	`, issueID, agentID, commentA.ID).Scan(&followUpRuntime, &stickySource)
	if followUpRuntime != runtimeA || stickySource != sourceTaskA {
		t.Fatalf("drained follow-up runtime=%q (want %q) sticky_source=%q (want %q)", followUpRuntime, runtimeA, stickySource, sourceTaskA)
	}
	claimedA, err := testHandler.TaskService.ClaimTaskForRuntime(ctx, parseUUID(runtimeA))
	if err != nil || claimedA == nil {
		t.Fatalf("claim drained member A task: task=%v err=%v", claimedA, err)
	}
	if uuidToString(claimedA.TriggerCommentID) != commentA.ID || uuidToString(claimedA.RuntimeID) != runtimeA {
		t.Fatalf("unexpected member A drained claim: trigger=%s runtime=%s", uuidToString(claimedA.TriggerCommentID), uuidToString(claimedA.RuntimeID))
	}
}

func TestSmartRuntimeStaleSourcePickRejectedWhenOtherMemberQueued(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	other := dbfx.User(t, "Member B QA02", "smart-qa02@example.test")
	dbfx.Member(t, testWorkspaceID, other, "member")
	runtimeA := dbfx.Runtime(t, "qa02 runtime A", testutil.Cols{"provider": "codex"})
	runtimeB := dbfx.Runtime(t, "qa02 runtime B", testutil.Cols{"provider": "codex", "owner_id": other})
	agentID := seedSmartAgentWithWorkspaceAccess(t, "qa02 agent")

	for _, tc := range []struct {
		name         string
		anotherIssue bool
	}{
		{name: "cancelled never-dispatched task", anotherIssue: false},
		{name: "dispatched task on another issue", anotherIssue: true},
	} {
		t.Run("stale pick stays refused after completion and drain/"+tc.name, func(t *testing.T) {
			issueID := dbfx.Issue(t, "qa02 stale pick "+tc.name, testutil.Cols{"status": "in_progress"})
			dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)

			root := dbfx.Comment(t, issueID, "Initial thread comment")
			var staleTask string
			if tc.anotherIssue {
				otherIssueID := dbfx.Issue(t, "qa02 other issue", testutil.Cols{"status": "in_progress"})
				dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, otherIssueID)
				dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, otherIssueID)
				otherRoot := dbfx.Comment(t, otherIssueID, "Other issue initial comment")
				staleTask = dbfx.Task(t, agentID, testutil.Cols{
					"runtime_id":            runtimeA,
					"issue_id":              otherIssueID,
					"trigger_comment_id":    otherRoot,
					"status":                "completed",
					"dispatched_at":         testutil.Raw("now() - interval '10 minutes'"),
					"started_at":            testutil.Raw("now() - interval '10 minutes'"),
					"completed_at":          testutil.Raw("now() - interval '9 minutes'"),
					"runtime_config_source": "recommended_match",
				})
			} else {
				staleTask = dbfx.Task(t, agentID, testutil.Cols{
					"runtime_id":            runtimeA,
					"issue_id":              issueID,
					"trigger_comment_id":    root,
					"status":                "cancelled",
					"runtime_config_source": "recommended_match",
				})
			}

			var commentB CommentResponse
			testutil.Call(t, testHandler.CreateComment, withURLParam(newRequestAsUser(other, http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
				"content":                 "[@Target](mention://agent/" + agentID + ") Member B queued task",
				"parent_id":               root,
				"runtime_originator_mode": "requester",
			}), "id", issueID)).Want(http.StatusCreated).JSON(&commentB)
			if len(commentB.TriggerOutcomes) != 1 || commentB.TriggerOutcomes[0].Status != DispatchQueued {
				t.Fatalf("expected member B comment queued, got %+v", commentB.TriggerOutcomes)
			}

			var staleReply CommentResponse
			testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
				"content":                 "[@Target](mention://agent/" + agentID + ") Use stale task",
				"parent_id":               root,
				"runtime_source_task_ids": map[string]string{agentID: staleTask},
			}), "id", issueID)).Want(http.StatusCreated).JSON(&staleReply)
			if len(staleReply.TriggerOutcomes) != 1 || staleReply.TriggerOutcomes[0].Status != DispatchBlocked || staleReply.TriggerOutcomes[0].ReasonCode != ReasonStaleRuntimePick {
				t.Fatalf("expected blocked/%s, got %+v", ReasonStaleRuntimePick, staleReply.TriggerOutcomes)
			}
			assertNoRefusedDelivery := func(stage string) {
				t.Helper()
				if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id=$1`, staleReply.ID); n != 0 {
					t.Fatalf("%s: stale pick retained %d obligations, want 0", stage, n)
				}
				if n := dbfx.Count(t, `
					SELECT count(*) FROM agent_task_queue
					WHERE issue_id=$1 AND (trigger_comment_id=$2 OR $2=ANY(coalesced_comment_ids) OR $2=ANY(delivered_comment_ids))
				`, issueID, staleReply.ID); n != 0 {
					t.Fatalf("%s: stale pick appeared on %d tasks, want 0", stage, n)
				}
			}
			assertNoRefusedDelivery("after submit")

			claimedB := claimTaskByRuntimeAsUser(t, other, runtimeB)
			if claimedB == nil {
				t.Fatal("expected member B task to be claimed")
			}
			if claimedB.TriggerCommentID == nil || *claimedB.TriggerCommentID != commentB.ID {
				t.Fatalf("member B claimed trigger_comment_id=%v, want %s", claimedB.TriggerCommentID, commentB.ID)
			}
			startTaskAsUser(t, other, claimedB.ID)
			if w := completeTaskAsUser(t, other, claimedB.ID, "done"); w.Code != http.StatusOK {
				t.Fatalf("complete member B task: status=%d body=%s", w.Code, w.Body.String())
			}

			// Immediately after completion, BEFORE any drain runs.
			assertNoRefusedDelivery("immediately after completion")
			wantIssueTasks := 1
			if !tc.anotherIssue {
				wantIssueTasks = 2
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1`, issueID); n != wantIssueTasks {
				t.Fatalf("immediately after completion: issue task count=%d, want %d", n, wantIssueTasks)
			}

			for i := 1; i <= 2; i++ {
				if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
					t.Fatalf("drain #%d: %v", i, err)
				}
				assertNoRefusedDelivery(fmt.Sprintf("after drain #%d", i))
				if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1`, issueID); n != wantIssueTasks {
					t.Fatalf("after drain #%d: issue task count=%d, want %d", i, n, wantIssueTasks)
				}
			}

			if extraB := claimTaskByRuntimeAsUser(t, other, runtimeB); extraB != nil {
				t.Fatalf("member B unexpectedly claimed task %s (trigger=%v delivered=%v)", extraB.ID, extraB.TriggerCommentID, extraB.DeliveredCommentIDs)
			}
			if extraA := claimTaskByRuntimeAsUser(t, testUserID, runtimeA); extraA != nil {
				t.Fatalf("member A unexpectedly claimed task %s (trigger=%v delivered=%v)", extraA.ID, extraA.TriggerCommentID, extraA.DeliveredCommentIDs)
			}
			assertNoRefusedDelivery("after second claim attempts")
		})
	}

	t.Run("preserves valid sibling comment and other mentioned agent while keeping stale pick refused", func(t *testing.T) {
		issueID := dbfx.Issue(t, "qa02 preserve valid deliveries", testutil.Cols{"status": "in_progress"})
		dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
		dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)

		otherRuntime := dbfx.Runtime(t, "qa02 other agent runtime", testutil.Cols{"provider": "codex"})
		otherAgent := dbfx.Agent(t, "qa02 other fixed agent", otherRuntime)

		root := dbfx.Comment(t, issueID, "Initial thread comment")
		staleTask := dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id":            runtimeA,
			"issue_id":              issueID,
			"trigger_comment_id":    root,
			"status":                "cancelled",
			"runtime_config_source": "recommended_match",
		})

		var commentB CommentResponse
		testutil.Call(t, testHandler.CreateComment, withURLParam(newRequestAsUser(other, http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
			"content":                 "[@Target](mention://agent/" + agentID + ") Member B running task",
			"parent_id":               root,
			"runtime_originator_mode": "requester",
		}), "id", issueID)).Want(http.StatusCreated).JSON(&commentB)
		claimedB := claimTaskByRuntimeAsUser(t, other, runtimeB)
		if claimedB == nil || claimedB.TriggerCommentID == nil || *claimedB.TriggerCommentID != commentB.ID {
			t.Fatalf("unexpected member B initial claim: %+v", claimedB)
		}

		// Mention both the smart agent (with a stale pick) and another fixed agent.
		// Keep taskB in dispatched state so validFollowUp below enters completion
		// reconciliation rather than bypassing reconcile via a fresh queue row.
		var staleReply CommentResponse
		testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
			"content":                 "[@Target](mention://agent/" + agentID + ") [@Other](mention://agent/" + otherAgent + ") Mixed delivery",
			"parent_id":               root,
			"runtime_source_task_ids": map[string]string{agentID: staleTask},
		}), "id", issueID)).Want(http.StatusCreated).JSON(&staleReply)
		if len(staleReply.TriggerOutcomes) != 2 {
			t.Fatalf("expected 2 outcomes, got %+v", staleReply.TriggerOutcomes)
		}
		outcomeByAgent := make(map[string]CommentTriggerOutcome, 2)
		for _, o := range staleReply.TriggerOutcomes {
			outcomeByAgent[o.TargetID] = o
		}
		if got := outcomeByAgent[agentID]; got.Status != DispatchBlocked || got.ReasonCode != ReasonStaleRuntimePick {
			t.Fatalf("smart agent outcome=%+v, want blocked/%s", got, ReasonStaleRuntimePick)
		}
		if got := outcomeByAgent[otherAgent]; got.Status != DispatchQueued {
			t.Fatalf("other agent outcome=%+v, want queued", got)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND trigger_comment_id=$3 AND status='queued'`, issueID, otherAgent, staleReply.ID); n != 1 {
			t.Fatalf("other mentioned agent queued tasks=%d, want 1", n)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id=$1 AND agent_id=$2`, staleReply.ID, agentID); n != 0 {
			t.Fatalf("refused smart agent retained %d obligations, want 0", n)
		}

		// A valid sibling comment addressed to the smart agent while B is dispatched.
		var validFollowUp CommentResponse
		testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
			"content":   "[@Target](mention://agent/" + agentID + ") Valid sibling follow-up",
			"parent_id": root,
		}), "id", issueID)).Want(http.StatusCreated).JSON(&validFollowUp)
		if len(validFollowUp.TriggerOutcomes) != 1 || validFollowUp.TriggerOutcomes[0].Status != DispatchDeferred {
			t.Fatalf("expected valid sibling deferred, got %+v", validFollowUp.TriggerOutcomes)
		}

		startTaskAsUser(t, other, claimedB.ID)
		if w := completeTaskAsUser(t, other, claimedB.ID, "done"); w.Code != http.StatusOK {
			t.Fatalf("complete member B task: status=%d body=%s", w.Code, w.Body.String())
		}
		if extraB := claimTaskByRuntimeAsUser(t, other, runtimeB); extraB != nil {
			t.Fatalf("member B unexpectedly claimed creator's follow-up task %s (trigger=%v)", extraB.ID, extraB.TriggerCommentID)
		}
		followUp := claimTaskByRuntimeAsUser(t, testUserID, runtimeA)
		if followUp == nil {
			t.Fatal("expected valid sibling follow-up to be delivered on issue creator's runtime after completion")
		}
		if followUp.TriggerCommentID == nil || *followUp.TriggerCommentID != validFollowUp.ID {
			t.Fatalf("follow-up trigger=%v, want %s", followUp.TriggerCommentID, validFollowUp.ID)
		}
		for _, id := range append(append([]string{}, followUp.CoalescedCommentIDs...), followUp.DeliveredCommentIDs...) {
			if id == staleReply.ID {
				t.Fatalf("refused stale reply %s leaked into valid follow-up task %s", staleReply.ID, followUp.ID)
			}
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND (trigger_comment_id=$3 OR $3=ANY(coalesced_comment_ids) OR $3=ANY(delivered_comment_ids))`, issueID, agentID, staleReply.ID); n != 0 {
			t.Fatalf("refused stale reply appeared on %d smart agent tasks, want 0", n)
		}
	})

	t.Run("editing refused comment to new content clears terminal refusal", func(t *testing.T) {
		issueID := dbfx.Issue(t, "qa02 edit refused comment", testutil.Cols{"status": "in_progress"})
		dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
		dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)

		root := dbfx.Comment(t, issueID, "Initial thread comment")
		staleTask := dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id":            runtimeA,
			"issue_id":              issueID,
			"trigger_comment_id":    root,
			"status":                "cancelled",
			"runtime_config_source": "recommended_match",
		})

		var commentB CommentResponse
		testutil.Call(t, testHandler.CreateComment, withURLParam(newRequestAsUser(other, http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
			"content":                 "[@Target](mention://agent/" + agentID + ") Member B queued task",
			"parent_id":               root,
			"runtime_originator_mode": "requester",
		}), "id", issueID)).Want(http.StatusCreated).JSON(&commentB)

		var staleReply CommentResponse
		testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
			"content":                 "[@Target](mention://agent/" + agentID + ") Use cancelled task",
			"parent_id":               root,
			"runtime_source_task_ids": map[string]string{agentID: staleTask},
		}), "id", issueID)).Want(http.StatusCreated).JSON(&staleReply)
		if len(staleReply.TriggerOutcomes) != 1 || staleReply.TriggerOutcomes[0].Status != DispatchBlocked || staleReply.TriggerOutcomes[0].ReasonCode != ReasonStaleRuntimePick {
			t.Fatalf("expected blocked/%s, got %+v", ReasonStaleRuntimePick, staleReply.TriggerOutcomes)
		}

		claimedB := claimTaskByRuntimeAsUser(t, other, runtimeB)
		if claimedB == nil {
			t.Fatal("expected member B task to be claimed")
		}
		startTaskAsUser(t, other, claimedB.ID)
		if w := completeTaskAsUser(t, other, claimedB.ID, "done"); w.Code != http.StatusOK {
			t.Fatalf("complete member B task: status=%d body=%s", w.Code, w.Body.String())
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND (trigger_comment_id=$2 OR $2=ANY(coalesced_comment_ids) OR $2=ANY(delivered_comment_ids))`, issueID, staleReply.ID); n != 0 {
			t.Fatalf("refused stale reply replayed before edit (%d tasks)", n)
		}

		var edited CommentResponse
		testutil.Call(t, testHandler.UpdateComment, withURLParam(newRequest(http.MethodPatch, "/api/comments/"+staleReply.ID, map[string]any{
			"content":           "[@Target](mention://agent/" + agentID + ") Updated valid request",
			"expected_revision": staleReply.Revision,
		}), "commentId", staleReply.ID)).Want(http.StatusOK).JSON(&edited)
		if edited.Revision != staleReply.Revision+1 {
			t.Fatalf("edited revision=%d, want %d", edited.Revision, staleReply.Revision+1)
		}
		if len(edited.TriggerOutcomes) != 1 || edited.TriggerOutcomes[0].Status != DispatchQueued {
			t.Fatalf("expected edited comment queued, got %+v", edited.TriggerOutcomes)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id=$1 AND $2::uuid = ANY(suppressed_agent_ids)`, staleReply.ID, agentID); n != 0 {
			t.Fatal("content edit did not clear terminal refusal suppression")
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND trigger_comment_id=$3 AND status='queued'`, issueID, agentID, staleReply.ID); n != 1 {
			t.Fatalf("edited comment queued tasks=%d, want 1", n)
		}
	})

	t.Run("compatible queued task on same runtime still coalesces", func(t *testing.T) {
		issueID := dbfx.Issue(t, "qa02 compatible coalesce issue", testutil.Cols{"status": "in_progress"})
		dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id=$1`, issueID)
		dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)

		root := dbfx.Comment(t, issueID, "Initial request on A")
		sourceTaskA := dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id":            runtimeA,
			"issue_id":              issueID,
			"trigger_comment_id":    root,
			"status":                "completed",
			"dispatched_at":         testutil.Raw("now() - interval '10 minutes'"),
			"started_at":            testutil.Raw("now() - interval '10 minutes'"),
			"completed_at":          testutil.Raw("now() - interval '9 minutes'"),
			"runtime_config_source": "recommended_match",
		})
		dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id":            runtimeA,
			"issue_id":              issueID,
			"trigger_comment_id":    root,
			"status":                "queued",
			"runtime_config_source": "recommended_match",
		})

		var reply CommentResponse
		testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
			"content":                 "[@Target](mention://agent/" + agentID + ") Coalesce onto matching runtime A",
			"parent_id":               root,
			"runtime_source_task_ids": map[string]string{agentID: sourceTaskA},
		}), "id", issueID)).Want(http.StatusCreated).JSON(&reply)
		if len(reply.TriggerOutcomes) != 1 || reply.TriggerOutcomes[0].Status != DispatchCoalesced {
			t.Fatalf("expected compatible queued task on runtime A to coalesce, got %+v", reply.TriggerOutcomes)
		}
		claimedA, err := testHandler.TaskService.ClaimTaskForRuntime(ctx, parseUUID(runtimeA))
		if err != nil || claimedA == nil {
			t.Fatalf("claim coalesced member A task: task=%v err=%v", claimedA, err)
		}
		if uuidToString(claimedA.TriggerCommentID) != reply.ID || uuidToString(claimedA.RuntimeID) != runtimeA {
			t.Fatalf("unexpected coalesced claim: trigger=%s runtime=%s", uuidToString(claimedA.TriggerCommentID), uuidToString(claimedA.RuntimeID))
		}
	})
}
