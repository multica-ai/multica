package service

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestFailTaskMalformedToolJSONGuards(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := t.Context()
	ws, user, aid, _ := seedAttributionFixture(t, pool)
	fx := testutil.New(pool, ws, user)
	var rt string
	fx.QueryRow(t, "SELECT runtime_id FROM agent WHERE id=$1", aid).Scan(&rt)
	fx.Exec(t, "UPDATE agent_runtime SET provider='dsh' WHERE id=$1", rt)
	svc := NewTaskService(db.New(pool), pool, nil, events.New())
	const raw = `MALFORMED_RESPONSE: Tool call "bash": Expected ',' or '}' after property value in JSON`
	const secret = "PRIVATE_ARGUMENT"
	for _, name := range []string{
		"missing proof", "legacy", "missing reason", "generic JSON",
		"timeout", "cancelled", "auth", "billing", "permission", "mixed network",
		"echoed arguments", "legacy network", "legacy auth", "wrong runtime", "missing session",
		"session mismatch", "retired", "cleanup", "branch", "purged", "tool use",
		"tool result", "comment", "disabled", "second attempt", "cancelled row", "timed out row",
	} {
		t.Run(name, func(t *testing.T) {
			issue := fx.Issue(t, name)
			cols := testutil.Cols{"runtime_id": rt, "issue_id": issue, "status": "running", "max_attempts": 5}
			report := protocol.TaskFailRequest{
				Error: taskfailure.MalformedToolJSONMessage, FailureReason: taskfailure.ReasonAgentMalformedToolJSON.String(),
				SessionID: "s", NoToolCallsStarted: true,
			}
			switch name {
			case "missing proof":
				report.NoToolCallsStarted = false
			case "legacy":
				report = protocol.TaskFailRequest{Error: raw, FailureReason: "agent_error.unknown"}
			case "missing reason":
				report.FailureReason = ""
			case "generic JSON":
				report.Error = "invalid JSON in configuration"
			case "timeout":
				report.FailureReason = "timeout"
			case "cancelled":
				report.FailureReason = "cancelled"
			case "auth":
				report.FailureReason = "agent_error.provider_auth_or_access"
			case "billing":
				report.Error += " 402 insufficient balance"
			case "permission":
				report.Error += " 403 permission denied"
			case "mixed network":
				report.Error += " stream disconnected before completion"
			case "legacy auth":
				report.Error = raw + "\n\nReceived arguments:\n" + secret + " concurrent request limit"
				report.FailureReason = "agent_error.provider_auth_or_access"
				report.NoToolCallsStarted = false
			case "echoed arguments", "legacy network":
				report.Error = "INVALID_TOOL_ARGUMENTS: Tool call \"bash\": Unexpected end of JSON input\n\nReceived arguments:\n" + secret + " stream disconnected before completion"
				if name == "legacy network" {
					report.FailureReason = "agent_error.provider_network"
					report.NoToolCallsStarted = false
				}
			case "wrong runtime":
				cols["runtime_id"] = fx.Runtime(t, "other", testutil.Cols{"provider": "codex"})
			case "missing session":
				report.SessionID = ""
			case "session mismatch":
				cols["session_id"] = "different"
			case "retired":
				report.RetiredSessionID = "old"
			case "cleanup":
				report.ProcessCleanupCheck = true
			case "branch":
				cols["branch_name"] = "work"
			case "purged":
				cols["transcript_purged_at"] = testutil.Raw("now()")
			case "disabled":
				cols["max_attempts"] = 1
			case "second attempt":
				cols["attempt"] = 2
			case "cancelled row":
				cols["status"] = "cancelled"
			case "timed out row":
				cols["status"] = "failed"
				cols["failure_reason"] = "timeout"
				cols["max_attempts"] = 1
			}
			id := fx.Task(t, aid, cols)
			fx.Cleanup(t, testutil.DeleteTasksWhere("parent_task_id=$1"), id)
			switch name {
			case "tool use", "tool result":
				fx.Insert(t, "task_message", testutil.Cols{"task_id": id, "seq": 1, "type": strings.ReplaceAll(name, " ", "_")})
			case "comment":
				fx.Comment(t, issue, "sent", testutil.Cols{"source_task_id": id, "author_id": aid, "author_type": "agent"})
			}
			task, changed, err := svc.FailTaskWithTransition(ctx, util.MustParseUUID(id), report)
			if err != nil {
				t.Fatal(err)
			}
			if changed != (cols["status"] == "running") {
				t.Fatalf("transition=%t", changed)
			}
			if changed {
				if name == "legacy auth" && task.FailureReason.String != report.FailureReason {
					t.Errorf("echo changed legacy reason to %q", task.FailureReason.String)
				}
				if task.Status != "failed" || task.Error.String == "" || strings.Contains(task.Error.String, secret) {
					t.Fatal("missing or unsafe failure diagnostic")
				}
				if got := fx.Count(t, `SELECT count(*) FROM comment WHERE source_task_id=$1 AND type='system' AND content NOT LIKE '%PRIVATE_ARGUMENT%'`, id); got != 1 {
					t.Fatalf("safe failure comments=%d, want one", got)
				}
				if child, err := svc.MaybeRetryFailedTask(ctx, *task); err != nil || child != nil {
					t.Fatalf("sweeper retry=%v, err=%v", child, err)
				}
			}
			if got := fx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE parent_task_id=$1", id); got != 0 {
				t.Fatalf("retry children=%d", got)
			}
		})
	}
}

// The provider network schedule normally raises max_attempts=2 to three.
// A change of failure type must not extend a single tool JSON retry.
func TestMalformedToolJSONRetryCeiling(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := t.Context()
	ws, user, aid, _ := seedAttributionFixture(t, pool)
	fx := testutil.New(pool, ws, user)
	var rt string
	fx.QueryRow(t, "SELECT runtime_id FROM agent WHERE id=$1", aid).Scan(&rt)
	fx.Exec(t, "UPDATE agent_runtime SET provider='dsh' WHERE id=$1", rt)
	svc := NewTaskService(db.New(pool), pool, nil, events.New())
	for _, parentReason := range []string{"agent_error.malformed_tool_json", "timeout"} {
		t.Run(parentReason, func(t *testing.T) {
			issue := fx.Issue(t, parentReason)
			parent := fx.Task(t, aid, testutil.Cols{"runtime_id": rt, "issue_id": issue, "status": "failed", "failure_reason": parentReason})
			id := fx.Task(t, aid, testutil.Cols{"runtime_id": rt, "issue_id": issue, "status": "running", "parent_task_id": parent, "retry_of_task_id": parent, "attempt": 2, "max_attempts": 2})
			fx.Cleanup(t, testutil.DeleteTasksWhere("parent_task_id=$1"), id)
			task, _, err := svc.FailTaskWithTransition(ctx, util.MustParseUUID(id), protocol.TaskFailRequest{Error: "stream disconnected before completion", FailureReason: "agent_error.provider_network"})
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			if parentReason == "timeout" {
				want = 1
			}
			if got := fx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE parent_task_id=$1", id); got != want {
				t.Fatalf("third attempts=%d, want %d", got, want)
			}
			if want == 0 {
				if retry, err := svc.MaybeRetryFailedTask(ctx, *task); err != nil || retry != nil {
					t.Fatalf("third attempt via sweeper=%v, err=%v", retry, err)
				}
			}
		})
	}
}
