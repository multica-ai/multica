package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		if r.URL.Path != "/api/daemon/tasks/task/complete-with-replies" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		var result protocol.TaskCompletedPayload
		if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
			t.Error(err)
		}
		received <- result
		_ = json.NewEncoder(w).Encode(protocol.TaskReplyReceipt{SettledIssueReplyKeys: []string{result.PendingIssueReply.IdempotencyKey}})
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
	d.reportTaskResult(t.Context(), "task", TaskResult{Status: "completed", Comment: "done", pendingIssueReplies: pendingReply}, logger)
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
					if err != nil || len(queued) != 1 || len(queued[0].report.pendingIssueReplies) != 1 || queued[0].report.pendingIssueReplies[0].Content != "Changes requested" {
						t.Error("reply not durable before usage report")
					}
					if _, delivered := d.replayPendingTerminalReports(r.Context()); delivered != 0 {
						t.Error("replayed before status check")
					}
				case strings.HasSuffix(r.URL.Path, "/status"):
					_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
				case strings.HasSuffix(r.URL.Path, "/complete-with-replies"):
					complete.Add(1)
					_ = json.NewEncoder(w).Encode(protocol.TaskReplyReceipt{SettledIssueReplyKeys: []string{protocol.TaskCommentKeyPrefix + strings.Repeat("ab", 32)}})
				}
			}))
			defer srv.Close()
			d.client.baseURL = srv.URL
			d.runtimeIndex["rt"] = Runtime{ID: "rt", Provider: "claude"}
			d.runner = taskRunnerFunc(func(context.Context, Task, string, int, *slog.Logger) (TaskResult, error) {
				return TaskResult{Status: "completed", Comment: "done", Usage: []TaskUsageEntry{{InputTokens: 1}},
					pendingIssueReplies: []protocol.PendingIssueReply{{IssueID: "issue", Content: "Changes requested", IdempotencyKey: protocol.TaskCommentKeyPrefix + strings.Repeat("ab", 32)}}}, nil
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

// A load balancer may send a new daemon to different server versions.
// Retain the original result across restarts until its own key is settled.
func TestTerminalReportRequiresReplyReceipt(t *testing.T) {
	key := protocol.TaskCommentKeyPrefix + strings.Repeat("c1", 32)
	var attempt atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req protocol.TaskCompletedPayload
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.PendingIssueReply == nil ||
			req.PendingIssueReply.IdempotencyKey != key || req.PendingIssueReply.Content != "Changes requested" {
			t.Errorf("missing original reply: %v", err)
		}
		switch attempt.Add(1) {
		case 1:
			// Older replicas can return an ordinary success while
			// ignoring a field they don't recognize.
			io.WriteString(w, `{"status":"completed"}`)
		case 2:
			http.NotFound(w, r)
		case 3:
			io.WriteString(w, `{"settled_issue_reply_keys":["another key"]}`)
		default:
			io.WriteString(w, `{"settled_issue_reply_keys":["`+key+`"]}`)
		}
	}))
	defer srv.Close()
	cfg := Config{ServerBaseURL: srv.URL, WorkspacesRoot: t.TempDir(), DaemonID: "daemon-1"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(cfg, log)
	d.terminalReportSend = func(context.Context, terminalTaskReport, []time.Duration) error { return errors.New("offline") }
	d.reportTaskResult(t.Context(), "task", TaskResult{Status: "completed", Comment: "done",
		pendingIssueReplies: []protocol.PendingIssueReply{{IssueID: "issue", Content: "Changes requested", IdempotencyKey: key}}}, log)
	for i, want := range []int{1, 1, 1, 0} {
		next := New(cfg, log)
		if pending, delivered := next.replayPendingTerminalReports(t.Context()); pending != want || delivered != 1-want {
			t.Fatalf("attempt %d: pending=%d delivered=%d, want pending=%d", i+1, pending, delivered, want)
		}
	}
	if count := attempt.Load(); count != 4 {
		t.Fatalf("attempts = %d, want 4", count)
	}
}

