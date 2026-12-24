//go:build unix

package daemon

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Replay the v1 bridge over real pipes. pi-ai appends the received arguments
// to the syntax error. Only a retry that resumes the session can write the marker.
func runDshToolJSON(t *testing.T, task Task, marker string) (TaskResult, protocol.TaskFailRequest) {
	t.Helper()
	redirectTestHome(t, t.TempDir())
	bin := filepath.Join(t.TempDir(), "dsh")
	writeTestExecutable(t, bin, []byte(strings.ReplaceAll(`#!/bin/sh
set -eu
[ "$*" = "--profile multica --stdio" ]
echo '{"v":1,"type":"ready","runtime":"dsh","plugin_version":"0.2.1-private.1","capabilities":{"tools":true}}'
IFS= read -r command
case "$command" in
 *'"resume_session_id":"session-1"'*)
   echo '{"v":1,"type":"session","request_id":"$ID","session_id":"session-1","resumed":true}'
   echo '{"v":1,"type":"tool_call","request_id":"$ID","call_id":"1","name":"bash","arguments":"{}"}'
   echo written >> "$MARKER"
   echo '{"v":1,"type":"tool_result","request_id":"$ID","call_id":"1","name":"bash","output":"done","is_error":false}'
   echo '{"v":1,"type":"result","request_id":"$ID","session_id":"session-1","status":"completed","output":"done","stop_reason":"completed","resume_rejected":false}'
   exit 0 ;;
esac
cat <<'FRAMES'
{"v":1,"type":"session","request_id":"$ID","session_id":"session-1","resumed":false}
{"v":1,"type":"result","request_id":"$ID","session_id":"session-1","status":"failed","stop_reason":"error","resume_rejected":false,"output":"","error":{"code":"MALFORMED_RESPONSE","message":"Tool call \"bash\": Expected ',' or '}' after property value in JSON at position 14 (line 1 column 15)\n\nReceived arguments:\n{\"command\":\"x\"\"arg\":\"PRIVATE_ARGUMENT stream disconnected before completion\"}"}}
FRAMES
exit 1
`, "$ID", task.ID)))
	reports := make(chan protocol.TaskFailRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if bytes.Contains(body, []byte("PRIVATE_ARGUMENT")) || bytes.Contains(body, []byte("Received arguments:")) {
			t.Error("tool argument echo reached daemon HTTP request")
		}
		if r.URL.Path == "/api/daemon/tasks/"+task.ID+"/fail" {
			var report protocol.TaskFailRequest
			if err := json.Unmarshal(body, &report); err != nil {
				t.Error(err)
			}
			reports <- report
		}
		_, _ = w.Write([]byte(`{"status":"running"}`))
	}))
	defer srv.Close()
	var logs lockedBuffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	d := &Daemon{
		client: NewClient(srv.URL), logger: logger, workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
		runtimeIndex: map[string]Runtime{task.RuntimeID: {ID: task.RuntimeID, Provider: "dsh"}},
		cfg:          Config{WorkspacesRoot: filepath.Dir(marker), AgentTimeout: time.Minute, ServerBaseURL: srv.URL, Agents: map[string]AgentEntry{"dsh": {Path: bin}}},
	}
	task.AuthToken = "mat_fixture"
	task.Agent = &AgentData{ID: task.AgentID, Name: "fixture", CustomEnv: map[string]string{"MARKER": marker}}
	result, err := d.runTask(t.Context(), task, "dsh", 0, logger)
	if err != nil {
		t.Fatal(err)
	}
	d.reportTaskResult(t.Context(), task.ID, result, logger)
	if log := logs.String(); strings.Contains(log, "PRIVATE_ARGUMENT") || strings.Contains(log, "Received arguments:") {
		t.Error("tool argument echo reached daemon logs")
	}
	if result.Status == "completed" {
		return result, protocol.TaskFailRequest{}
	}
	select {
	case report := <-reports:
		return result, report
	default:
		t.Fatal("missing failure callback")
	}
	return TaskResult{}, protocol.TaskFailRequest{}
}

