package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A server that ignores the new completion field must not be advertised to
// a task CLI as able to recover a reply.
func TestPendingIssueReplyRequiresServerSupport(t *testing.T) {
	task := Task{ID: "run", IssueID: "issue", IssueIdentifier: "TST-123"}
	env := func() map[string]string {
		return taskMulticaEnvironment(task, "codex", "reviewer", "mat_fixture", "", "", "https://example.test", 1234, 0, "")
	}
	if values := env(); values["MULTICA_TASK_ISSUE_ID"] != "" || values["MULTICA_TASK_ISSUE_IDENTIFIER"] != "" {
		t.Fatal("enabled comment recovery on an old server")
	}
	if err := json.Unmarshal([]byte(`{"reply_recovery_supported":true}`), &task); err != nil {
		t.Fatal(err)
	}
	if values := env(); values["MULTICA_TASK_ISSUE_ID"] != "issue" || values["MULTICA_TASK_ISSUE_IDENTIFIER"] != "TST-123" {
		t.Fatal("missing claim target for offline issue resolution")
	}
}

// The CLI lost its POST, then the daemon lost its /complete. A fresh daemon
// must still have the original reply and key without the task credential.
func TestTerminalReportReplaysPendingIssueReplyAfterRestart(t *testing.T) {
	received := make(chan protocol.TaskCompletedPayload, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/tasks/task/complete" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		var result protocol.TaskCompletedPayload
		if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
			t.Error(err)
		}
		received <- result
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	cfg := Config{ServerBaseURL: srv.URL, WorkspacesRoot: t.TempDir(), DaemonID: "daemon-1"}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(cfg, logger)
	d.terminalReportSend = func(context.Context, terminalTaskReport, []time.Duration) error { return errors.New("offline") }
	ln, err := d.listenHealth()
	if err != nil {
		t.Fatal(err)
	}
	go d.serveHealth(t.Context(), ln, time.Now())
	token := "mat_" + strings.Repeat("de", 20)
	key := protocol.TaskCommentKeyPrefix + strings.Repeat("a1", 32)
	d.registerActiveRepoCheckoutTask(token, activeRepoCheckoutTask{
		TaskID: "task", IssueID: "issue", TaskCtx: t.Context(), ReplyRecoverySupported: true,
	})
	body := `{"issue_id":"issue","content":"Changes requested ` + token + `","idempotency_key":"` + key + `"}`
	send := func(task, credential, payload string, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, "http://"+ln.Addr().String()+"/tasks/"+task+"/pending-issue-reply", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+credential)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("reply handoff = %d, want %d", resp.StatusCode, want)
		}
	}
	send("task", "unknown", body, http.StatusUnauthorized)
	send("other", token, body, http.StatusForbidden)
	send("task", token, strings.Replace(body, `"issue"`, `"other"`, 1), http.StatusForbidden)
	send("task", token, strings.Replace(body, `"content"`, `"parent_id":"other","content"`, 1), http.StatusForbidden)
	send("task", token, strings.Replace(body, key, "cli-task-v1:"+token, 1), http.StatusBadRequest)
	send("task", token, body, http.StatusNoContent)
	// A receipt replay confirms the original comment but may still need
	// to repair dispatch. Keep only a matching draft in that case.
	send("task", token, `{"issue_id":"issue","idempotency_key":"`+key+`"}`, http.StatusNoContent)
	pendingReply := d.clearActiveRepoCheckoutTask(token)
	send("task", token, body, http.StatusUnauthorized)
	d.reportTaskResult(t.Context(), "task", TaskResult{Status: "completed", Comment: "done", pendingIssueReply: pendingReply}, logger)
	raw, err := os.ReadFile(filepath.Join(d.terminalReports.dir, terminalReportFileName("task")))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), token) || !strings.Contains(string(raw), "[REDACTED_MULTICA_TOKEN]") {
		t.Fatal("queue did not redact the task credential")
	}
	var record struct{ Version int }
	if err := json.Unmarshal(raw, &record); err != nil || record.Version <= 1 {
		t.Fatal("a v1 daemon would acknowledge the report without sending its reply")
	}
	next := New(cfg, logger)
	if pending, delivered := next.replayPendingTerminalReports(t.Context()); pending != 0 || delivered != 1 {
		t.Fatalf("pending=%d, delivered=%d, want 0/1", pending, delivered)
	}
	result := <-received
	if got := result.PendingIssueReply; got == nil || got.Content != "Changes requested [REDACTED_MULTICA_TOKEN]" || got.IdempotencyKey != key || result.Output != "done" {
		t.Fatalf("incomplete terminal report: %+v", result)
	}
}

