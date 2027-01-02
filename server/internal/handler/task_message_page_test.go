package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func seedTaskMessagePage(t *testing.T, taskID string) {
	t.Helper()
	rows := []testutil.Cols{
		{"id": "00000000-0000-0000-0000-000000000001", "seq": 1, "type": "text", "content": "m1"},
		{"id": "00000000-0000-0000-0000-000000000002", "seq": 2, "type": "tool_use", "tool": "Bash", "content": "m2a", "input": testutil.Raw(`'{"command":"echo hi"}'::jsonb`)},
		{"id": "00000000-0000-0000-0000-000000000003", "seq": 2, "type": "tool_result", "tool": "Bash", "output": "m2b"},
		{"id": "00000000-0000-0000-0000-000000000004", "seq": 3, "type": "text", "content": "m3"},
		{"id": "00000000-0000-0000-0000-000000000005", "seq": 4, "type": "text", "content": "m4"},
		{"id": "00000000-0000-0000-0000-000000000006", "seq": 5, "type": "text", "content": "m5"},
	}
	for _, row := range rows {
		row["task_id"] = taskID
		dbfx.Insert(t, "task_message", row)
	}
}

func taskMessagePageRequest(t *testing.T, taskID, query string) *http.Request {
	t.Helper()
	req := withURLParam(newRequest(http.MethodGet, "/api/tasks/"+taskID+"/messages/page"+query, nil), "taskId", taskID)
	return req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, db.Member{}))
}

func fetchTaskMessagePage(t *testing.T, taskID, query string) TaskMessagesPageResponse {
	t.Helper()
	var page TaskMessagesPageResponse
	testutil.Call(t, testHandler.ListTaskMessagesByUserPage, taskMessagePageRequest(t, taskID, query)).Want(http.StatusOK).JSON(&page)
	return page
}

func messageSeqs(messages []protocol.TaskMessagePayload) []int {
	out := make([]int, len(messages))
	for i, m := range messages {
		out[i] = m.Seq
	}
	return out
}

func TestTaskMessagesPagePaginationAndTieBreaker(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	taskID := seedBatchTask(t, "task-message-page")
	seedTaskMessagePage(t, taskID)

	first := fetchTaskMessagePage(t, taskID, "?limit=2")
	if got, want := messageSeqs(first.Messages), []int{4, 5}; !reflectIntsEqual(got, want) {
		t.Fatalf("first page seqs = %v, want %v", got, want)
	}
	if !first.HasMoreBefore || first.HasMoreAfter {
		t.Fatalf("first page bounds = before:%v after:%v, want true/false", first.HasMoreBefore, first.HasMoreAfter)
	}
	if first.NextCursor == nil || first.NextCursor.Seq != 4 || first.NextCursor.ID != "00000000-0000-0000-0000-000000000005" {
		t.Fatalf("first page next_cursor = %+v", first.NextCursor)
	}
	if first.PrevCursor != nil {
		t.Fatalf("first page prev_cursor = %+v, want nil", first.PrevCursor)
	}

	second := fetchTaskMessagePage(t, taskID, "?limit=2&before_seq=4&before_id=00000000-0000-0000-0000-000000000005")
	if got, want := messageSeqs(second.Messages), []int{2, 3}; !reflectIntsEqual(got, want) {
		t.Fatalf("second page seqs = %v, want %v", got, want)
	}
	if second.Messages[0].Output != "m2b" || second.Messages[1].Content != "m3" {
		t.Fatalf("second page messages = %+v, want seq 2 higher-id then seq 3", second.Messages)
	}
	if !second.HasMoreBefore || !second.HasMoreAfter {
		t.Fatalf("second page bounds = before:%v after:%v, want true/true", second.HasMoreBefore, second.HasMoreAfter)
	}
	if second.NextCursor == nil || second.NextCursor.Seq != 2 || second.NextCursor.ID != "00000000-0000-0000-0000-000000000003" {
		t.Fatalf("second page next_cursor = %+v", second.NextCursor)
	}
	if second.PrevCursor == nil || second.PrevCursor.Seq != 3 || second.PrevCursor.ID != "00000000-0000-0000-0000-000000000004" {
		t.Fatalf("second page prev_cursor = %+v", second.PrevCursor)
	}

	third := fetchTaskMessagePage(t, taskID, "?limit=2&before_seq=2&before_id=00000000-0000-0000-0000-000000000003")
	if got, want := messageSeqs(third.Messages), []int{1, 2}; !reflectIntsEqual(got, want) {
		t.Fatalf("third page seqs = %v, want %v", got, want)
	}
	if third.Messages[1].Content != "m2a" {
		t.Fatalf("third page last message = %+v, want seq 2 lower-id", third.Messages[1])
	}
	if third.HasMoreBefore || !third.HasMoreAfter || third.NextCursor != nil || third.PrevCursor == nil {
		t.Fatalf("third page = %+v, want no older cursor and a newer cursor", third)
	}

	// The id half of the cursor is part of the boundary: the row (2, id3) is
	// newer than (2, id2), so a page before (2, id2) must not return it.
	beforeTie := fetchTaskMessagePage(t, taskID, "?limit=10&before_seq=2&before_id=00000000-0000-0000-0000-000000000002")
	if got, want := messageSeqs(beforeTie.Messages), []int{1}; !reflectIntsEqual(got, want) {
		t.Fatalf("tie-break page seqs = %v, want %v", got, want)
	}

	// Forward paging uses the same keyset and returns chronological rows.
	after := fetchTaskMessagePage(t, taskID, "?limit=2&after_seq=2&after_id=00000000-0000-0000-0000-000000000002")
	if got, want := messageSeqs(after.Messages), []int{2, 3}; !reflectIntsEqual(got, want) {
		t.Fatalf("after page seqs = %v, want %v", got, want)
	}
	if !after.HasMoreBefore || !after.HasMoreAfter {
		t.Fatalf("after page bounds = before:%v after:%v, want true/true", after.HasMoreBefore, after.HasMoreAfter)
	}
	if after.NextCursor == nil || after.NextCursor.Seq != 2 || after.PrevCursor == nil || after.PrevCursor.Seq != 3 {
		t.Fatalf("after page cursors = next:%+v prev:%+v", after.NextCursor, after.PrevCursor)
	}

	// Walk older pages to the end and compare with the legacy reader.
	var all []protocol.TaskMessagePayload
	cursor := ""
	for page := 0; page < 10; page++ {
		query := "?limit=2"
		if cursor != "" {
			query += "&before_seq=" + cursor
		}
		resp := fetchTaskMessagePage(t, taskID, query)
		all = append(resp.Messages, all...)
		if !resp.HasMoreBefore {
			break
		}
		cursor = strconv.Itoa(resp.NextCursor.Seq) + "&before_id=" + resp.NextCursor.ID
	}
	if got, want := messageSeqs(all), []int{1, 2, 2, 3, 4, 5}; !reflectIntsEqual(got, want) {
		t.Fatalf("walked seqs = %v, want %v", got, want)
	}
}

