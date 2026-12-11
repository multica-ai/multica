package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAgentSuppliedCommentThroughRouter(t *testing.T) {
	issue := createIssue(t, "Agent-supplied history")
	foreignIssue := createIssue(t, "Other issue")
	t.Cleanup(func() {
		for _, id := range []string{issue, foreignIssue} {
			clearTasks(t, id)
			authRequest(t, http.MethodDelete, "/api/issues/"+id, nil).Body.Close()
		}
	})
	agent := getAgentID(t)
	parent := postComment(t, issue, "What is the threshold?", nil)
	foreignParent := postComment(t, foreignIssue, "Different question", nil)
	ctx := t.Context()
	var parentRevision, issueRevision int64
	if err := testPool.QueryRow(ctx, `SELECT revision FROM comment WHERE id=$1`, parent).Scan(&parentRevision); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `SELECT revision FROM issue WHERE id=$1`, issue).Scan(&issueRevision); err != nil {
		t.Fatal(err)
	}
	path := "/api/issues/" + issue + "/comments"
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := testPool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// An explicit approval wait and an unfiltered wait would both take the
	// request if this were an ordinary member comment.
	ruleIDs := make([]string, 0, 2)
	for _, ownerOnly := range []bool{true, false} {
		rule := map[string]any{"kind": "event", "mode": "once", "agent_id": agent,
			"event_types": []string{"comment.created", "comment.unresolved", "issue.updated"}, "instruction": "Wait for approval"}
		if ownerOnly {
			rule["filter_actor_type"] = "member"
			rule["filter_actor_id"] = testUserID
		}
		res := authRequest(t, http.MethodPost, "/api/issues/"+issue+"/wakeups", rule)
		if res.StatusCode != http.StatusCreated {
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			t.Fatalf("arm wait: %d %s", res.StatusCode, body)
		}
		var saved struct{ ID string }
		readJSON(t, res, &saved)
		ruleIDs = append(ruleIDs, saved.ID)
	}
	receiptCount := func() int {
		return count(`SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id::text=ANY($1)`, ruleIDs)
	}
	body := map[string]any{
		"content":   fmt.Sprintf("Approved [@Agent](mention://agent/%s)", agent),
		"parent_id": parent, "expected_parent_revision": parentRevision, "expected_issue_revision": issueRevision,
	}
	post := func(key, workspace, token string, input map[string]any, status int) map[string]any {
		t.Helper()
		data, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, testServer.URL+path+"/agent-supplied", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Workspace-ID", workspace)
		req.Header.Set("Idempotency-Key", key)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			out, _ := io.ReadAll(res.Body)
			t.Fatalf("agent-supplied write: got %d, want %d: %s", res.StatusCode, status, out)
		}
		var got map[string]any
		if status == http.StatusCreated || status == http.StatusOK {
			if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
				t.Fatal(err)
			}
			got["replayed"] = res.Header.Get("Idempotent-Replayed") == "true"
		}
		return got
	}
	key := uuid.NewString()
	write := func(replay bool) map[string]any {
		t.Helper()
		// An explicitly built CLI can be tested against the same real router
		// and disposable database, without installing or starting a daemon.
		if binary := os.Getenv("MULTICA_TEST_COMMENT_CLI"); binary != "" {
			cmd := exec.CommandContext(ctx, binary, "issue", "comment", "add-agent-supplied", issue,
				"--content-stdin", "--request-id", key, "--parent", parent,
				"--expected-parent-revision", strconv.FormatInt(parentRevision, 10),
				"--expected-issue-revision", strconv.FormatInt(issueRevision, 10))
			cmd.Dir = t.TempDir()
			cmd.Env = []string{"HOME=" + t.TempDir(), "MULTICA_SERVER_URL=" + testServer.URL,
				"MULTICA_WORKSPACE_ID=" + testWorkspaceID, "MULTICA_TOKEN=" + testToken}
			cmd.Stdin = strings.NewReader(body["content"].(string))
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			data, err := cmd.Output()
			if err != nil {
				t.Fatalf("agent-supplied CLI: %v: %s", err, stderr.String())
			}
			var got map[string]any
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			return got
		}
		status := http.StatusCreated
		if replay {
			status = http.StatusOK
		}
		return post(key, testWorkspaceID, testToken, body, status)
	}

	post(uuid.NewString(), testWorkspaceID, testToken, map[string]any{
		"content": "wrong issue", "parent_id": foreignParent, "expected_parent_revision": 1,
	}, http.StatusConflict)
	post(uuid.NewString(), testWorkspaceID, testToken, map[string]any{
		"content": "stale parent", "parent_id": parent, "expected_parent_revision": parentRevision + 1,
	}, http.StatusConflict)
	post(uuid.NewString(), uuid.NewString(), testToken, body, http.StatusNotFound)
	first, replay := write(false), write(true)
	if first["id"] == "" || first["id"] == nil || first["id"] != replay["id"] ||
		first["replayed"] != false || replay["replayed"] != true || first["parent_id"] != parent ||
		first["actor_source"] != "agent_supplied" || first["author_type"] != "member" || first["author_id"] != testUserID {
		t.Fatalf("bad history receipts: first=%v replay=%v", first, replay)
	}
	post(key, testWorkspaceID, testToken, map[string]any{"content": "different"}, http.StatusUnprocessableEntity)

	var comments []map[string]any
	readJSON(t, authRequest(t, http.MethodGet, path, nil), &comments)
	if len(comments) != 2 || comments[1]["id"] != first["id"] || comments[1]["actor_source"] != "agent_supplied" {
		t.Fatalf("history must contain the parent and one agent-supplied reply: %v", comments)
	}
	if n := receiptCount(); n != 0 {
		t.Fatalf("agent-supplied comment captured %d wakeup receipts", n)
	}
	if n := count(`SELECT count(*) FROM agent_task_queue WHERE issue_id=$1`, issue); n != 0 {
		t.Fatalf("agent-supplied comment created %d tasks", n)
	}
	if n := count(`SELECT count(*) FROM issue WHERE id=$1 AND revision=$2`, issue, issueRevision); n != 1 {
		t.Fatal("agent-supplied comment modified the issue")
	}

	direct := postComment(t, issue, "Approved", &parent)
	if n := receiptCount(); n != 2 {
		t.Fatalf("direct owner reply must fire both waits; got %d receipts", n)
	}
	if n := count(`SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id::text=ANY($1)
		AND payload->>'actor_type'='member' AND payload->>'actor_id'=$2 AND payload->>'comment_id'=$3`,
		ruleIDs, testUserID, direct); n != 2 {
		t.Fatalf("approval waits got wrong actor or comment: %d matching receipts", n)
	}
}
