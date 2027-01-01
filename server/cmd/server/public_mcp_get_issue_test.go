package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
)

// get_issue against the real comment API: a long discussion pages through
// every thread, reply, and pin once, past the backend's thread cap and with
// the window size of the first call; a long reply reads back whole; and
// reading a comment by ID follows the issue's access rules.
func TestPublicMCPGetIssuePagesLongDiscussion(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	const maxResultBytes = 60_000

	fx := dbfx.New(testPool, testWorkspaceID, testUserID)
	slug := "mcp-paging-" + uuid.NewString()[:8]
	fx.WorkspaceID = fx.Workspace(t, "MCP Paging", slug)
	fx.Member(t, fx.WorkspaceID, fx.UserID, "owner")
	outsider := fx.User(t, "MCP Outsider", "mcp-outsider-"+uuid.NewString()+"@example.test")
	fx.Member(t, fx.WorkspaceID, outsider, "member")
	fx.Cleanup(t, `DELETE FROM mcp_call_log WHERE workspace_id = $1`, fx.WorkspaceID)

	private := fx.Project(t, "Private", dbfx.Cols{"visibility": "private"})
	fx.InsertNoID(t, "project_member", dbfx.Cols{
		"workspace_id": fx.WorkspaceID,
		"project_id":   private,
		"user_id":      fx.UserID,
		"added_by":     fx.UserID,
	}, "workspace_id = $1 AND project_id = $2 AND user_id = $3", fx.WorkspaceID, private, fx.UserID)
	issueID := fx.Issue(t, "Long discussion", dbfx.Cols{"project_id": private})
	otherIssue := fx.Issue(t, "Other issue")
	fx.Cleanup(t, `DELETE FROM comment WHERE issue_id = $1`, issueID)

	// More thread roots than the backend returns at once (2,000), with short
	// bodies one second apart so their order is unambiguous; 150 of them are
	// pinned, and the newest carries a long thread.
	const threadCount, pinCount = 2_030, 150
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, created_at,
		                     pinned_at, pinned_by_type, pinned_by_id)
		SELECT $1, $2, 'member', $3, 'Thread ' || g || ': ' || repeat('status update ', 25), 'comment',
		       now() - interval '1 day' + g * interval '1 second',
		       CASE WHEN g % 10 = 0 AND g <= $4 * 10 THEN now() END,
		       CASE WHEN g % 10 = 0 AND g <= $4 * 10 THEN 'member' END,
		       CASE WHEN g % 10 = 0 AND g <= $4 * 10 THEN $3::uuid END
		FROM generate_series(1, $5::int) AS g
	`, issueID, fx.WorkspaceID, fx.UserID, pinCount, threadCount); err != nil {
		t.Fatalf("insert threads: %v", err)
	}
	var rootID string
	if err := testPool.QueryRow(ctx, `
		SELECT id FROM comment WHERE issue_id = $1 ORDER BY created_at DESC, id DESC LIMIT 1
	`, issueID).Scan(&rootID); err != nil {
		t.Fatalf("find newest root: %v", err)
	}
	longReply := strings.Repeat("stack frame at \"handler.go:42\" 🚀\n", 6000)
	var replyIDs []string
	for i := 0; i < 70; i++ {
		body := "reply " + strings.Repeat("x", 1500)
		if i == 60 {
			body = longReply
		}
		var id string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, parent_id, created_at)
			VALUES ($1, $2, 'member', $3, $4, 'comment', $5, now() - interval '1 hour' + $6 * interval '1 millisecond')
			RETURNING id
		`, issueID, fx.WorkspaceID, fx.UserID, body, rootID, i).Scan(&id); err != nil {
			t.Fatalf("insert reply %d: %v", i, err)
		}
		replyIDs = append(replyIDs, id)
	}

	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{})
	ownerToken := mintScopedPATDirect(t, fx.UserID, []string{auth.PATScopeMCPRead}, fx.WorkspaceID)
	outsiderToken := mintScopedPATDirect(t, outsider, []string{auth.PATScopeMCPRead}, fx.WorkspaceID)

	call := func(token string, args map[string]any) (map[string]any, string) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "get_issue", "arguments": args},
		})
		req := httptest.NewRequest(http.MethodPost, "/w/"+slug+"/mcp", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var env struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &env) != nil || len(env.Result.Content) == 0 {
			t.Fatalf("unexpected MCP response: status=%d body=%s", rec.Code, rec.Body.String())
		}
		text := env.Result.Content[0].Text
		if env.Result.IsError {
			return nil, text
		}
		if len(text) > maxResultBytes {
			t.Fatalf("get_issue %v returned %d bytes, over the limit", args, len(text))
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(text), &payload); err != nil {
			t.Fatalf("get_issue %v returned invalid JSON: %v", args, err)
		}
		return payload, ""
	}
	mustCall := func(args map[string]any) map[string]any {
		t.Helper()
		payload, errText := call(ownerToken, args)
		if errText != "" {
			t.Fatalf("get_issue %v failed: %s", args, errText)
		}
		return payload
	}
	// readAll follows next_cursor and returns the comment IDs of every page,
	// oldest page first.
	readAll := func(args map[string]any, key string) ([]string, int) {
		t.Helper()
		nextKey := "next_cursor"
		if key == "pinned_comments" {
			nextKey = "pinned_next_cursor"
		}
		var pages [][]string
		for {
			if len(pages) > 100 {
				t.Fatalf("still paging after 100 pages")
			}
			payload := mustCall(args)
			var ids []string
			for _, c := range payload[key].([]any) {
				ids = append(ids, c.(map[string]any)["id"].(string))
			}
			pages = append(pages, ids)
			next, ok := payload[nextKey].(string)
			if !ok {
				break
			}
			args = map[string]any{"issue": args["issue"], "thread_id": args["thread_id"], "cursor": next}
		}
		// An expanded thread lists its root first on the first page only.
		var all []string
		if args["thread_id"] != nil {
			all, pages[0] = []string{pages[0][0]}, pages[0][1:]
		}
		for i := len(pages) - 1; i >= 0; i-- {
			all = append(all, pages[i]...)
		}
		return all, len(pages)
	}

	var wantThreads, wantPins []string
	rows, err := testPool.Query(ctx, `
		SELECT id, pinned_at IS NOT NULL FROM comment
		WHERE issue_id = $1 AND parent_id IS NULL ORDER BY created_at, id
	`, issueID)
	if err != nil {
		t.Fatalf("list roots: %v", err)
	}
	for rows.Next() {
		var id string
		var pinned bool
		if err := rows.Scan(&id, &pinned); err != nil {
			t.Fatalf("scan root: %v", err)
		}
		wantThreads = append(wantThreads, id)
		if pinned {
			wantPins = append(wantPins, id)
		}
	}
	rows.Close()

	// Field selection still uses the authorized issue detail endpoint. The
	// issue ID used to read replies stays out of the selected fields.
	selected := map[string]any{"issue": issueID, "fields": []string{"identifier", "status"}}
	page := mustCall(selected)
	detail := page["issue"].(map[string]any)
	if len(page) != 2 || len(detail) != 2 || detail["identifier"] == nil || detail["status"] == nil {
		t.Fatal("expected only the workspace, identifier and status")
	}
	if _, errText := call(outsiderToken, selected); !strings.Contains(errText, "not found") {
		t.Fatalf("private issue lookup with fields returned %q", errText)
	}
	if _, errText := call(ownerToken, map[string]any{"issue": issueID, "fields": []string{"unknown"}}); !strings.Contains(errText, "unknown field") {
		t.Fatalf("unknown field returned %q", errText)
	}
	page = mustCall(map[string]any{
		"issue": detail["identifier"], "fields": []string{"status"}, "thread_id": rootID, "comment_limit": 1,
	})
	if len(page["issue"].(map[string]any)) != 1 || page["pinned_comments"] != nil || len(page["comments"].([]any)) != 2 {
		t.Fatal("expected status, root and one reply without pins")
	}
	page = mustCall(map[string]any{
		"issue": issueID, "fields": []string{"title"}, "include_pinned": true, "include_comments": false,
	})
	if page["comment_threads"] != nil || page["pinned_next_cursor"] == nil || len(page["pinned_comments"].([]any)) == 0 {
		t.Fatal("expected a page of pins without thread summaries")
	}
	nextPins := mustCall(map[string]any{
		"issue": issueID, "cursor": page["pinned_next_cursor"], "include_pinned": true, "include_comments": false,
	})
	if len(nextPins["pinned_comments"].([]any)) == 0 || nextPins["comment_threads"] != nil {
		t.Fatal("expected a continuation with older pins only")
	}

	// Thread summaries: every thread once, in order, past the backend cap.
	threads, pageCount := readAll(map[string]any{"issue": issueID}, "comment_threads")
	if len(threads) != threadCount || strings.Join(threads, ",") != strings.Join(wantThreads, ",") {
		t.Fatalf("summaries: %d threads over %d pages; want all %d once and in order", len(threads), pageCount, threadCount)
	}

	// Pinned comments: every pin once, in order, through pinned_next_cursor.
	pins, pageCount := readAll(map[string]any{"issue": issueID}, "pinned_comments")
	if pageCount < 2 || len(pins) != pinCount || strings.Join(pins, ",") != strings.Join(wantPins, ",") {
		t.Fatalf("pins: %d over %d pages; want all %d once and in order", len(pins), pageCount, pinCount)
	}

	// Expanded thread: the root first, then all 70 replies once, in order,
	// with follow-up calls that leave comment_limit out.
	got, pageCount := readAll(map[string]any{"issue": issueID, "thread_id": rootID, "comment_limit": 50}, "comments")
	if pageCount < 3 || len(got) != 71 || got[0] != rootID || strings.Join(got[1:], ",") != strings.Join(replyIDs, ",") {
		t.Fatalf("thread: %d comments over %d pages; want the root and 70 replies in order", len(got), pageCount)
	}

	// The long reply reads back byte for byte.
	var b strings.Builder
	args := map[string]any{"issue": issueID, "content_of": replyIDs[60]}
	for part := 0; ; part++ {
		if part > 10 {
			t.Fatalf("still reading the long reply after 10 parts")
		}
		payload := mustCall(args)
		b.WriteString(payload["content"].(string))
		next, ok := payload["next_offset"]
		if !ok {
			break
		}
		args = map[string]any{"issue": issueID, "content_of": replyIDs[60], "offset": next}
	}
	if b.String() != longReply {
		t.Fatalf("long reply read back as %d bytes, want %d", b.Len(), len(longReply))
	}

	// A member outside the private project cannot read the comment, and a
	// comment cannot be read through another issue.
	if _, errText := call(outsiderToken, map[string]any{"issue": issueID, "content_of": replyIDs[60]}); !strings.Contains(errText, "not found") {
		t.Fatalf("outsider read the private comment: %q", errText)
	}
	if _, errText := call(ownerToken, map[string]any{"issue": otherIssue, "content_of": replyIDs[60]}); !strings.Contains(errText, "comment not found") {
		t.Fatalf("comment read through another issue: %q", errText)
	}
}
