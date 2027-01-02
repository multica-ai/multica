package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

func TestRunIssueCommentAddHandsUnconfirmedReplyToDaemon(t *testing.T) {
	issueID, taskID := uuid.NewString(), uuid.NewString()
	const parentID = "a9ffc12f-9c22-4a45-bf02-7c1677291cd6"
	const token = "mat_reviewer"
	replies := make(chan map[string]any, 1)
	var failures atomic.Int32
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PUT" || r.URL.Path != "/tasks/"+taskID+"/pending-issue-reply" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("wrong local delivery request")
		}
		if failures.Add(-1) >= 0 {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		var reply map[string]any
		if err := json.NewDecoder(r.Body).Decode(&reply); err != nil {
			t.Error(err)
		}
		replies <- reply
		w.WriteHeader(http.StatusNoContent)
	}))
	defer local.Close()
	keys := make(chan string, 1)
	var accepted, replayed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			keys <- r.Header.Get("Idempotency-Key")
		}
		if accepted.Load() {
			if replayed.Load() {
				w.Header().Set("Idempotent-Replayed", "true")
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"saved","question":{"questions":[]}}`)
			return
		}
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	setCLITestServerEnv(t, server.URL)
	t.Setenv("MULTICA_TOKEN", token)
	t.Setenv("MULTICA_TASK_ID", taskID)
	t.Setenv("MULTICA_TASK_ISSUE_ID", issueID)
	t.Setenv("MULTICA_TASK_ISSUE_IDENTIFIER", "TST-123")
	t.Setenv("MULTICA_DAEMON_PORT", strings.TrimPrefix(local.URL, "http://127.0.0.1:"))
	cmd := newIssueCommentAddTestCmd()
	_ = cmd.Flags().Set("content", "Changes requested")
	_ = cmd.Flags().Set("parent", parentID)
	output := captureStderr(t)
	defer output.restore()
	if err := runIssueCommentAdd(cmd, []string{"TST-123"}); err == nil {
		t.Fatal("expected comment error")
	}
	if report := output.read(); !strings.Contains(report, "daemon accepted") || !strings.Contains(report, "--replace-pending") || !strings.Contains(report, "Rerunning this exact command") {
		t.Fatalf("missing delivery status on stderr: %q", report)
	}
	if len(keys) != 1 || len(replies) != 1 {
		t.Fatalf("comment POSTs = %d, pending replies = %d, want 1 of each", len(keys), len(replies))
	}
	key, reply := <-keys, <-replies
	if key == "" || reply["idempotency_key"] != key || reply["issue_id"] != issueID || reply["parent_id"] != parentID || reply["content"] != "Changes requested" {
		t.Fatal("pending reply differs from original post")
	}

	// Replaying a receipt confirms the write, but a server that stopped
	// just after commit may still owe the lead a handoff.
	accepted.Store(true)
	replayed.Store(true)
	if err := runIssueCommentAdd(cmd, []string{issueID}); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || <-keys != key || len(replies) != 0 {
		t.Error("an exact replay must leave the pending handoff alone")
		if len(replies) != 0 {
			<-replies
		}
	}
	replayed.Store(false)
	_ = cmd.Flags().Set("content", "Network trouble")
	if err := runIssueCommentAdd(cmd, []string{issueID}); err != nil {
		t.Fatal(err)
	}
	<-keys
	if len(replies) != 0 {
		t.Error("a later comment cleared an unsent review")
		<-replies
	}

	// Only the author can decide that the earlier review is obsolete.
	if err := cmd.Flags().Set("replace-pending", "true"); err != nil {
		t.Fatal(err)
	}
	failures.Store(1) // A transient failure must not keep the old verdict.
	// The API accepts an uppercase UUID for the very same parent.
	_ = cmd.Flags().Set("parent", strings.ToUpper(parentID))
	_ = cmd.Flags().Set("content", "Approved after revisions")
	if err := runIssueCommentAdd(cmd, []string{issueID}); err != nil {
		t.Fatal(err)
	}
	select {
	case cleared := <-replies:
		if cleared["content"] != "" || cleared["idempotency_key"] != "" || cleared["replace_pending"] != true || cleared["parent_id"] != parentID || cleared["issue_id"] != issueID {
			t.Fatalf("unexpected clear: %v", cleared)
		}
	default:
		t.Fatal("revised reply left the earlier verdict pending")
	}
	if <-keys != deriveCommentIdempotencyKey(taskID, issueID, strings.ToUpper(parentID), "Approved after revisions", nil, false, nil) {
		t.Fatal("local handoff changed the original comment key")
	}
	// Retrying an explicit replacement after losing its original response
	// must not clear the handoff owed for the replacement itself.
	replayed.Store(true)
	if err := runIssueCommentAdd(cmd, []string{issueID}); err != nil {
		t.Fatal(err)
	}
	if len(replies) != 1 {
		t.Fatal("missing handoff confirmation for the replacement")
	}
	update := <-replies
	if update["idempotency_key"] != <-keys || update["replace_pending"] != true || update["content"] != "" {
		t.Errorf("replacement replay dropped its own handoff: %v", update)
	}
	replayed.Store(false)
	failures.Store(2)
	stderr := captureStderr(t)
	defer stderr.restore()
	if err := runIssueCommentAdd(cmd, []string{issueID}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.read(), "earlier draft") {
		t.Fatal("a failed local confirmation can leave a stale draft")
	}
	<-keys

	t.Chdir(t.TempDir())
	if err := os.WriteFile("questions.json", []byte(questionFileJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	ask := newIssueQuestionAskTestCmd()
	_ = ask.Flags().Set("file", "questions.json")
	_ = ask.Flags().Set("parent", parentID)
	for _, replace := range []string{"false", "true"} {
		if err := ask.Flags().Set("replace-pending", replace); err != nil {
			t.Fatal(err)
		}
		if err := runIssueQuestionAsk(ask, []string{issueID}); err != nil {
			t.Fatal(err)
		}
		<-keys
		if replace == "false" && len(replies) != 0 {
			t.Fatal("an ordinary question cleared the pending review")
		}
		if replace == "true" {
			select {
			case replaced := <-replies:
				if replaced["replace_pending"] != true || replaced["parent_id"] != parentID {
					t.Errorf("wrong question replacement: %v", replaced)
				}
			default:
				t.Fatal("explicit replacement by a question was ignored")
			}
		}
	}
}

func TestRunIssueCommentAddOnlyTransfersRetryableTaskReplies(t *testing.T) {
	issueID := uuid.NewString()
	var handoffs atomic.Int32
	var full atomic.Bool
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handoffs.Add(1)
		if full.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		http.NotFound(w, r) // An older daemon cannot accept the reply.
	}))
	defer local.Close()
	var status atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rejected", int(status.Load()))
	}))
	defer api.Close()
	setCLITestServerEnv(t, api.URL)
	t.Setenv("MULTICA_TOKEN", "mat_reviewer")
	t.Setenv("MULTICA_TASK_ID", uuid.NewString())
	t.Setenv("MULTICA_TASK_ISSUE_ID", issueID)
	t.Setenv("MULTICA_DAEMON_PORT", strings.TrimPrefix(local.URL, "http://127.0.0.1:"))
	for _, tc := range []struct {
		status      int
		target, key string
		want        int32
	}{
		{http.StatusForbidden, issueID, "", 0},
		{http.StatusUnprocessableEntity, issueID, "", 0},
		{http.StatusTooManyRequests, issueID, "", 0},
		{http.StatusBadGateway, issueID, "manual-key", 0},
		{http.StatusBadGateway, uuid.NewString(), "", 0},
		{http.StatusBadGateway, issueID, "", 1},
		{0, issueID, "", 1}, // No server listening, so no request could arrive.
	} {
		if tc.status == 0 {
			full.Store(true)
			api.Close()
		}
		status.Store(int32(tc.status))
		handoffs.Store(0)
		cmd := newIssueCommentAddTestCmd()
		_ = cmd.Flags().Set("content", "Review ready")
		_ = cmd.Flags().Set("idempotency-key", tc.key)
		stderr := captureStderr(t)
		err := runIssueCommentAdd(cmd, []string{tc.target})
		report := stderr.read()
		if tc.status == 0 && !strings.Contains(report, "queue is full") {
			t.Errorf("missing local queue warning: %q", report)
		}
		if err == nil || strings.Contains(report, "daemon accepted") || handoffs.Load() != tc.want {
			t.Errorf("status %d: error=%v, stderr=%q, handoffs=%d, want %d", tc.status, err, report, handoffs.Load(), tc.want)
		}
	}
}