// Both usage and the last status poll can stall during the same outage as
// the comment POST. Neither may leave a finished review only in memory.
func TestPendingIssueReplyDurableBeforeFinalNetworkCalls(t *testing.T) {
	for _, status := range []string{"running", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			cfg := Config{WorkspacesRoot: t.TempDir(), DaemonID: "test"}
			d := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
			var usage, complete atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/usage"):
					usage.Add(1)
					queued, err := d.terminalReports.list()
					if err != nil || len(queued) != 1 || queued[0].report.pendingIssueReply.Content != "Changes requested" {
						t.Error("reply not durable before usage report")
					}
					if _, delivered := d.replayPendingTerminalReports(r.Context()); delivered != 0 {
						t.Error("replayed before status check")
					}
				case strings.HasSuffix(r.URL.Path, "/status"):
					_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
				case strings.HasSuffix(r.URL.Path, "/complete"):
					complete.Add(1)
				}
			}))
			defer srv.Close()
			d.client.baseURL = srv.URL
			d.runtimeIndex["rt"] = Runtime{ID: "rt", Provider: "claude"}
			d.runner = taskRunnerFunc(func(context.Context, Task, string, int, *slog.Logger) (TaskResult, error) {
				return TaskResult{Status: "completed", Comment: "done", Usage: []TaskUsageEntry{{InputTokens: 1}},
					pendingIssueReply: protocol.PendingIssueReply{IssueID: "issue", Content: "Changes requested", IdempotencyKey: protocol.TaskCommentKeyPrefix + strings.Repeat("ab", 32)}}, nil
			})
			d.handleTask(t.Context(), Task{ID: "task", RuntimeID: "rt", WorkspaceID: "ws", IssueID: "issue", Agent: &AgentData{Name: "reviewer"}}, newTestTaskSlot(0))
			var want int32 = 1
			if status == "cancelled" {
				want = 0
			}
			if usage.Load() != 1 || complete.Load() != want {
				t.Fatalf("usage=%d, complete=%d, want 1/%d", usage.Load(), complete.Load(), want)
			}
			if pending, delivered := d.replayPendingTerminalReports(t.Context()); pending != 0 || delivered != 0 {
				t.Fatalf("replayed a settled %s task", status)
			}
		})
	}
}

// A v2 record stripped of its reply must not turn into a successful v1
// completion. Acknowledge only records the daemon can replay intact.
func TestTerminalReportRequiresIntactPendingIssueReply(t *testing.T) {
	record, err := persistedTerminalReport(terminalTaskReport{taskID: "task", kind: terminalTaskReportComplete}, time.Now())
	if err != nil || record.Version != 1 {
		t.Fatalf("ordinary report version=%d err=%v", record.Version, err)
	}
	record.Version = 2
	for _, reply := range []protocol.PendingIssueReply{
		{},
		{IssueID: "issue", Content: "review"},
		{IssueID: "issue", IdempotencyKey: protocol.TaskCommentKeyPrefix + strings.Repeat("aa", 32)},
	} {
		record.PendingIssueReply = reply
		if _, err := record.terminalReport(); err == nil {
			t.Error("accepted incomplete reply")
		}
	}
}