func TestTaskMessagesPageValidationAndEmpty(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	taskID := seedBatchTask(t, "task-message-page-empty")
	for _, query := range []string{
		"?limit=0", "?limit=-1", "?limit=abc",
		"?before_seq=1", "?before_id=00000000-0000-0000-0000-000000000001",
		"?before_seq=abc&before_id=00000000-0000-0000-0000-000000000001",
		"?before_seq=1&before_id=not-a-uuid",
		"?after_seq=1", "?after_id=00000000-0000-0000-0000-000000000001",
		"?before_seq=1&before_id=00000000-0000-0000-0000-000000000001&after_seq=2&after_id=00000000-0000-0000-0000-000000000002",
	} {
		testutil.Call(t, testHandler.ListTaskMessagesByUserPage, taskMessagePageRequest(t, taskID, query)).Want(http.StatusBadRequest)
	}

	empty := fetchTaskMessagePage(t, taskID, "")
	if empty.Messages == nil || len(empty.Messages) != 0 {
		t.Fatalf("empty page messages = %#v, want empty array", empty.Messages)
	}
	if empty.HasMoreBefore || empty.HasMoreAfter || empty.NextCursor != nil || empty.PrevCursor != nil {
		t.Fatalf("empty page = %+v", empty)
	}
	// Limits above the cap are clamped rather than rejected.
	capped := fetchTaskMessagePage(t, taskID, "?limit=999999")
	if capped.Limit != maxTaskMessagesPageLimit {
		t.Fatalf("clamped limit = %d, want %d", capped.Limit, maxTaskMessagesPageLimit)
	}
}