func TestDshMalformedToolJSONReport(t *testing.T) {
	task := Task{ID: "task-1", RuntimeID: "rt-1", WorkspaceID: "ws-1", IssueID: "issue-1", AgentID: "agent-1"}
	_, report := runDshToolJSON(t, task, filepath.Join(t.TempDir(), "effects"))
	if !report.NoToolCallsStarted || report.FailureReason != "agent_error.malformed_tool_json" || report.SessionID != "session-1" || !strings.Contains(report.Error, "JSON") {
		t.Fatalf("reason=%q, no tools=%t, session=%q", report.FailureReason, report.NoToolCallsStarted, report.SessionID)
	}
}

func TestDshMalformedToolJSONRetry(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a migrated test DATABASE_URL")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	fx := testutil.New(pool, "", "")
	suffix := uuid.NewString()
	fx.UserID = fx.User(t, "Tester", suffix+"@example.test")
	fx.WorkspaceID = fx.Workspace(t, "Test", suffix)
	fx.Member(t, fx.WorkspaceID, fx.UserID, "owner")
	rt := fx.Runtime(t, "runtime", testutil.Cols{"provider": "dsh"})
	aid := fx.Agent(t, "agent", rt)
	issue := fx.Issue(t, "retry")
	id := fx.Task(t, aid, testutil.Cols{"runtime_id": rt, "issue_id": issue, "status": "running", "max_attempts": 5})
	fx.Cleanup(t, testutil.DeleteTasksWhere("parent_task_id = $1"), id)
	svc := service.NewTaskService(db.New(pool), pool, nil, events.New())
	marker := filepath.Join(t.TempDir(), "effects")
	task := Task{ID: id, RuntimeID: rt, WorkspaceID: fx.WorkspaceID, IssueID: issue, AgentID: aid}
	_, report := runDshToolJSON(t, task, marker)
	parent := util.MustParseUUID(id)
	var wg sync.WaitGroup
	start := make(chan struct{})
	transitions := make(chan bool, 4)
	for range cap(transitions) {
		wg.Go(func() {
			<-start
			_, changed, err := svc.FailTaskWithTransition(ctx, parent, report)
			if err != nil {
				t.Error(err)
			}
			transitions <- changed
		})
	}
	close(start)
	wg.Wait()
	close(transitions)
	n := 0
	for changed := range transitions {
		if changed {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("failure transitions = %d, want one", n)
	}
	count := func() int { return fx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE parent_task_id=$1", id) }
	if got := count(); got != 1 {
		t.Fatalf("retry children = %d, want one (reason=%s, no tools=%t)", got, report.FailureReason, report.NoToolCallsStarted)
	}
	failed, err := db.New(pool).GetAgentTask(ctx, parent)
	if err != nil || failed.Error.String != report.Error || failed.FailureReason.String != "agent_error.malformed_tool_json" {
		t.Fatal("expected the sanitized tool failure on the parent")
	}
	if fx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1 AND content LIKE '%PRIVATE_ARGUMENT%'", id) != 0 {
		t.Fatal("tool argument echo reached a comment")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("first attempt ran a tool")
	}
	child, err := svc.ClaimTask(ctx, util.MustParseUUID(aid))
	if err != nil || child == nil || child.ParentTaskID != parent || child.Attempt != 2 || child.MaxAttempts != 2 {
		t.Fatalf("claim retry: %v, %v", child, err)
	}
	if _, err := svc.StartTask(ctx, child.ID); err != nil {
		t.Fatal(err)
	}
	task.ID = util.UUIDToString(child.ID)
	task.PriorSessionID = child.SessionID.String
	task.PriorWorkDir = child.WorkDir.String
	result, _ := runDshToolJSON(t, task, marker)
	if result.Status != "completed" || result.Comment != "done" {
		t.Fatalf("retry status = %q, comment = %q", result.Status, result.Comment)
	}
	completed, err := svc.CompleteTask(ctx, child.ID, []byte(`{"output":"done"}`), result.SessionID, result.WorkDir, "", false, "", "")
	if err != nil || completed.Status != "completed" {
		t.Fatalf("complete retry: %v, %v", completed, err)
	}
	if _, changed, err := svc.FailTaskWithTransition(ctx, parent, report); err != nil || changed || count() != 1 {
		t.Fatalf("late duplicate changed=%t, err=%v", changed, err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "written\n" {
		t.Fatalf("effects = %q, %v", data, err)
	}
}