func TestTerminalReportKeepsIndependentIssueReplies(t *testing.T) {
	first := protocol.TaskCommentKeyPrefix + strings.Repeat("a1", 32)
	second := protocol.TaskCommentKeyPrefix + strings.Repeat("b2", 32)
	third := protocol.TaskCommentKeyPrefix + strings.Repeat("c3", 32)
	var attempt atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Replies []protocol.PendingIssueReply `json:"pending_issue_replies"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if len(req.Replies) != 2 || req.Replies[0].IdempotencyKey != second || req.Replies[0].ParentID != "b" ||
			req.Replies[1].IdempotencyKey != third || req.Replies[1].ParentID != "a" {
			t.Errorf("lost, duplicated or replaced a different thread's draft: %+v", req.Replies)
		}
		keys := []string{second}
		if attempt.Add(1) > 1 {
			keys = append(keys, third)
		}
		_ = json.NewEncoder(w).Encode(protocol.TaskReplyReceipt{SettledIssueReplyKeys: keys})
	}))
	defer srv.Close()
	cfg := Config{ServerBaseURL: srv.URL, WorkspacesRoot: t.TempDir(), DaemonID: "multi"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(cfg, log)
	d.terminalReportSend = func(context.Context, terminalTaskReport, []time.Duration) error { return errors.New("offline") }
	ln, err := d.listenHealth()
	if err != nil {
		t.Fatal(err)
	}
	go d.serveHealth(t.Context(), ln, time.Now())
	d.registerActiveRepoCheckoutTask("token", activeRepoCheckoutTask{
		TaskID: "task", IssueID: "issue", TriggerCommentID: "a", CoalescedCommentIDs: []string{"b"}, TaskCtx: t.Context(), ReplyRecoverySupported: true,
	})
	send := func(parent, content, key string, replace bool, want int) {
		t.Helper()
		update := protocol.PendingIssueReplyUpdate{
			PendingIssueReply: protocol.PendingIssueReply{IssueID: "issue", ParentID: parent, Content: content, IdempotencyKey: key},
			ReplacePending:    replace,
		}
		body, err := json.Marshal(update)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, "http://"+ln.Addr().String()+"/tasks/task/pending-issue-reply", strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer token")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("reply to %s: %d, want %d", parent, res.StatusCode, want)
		}
	}
	send("a", "first review", first, false, http.StatusNoContent)
	send("b", "other review", second, false, http.StatusNoContent)
	send("b", "other review", second, false, http.StatusNoContent)
	send("b", "", "", false, http.StatusNoContent) // A routine update from an older CLI.
	for i := range protocol.MaxPendingIssueReplies - 2 {
		send("a", "additional finding", fmt.Sprintf("%s%064x", protocol.TaskCommentKeyPrefix, i), false, http.StatusNoContent)
	}
	send("b", "one too many", protocol.TaskCommentKeyPrefix+strings.Repeat("ff", 32), false, http.StatusTooManyRequests)
	// An explicit replacement can still make room in its own thread.
	send("a", "", "", true, http.StatusNoContent)
	send("a", "first review", first, false, http.StatusNoContent)
	send("a", "revised", third, true, http.StatusNoContent)
	send("a", "", third, true, http.StatusNoContent) // Exact replay of the replacement.
	d.reportTaskResult(t.Context(), "task", TaskResult{Status: "completed", Comment: "done",
		pendingIssueReplies: d.clearActiveRepoCheckoutTask("token")}, log)
	for i, want := range []int{1, 0} {
		next := New(cfg, log)
		if pending, delivered := next.replayPendingTerminalReports(t.Context()); pending != want || delivered != 1-want {
			t.Fatalf("receipt %d: pending=%d, delivered=%d", i+1, pending, delivered)
		}
	}
}

func TestTerminalReportRejectsAmbiguousReplyBatch(t *testing.T) {
	reply := protocol.PendingIssueReply{IssueID: "issue", Content: "Finding", IdempotencyKey: protocol.TaskCommentKeyPrefix + strings.Repeat("ab", 32)}
	other := protocol.PendingIssueReply{IssueID: "other", Content: "Question", IdempotencyKey: protocol.TaskCommentKeyPrefix + strings.Repeat("cd", 32)}
	for _, batch := range [][]protocol.PendingIssueReply{{}, {reply}, {reply, {}}, {reply, reply}, {reply, other}} {
		record := persistedTerminalTaskReport{Version: 3, Kind: "complete", TaskID: "task", PendingIssueReplies: batch}
		if _, err := record.terminalReport(); err == nil {
			t.Errorf("accepted damaged or ambiguous reply batch: %+v", batch)
		}
	}
}

func TestTerminalReportEmptyDraftsStayIdempotent(t *testing.T) {
	store := newTerminalReportStore(Config{WorkspacesRoot: t.TempDir(), ServerBaseURL: "https://api.example.test", DaemonID: "daemon-1"})
	report := terminalTaskReport{taskID: "task", kind: terminalTaskReportComplete, output: "done"}
	if err := store.enqueue(report); err != nil {
		t.Fatal(err)
	}
	// Explicitly replacing the last draft leaves a zero-length slice.
	report.pendingIssueReplies = []protocol.PendingIssueReply{}
	if err := store.enqueue(report); err != nil {
		t.Errorf("unchanged completion became a conflicting payload: %v", err)
	}
}