func TestTaskMessagesPageClipsOversizedItem(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	taskID := seedBatchTask(t, "task-message-page-budget")
	big := strings.Repeat("x", 200<<10)
	dbfx.Insert(t, "task_message", testutil.Cols{
		"task_id": taskID,
		"seq":     1,
		"type":    "tool_result",
		"tool":    "Bash",
		"output":  big,
	})
	dbfx.Insert(t, "task_message", testutil.Cols{
		"task_id": taskID,
		"seq":     2,
		"type":    "tool_use",
		"tool":    "Bash",
		"input":   testutil.Raw(`'{"blob":"` + strings.Repeat("y", 100<<10) + `"}'::jsonb`),
	})

	page := fetchTaskMessagePage(t, taskID, "?limit=10")
	if len(page.Messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(page.Messages))
	}
	for _, m := range page.Messages {
		if !m.PayloadTruncated {
			t.Errorf("seq %d payload_truncated = false, want true", m.Seq)
		}
	}
	if got := len(page.Messages[0].Output); got > taskMessagePageItemBudget {
		t.Fatalf("clipped output bytes = %d, budget %d", got, taskMessagePageItemBudget)
	}
	if page.Messages[1].Input != nil {
		t.Fatalf("oversized input survived page budget: %v", page.Messages[1].Input)
	}
	if page.Messages[0].ID == "" || page.Messages[1].ID == "" {
		t.Fatalf("page messages missing ids: %+v", page.Messages)
	}

	// The single-message route returns the clipped row in full.
	fullReq := withURLParams(newRequest(http.MethodGet, "/api/tasks/"+taskID+"/messages/"+page.Messages[0].ID, nil), "taskId", taskID, "messageId", page.Messages[0].ID)
	fullReq = fullReq.WithContext(middleware.SetMemberContext(fullReq.Context(), testWorkspaceID, db.Member{}))
	var full protocol.TaskMessagePayload
	testutil.Call(t, testHandler.GetTaskMessageByUser, fullReq).Want(http.StatusOK).JSON(&full)
	if full.ID != page.Messages[0].ID || full.Output != big || full.PayloadTruncated {
		t.Fatalf("full message = id:%q output:%d truncated:%v, want id:%q output:%d", full.ID, len(full.Output), full.PayloadTruncated, page.Messages[0].ID, len(big))
	}

	// The legacy full endpoint remains complete and unmarked.
	req := withURLParam(newRequest(http.MethodGet, "/api/tasks/"+taskID+"/messages", nil), "taskId", taskID)
	req = req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, db.Member{}))
	var legacy []protocol.TaskMessagePayload
	testutil.Call(t, testHandler.ListTaskMessagesByUser, req).Want(http.StatusOK).JSON(&legacy)
	if len(legacy) != 2 || len(legacy[0].Output) != len(big) || legacy[0].PayloadTruncated {
		t.Fatalf("legacy transcript changed: len(output)=%d payload_truncated=%v", len(legacy[0].Output), legacy[0].PayloadTruncated)
	}
}

func TestTaskMessagesPageToolDetailsAudienceAndDaemonRoute(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	taskID, _ := restrictedTranscript(t, "task-message-page-audience")
	plainMember := createTestUserAndMember(t, "member")
	req := taskMessagePageRequest(t, taskID, "")
	req.Header.Set("X-User-ID", plainMember)
	var restricted TaskMessagesPageResponse
	testutil.Call(t, testHandler.ListTaskMessagesByUserPage, req).Want(http.StatusOK).JSON(&restricted)
	if len(restricted.Messages) != 3 || !restricted.Messages[1].DetailsHidden || restricted.Messages[1].Input != nil || restricted.Messages[1].Output != "" {
		t.Fatalf("restricted page = %+v", restricted.Messages)
	}
	// The full-message route applies the same tool-details audience.
	fullReq := withURLParams(taskMessagePageRequest(t, taskID, ""), "taskId", taskID, "messageId", restricted.Messages[1].ID)
	fullReq.Header.Set("X-User-ID", plainMember)
	var restrictedFull protocol.TaskMessagePayload
	testutil.Call(t, testHandler.GetTaskMessageByUser, fullReq).Want(http.StatusOK).JSON(&restrictedFull)
	if !restrictedFull.DetailsHidden || restrictedFull.Input != nil || restrictedFull.Output != "" {
		t.Fatalf("restricted full message = %+v", restrictedFull)
	}

	// Daemon auth sees the page in the same chronological shape.
	daemonReq := newOwnerDaemonRequest(http.MethodGet, "/api/tasks/"+taskID+"/messages/page?limit=2", nil)
	daemonReq = withURLParam(daemonReq, "taskId", taskID)
	var daemonPage TaskMessagesPageResponse
	testutil.Call(t, testHandler.ListTaskMessagesPage, daemonReq).Want(http.StatusOK).JSON(&daemonPage)
	if got, want := messageSeqs(daemonPage.Messages), []int{2, 3}; !reflectIntsEqual(got, want) {
		t.Fatalf("daemon page seqs = %v, want %v", got, want)
	}
	if !daemonPage.HasMoreBefore || daemonPage.NextCursor == nil {
		t.Fatalf("daemon page cursors = %+v", daemonPage)
	}
	// JSON shape keeps the new page fields explicit.
	body, err := json.Marshal(daemonPage)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"has_more_before":true`) || !strings.Contains(string(body), `"next_cursor"`) {
		t.Fatalf("page JSON = %s", body)
	}
}

func TestGetTaskMessageByUserRejectsOtherTaskAndInvalidID(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	taskID := seedBatchTask(t, "task-message-full-owner")
	dbfx.Insert(t, "task_message", testutil.Cols{
		"id":      "00000000-0000-0000-0000-000000000101",
		"task_id": taskID,
		"seq":     1,
		"type":    "text",
		"content": "owned",
	})
	otherTaskID := seedBatchTask(t, "task-message-full-other")
	req := withURLParams(taskMessagePageRequest(t, taskID, ""), "taskId", taskID, "messageId", "00000000-0000-0000-0000-000000000101")
	testutil.Call(t, testHandler.GetTaskMessageByUser, req).Want(http.StatusOK)

	otherReq := withURLParams(taskMessagePageRequest(t, otherTaskID, ""), "taskId", otherTaskID, "messageId", "00000000-0000-0000-0000-000000000101")
	testutil.Call(t, testHandler.GetTaskMessageByUser, otherReq).Want(http.StatusNotFound)

	badReq := withURLParams(taskMessagePageRequest(t, taskID, ""), "taskId", taskID, "messageId", "not-a-uuid")
	testutil.Call(t, testHandler.GetTaskMessageByUser, badReq).Want(http.StatusBadRequest)
}

func reflectIntsEqual(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// BenchmarkTaskMessagesPage compares the legacy full-array transcript with the
// newest 50-row cursor page on a 2,000-message run where each tool result is
// 8 KiB. Run with:
//
//	go test ./internal/handler -run '^$' -bench '^BenchmarkTaskMessagesPage$' -benchtime=3x -count=1 -benchmem
func BenchmarkTaskMessagesPage(b *testing.B) {
	if testHandler == nil || testPool == nil {
		b.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(b, "task-message-page benchmark runtime")
	agentID := dbfx.Agent(b, "task-message-page benchmark agent", runtimeID)
	issueID := dbfx.Issue(b, "task-message-page benchmark issue")
	taskID := dbfx.Task(b, agentID, testutil.Cols{
		"runtime_id": runtimeID,
		"issue_id":   issueID,
		"status":     "completed",
	})
	b.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM task_message WHERE task_id = $1`, taskID)
	})
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO task_message (task_id, seq, type, tool, output)
		SELECT $1, g, 'tool_result', 'Bash', repeat('x', 8192)
		FROM generate_series(1, 2000) g
	`, taskID); err != nil {
		b.Fatalf("seed task messages: %v", err)
	}
	request := func(path string) *http.Request {
		req := withURLParam(newRequest(http.MethodGet, path, nil), "taskId", taskID)
		return req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, db.Member{}))
	}
	for _, tc := range []struct {
		name    string
		path    string
		handler http.HandlerFunc
		check   func(*testing.B, *testutil.Response)
	}{
		{
			name:    "legacy",
			path:    "/api/tasks/" + taskID + "/messages",
			handler: testHandler.ListTaskMessagesByUser,
			check: func(b *testing.B, resp *testutil.Response) {
				var msgs []protocol.TaskMessagePayload
				resp.JSON(&msgs)
				if len(msgs) != 2000 {
					b.Fatalf("legacy rows = %d, want 2000", len(msgs))
				}
			},
		},
		{
			name:    "page50",
			path:    "/api/tasks/" + taskID + "/messages/page?limit=50",
			handler: testHandler.ListTaskMessagesByUserPage,
			check: func(b *testing.B, resp *testutil.Response) {
				var page TaskMessagesPageResponse
				resp.JSON(&page)
				if len(page.Messages) != 50 || page.Messages[0].Seq != 1951 || page.Messages[49].Seq != 2000 || !page.HasMoreBefore {
					b.Fatalf("page = %d rows, seqs %d..%d, more=%v", len(page.Messages), page.Messages[0].Seq, page.Messages[len(page.Messages)-1].Seq, page.HasMoreBefore)
				}
			},
		},
	} {
		b.Run(tc.name, func(b *testing.B) {
			// Validate the response shape before timing.
			resp := testutil.Call(b, tc.handler, request(tc.path)).Want(http.StatusOK)
			tc.check(b, resp)
			b.ReportAllocs()
			b.ResetTimer()
			var responseBytes int
			for range b.N {
				resp := testutil.Call(b, tc.handler, request(tc.path)).Want(http.StatusOK)
				responseBytes = resp.Body.Len()
			}
			b.StopTimer()
			b.ReportMetric(float64(responseBytes), "response-bytes")
		})
	}
}
