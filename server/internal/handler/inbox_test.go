package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func inboxRequest(method, path, workspaceID string) *http.Request {
	return testutil.WithHeaders(
		testutil.JSONRequest(method, path, nil),
		"X-User-ID", testUserID,
		"X-Workspace-ID", workspaceID,
	)
}

func inboxWorkspaceHandler(handler http.HandlerFunc) http.HandlerFunc {
	return middleware.RequireWorkspaceMember(testHandler.Queries)(handler).ServeHTTP
}

func TestListInboxProjectsCurrentIssueStatusAndPriority(t *testing.T) {
	workspaceID := dbfx.Workspace(t, "Inbox filter projections", "inbox-filter-"+uuid.NewString())
	dbfx.Member(t, workspaceID, testUserID, "owner")
	projectID := dbfx.Project(t, "Projected project", testutil.Cols{"workspace_id": workspaceID})
	labelID := dbfx.Insert(t, "issue_label", testutil.Cols{"workspace_id": workspaceID, "name": "bug", "color": "#f00", "resource_type": "issue"})
	issueID := dbfx.Issue(t, "Filtered issue", testutil.Cols{
		"workspace_id":  workspaceID,
		"status":        "in_review",
		"priority":      "high",
		"project_id":    projectID,
		"assignee_type": "member",
		"assignee_id":   testUserID,
		"due_date":      "2026-03-11",
	})
	dbfx.Exec(t, `INSERT INTO issue_to_label (issue_id, label_id) VALUES ($1, $2)`, issueID, labelID)
	dbfx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id":   workspaceID,
		"recipient_type": "member",
		"recipient_id":   testUserID,
		"type":           "system",
		"severity":       "info",
		"title":          "Issue-less",
	})
	dbfx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id":   workspaceID,
		"recipient_type": "member",
		"recipient_id":   testUserID,
		"type":           "status_changed",
		"severity":       "info",
		"issue_id":       issueID,
		"title":          "Projected issue",
	})

	var items []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox),
		inboxRequest(http.MethodGet, "/api/inbox", workspaceID)).
		Want(http.StatusOK).
		JSON(&items)

	if len(items) != 2 {
		t.Fatalf("inbox items = %d, want 2: %+v", len(items), items)
	}
	if items[1].IssueID != nil {
		items[0], items[1] = items[1], items[0]
	}
	if items[1].IssueLabelIDs == nil || len(items[1].IssueLabelIDs) != 0 {
		t.Errorf("issue-less issue_label_ids = %v, want an empty list", items[1].IssueLabelIDs)
	}
	if got := items[0]; got.IssueProjectID == nil || *got.IssueProjectID != projectID ||
		got.IssueAssigneeType == nil || *got.IssueAssigneeType != "member" ||
		got.IssueAssigneeID == nil || *got.IssueAssigneeID != testUserID ||
		got.IssueDueDate == nil || *got.IssueDueDate != "2026-03-11" ||
		len(got.IssueLabelIDs) != 1 || got.IssueLabelIDs[0] != labelID {
		t.Errorf("issue projection = %+v", got)
	}
	if items[0].IssueStatus == nil || *items[0].IssueStatus != "in_review" {
		t.Errorf("issue_status = %v, want in_review", items[0].IssueStatus)
	}
	if items[0].IssuePriority == nil || *items[0].IssuePriority != "high" {
		t.Errorf("issue_priority = %v, want high", items[0].IssuePriority)
	}
}

func TestListArchivedInboxLimitsIssueGroupsNotRows(t *testing.T) {
	workspaceID := dbfx.Workspace(t, "Archived inbox groups", "archived-groups-"+uuid.NewString())
	dbfx.Member(t, workspaceID, testUserID, "owner")
	noisyIssueID := dbfx.Issue(t, "Noisy archived issue", testutil.Cols{"workspace_id": workspaceID})
	olderIssueID := dbfx.Issue(t, "Older archived issue", testutil.Cols{"workspace_id": workspaceID})

	base := time.Now().UTC().Add(-time.Minute)
	// 200 rows in one statement. The oldest (i = 199) carries the comment
	// anchor: the bounded response keeps it as the group's comment anchor, even
	// though the newest status row is the one the UI renders.
	dbfx.Exec(t, `
		INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, archived, created_at, details)
		SELECT $1, 'member', $2, 'status_changed', 'info', $3, 'noisy-' || lpad(i::text, 3, '0'), true,
		       $4::timestamptz - i * interval '1 millisecond',
		       CASE WHEN i = 199 THEN '{"comment_id":"comment-1"}'::jsonb ELSE '{}'::jsonb END
		FROM generate_series(0, 199) AS i
	`, workspaceID, testUserID, noisyIssueID, base)
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE workspace_id = $1`, workspaceID)
	dbfx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id":   workspaceID,
		"recipient_type": "member",
		"recipient_id":   testUserID,
		"type":           "new_comment",
		"severity":       "info",
		"issue_id":       olderIssueID,
		"title":          "older-group",
		"archived":       true,
		"created_at":     base.Add(-time.Hour),
	})

	var items []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListArchivedInbox),
		inboxRequest(http.MethodGet, "/api/inbox/archived", workspaceID)).
		Want(http.StatusOK).
		JSON(&items)

	var noisyRows int
	var sawNoisyNewest, sawCommentAnchor, sawOlderGroup bool
	for _, item := range items {
		switch {
		case item.IssueID != nil && *item.IssueID == noisyIssueID:
			noisyRows++
			sawNoisyNewest = sawNoisyNewest || item.Title == "noisy-000"
			sawCommentAnchor = sawCommentAnchor || strings.Contains(string(item.Details), `"comment_id":"comment-1"`)
		case item.IssueID != nil && *item.IssueID == olderIssueID:
			sawOlderGroup = true
		}
	}
	if noisyRows != 2 || !sawNoisyNewest || !sawCommentAnchor {
		t.Fatalf("noisy group rows = %d, newest=%v anchor=%v; items=%+v",
			noisyRows, sawNoisyNewest, sawCommentAnchor, items)
	}
	if !sawOlderGroup {
		t.Fatal("raw-row limit let one issue hide another archived issue group")
	}
}

func TestArchiveAllReadInboxUsesNewestIssueRow(t *testing.T) {
	workspaceID := dbfx.Workspace(t, "Archive read groups", "archive-read-"+uuid.NewString())
	dbfx.Member(t, workspaceID, testUserID, "owner")
	readIssueID := dbfx.Issue(t, "Newest row is read", testutil.Cols{"workspace_id": workspaceID})
	unreadIssueID := dbfx.Issue(t, "Newest row is unread", testutil.Cols{"workspace_id": workspaceID})

	insert := func(issueID, title string, read bool, createdAt testutil.Raw) {
		t.Helper()
		dbfx.Insert(t, "inbox_item", testutil.Cols{
			"workspace_id":   workspaceID,
			"recipient_type": "member",
			"recipient_id":   testUserID,
			"type":           "status_changed",
			"severity":       "info",
			"issue_id":       issueID,
			"title":          title,
			"read":           read,
			"archived":       false,
			"created_at":     createdAt,
		})
	}
	insert(readIssueID, "older unread", false, "now() - interval '2 minutes'")
	insert(readIssueID, "newest read", true, "now() - interval '1 minute'")
	insert(unreadIssueID, "older read", true, "now() - interval '2 minutes'")
	insert(unreadIssueID, "newest unread", false, "now() - interval '1 minute'")

	testutil.Call(t, inboxWorkspaceHandler(testHandler.ArchiveAllReadInbox),
		inboxRequest(http.MethodPost, "/api/inbox/archive-all-read", workspaceID)).
		Want(http.StatusOK)

	if got := dbfx.Count(t,
		"SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND archived = true", readIssueID); got != 2 {
		t.Fatalf("archived rows in read issue = %d, want the whole two-row group", got)
	}
	if got := dbfx.Count(t,
		"SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND archived = true", unreadIssueID); got != 0 {
		t.Fatalf("archived rows in unread issue = %d, want the whole group untouched", got)
	}
}

func TestArchiveCompletedInboxExpandsCustomTerminalStatuses(t *testing.T) {
	workspaceID := dbfx.Workspace(t, "Archive custom completed", "archive-custom-completed-"+uuid.NewString())
	dbfx.Member(t, workspaceID, testUserID, "owner")
	dbfx.Insert(t, "issue_status", testutil.Cols{
		"workspace_id": workspaceID,
		"key":          "verified_complete",
		"name":         "Verified complete",
		"category":     "done",
		"color":        "#22c55e",
		"is_system":    false,
		"position":     1,
	})
	completedIssueID := dbfx.Issue(t, "Custom completed issue", testutil.Cols{
		"workspace_id": workspaceID,
		"status":       "verified_complete",
	})
	openIssueID := dbfx.Issue(t, "Open issue", testutil.Cols{
		"workspace_id": workspaceID,
		"status":       "todo",
	})
	for _, issueID := range []string{completedIssueID, openIssueID} {
		dbfx.Insert(t, "inbox_item", testutil.Cols{
			"workspace_id":   workspaceID,
			"recipient_type": "member",
			"recipient_id":   testUserID,
			"type":           "status_changed",
			"severity":       "info",
			"issue_id":       issueID,
			"title":          "Status changed",
			"archived":       false,
		})
	}

	testutil.Call(t, inboxWorkspaceHandler(testHandler.ArchiveCompletedInbox),
		inboxRequest(http.MethodPost, "/api/inbox/archive-completed", workspaceID)).
		Want(http.StatusOK)

	if got := dbfx.Count(t,
		"SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND archived = true", completedIssueID); got != 1 {
		t.Fatalf("archived rows for custom completed issue = %d, want 1", got)
	}
	if got := dbfx.Count(t,
		"SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND archived = true", openIssueID); got != 0 {
		t.Fatalf("archived rows for open issue = %d, want 0", got)
	}
}

func TestInboxListBodyPreview(t *testing.T) {
	issue := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	text := func(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }
	long := strings.Repeat("a", 5000)
	// Every CJK character is three bytes in UTF-8: a byte-based cut would land
	// mid-character and produce invalid UTF-8.
	longCJK := strings.Repeat("评论内容", 500)

	cases := []struct {
		name      string
		notifType string
		issueID   pgtype.UUID
		body      pgtype.Text
		want      *string
	}{
		{"null body stays null", "new_comment", issue, pgtype.Text{}, nil},
		{"short comment is untouched", "new_comment", issue, text("looks good"), ptr("looks good")},
		{"exactly at the limit is untouched", "new_comment", issue,
			text(strings.Repeat("a", inboxListBodyPreviewLimit)),
			ptr(strings.Repeat("a", inboxListBodyPreviewLimit))},
		{"one past the limit is cut, ellipsis included", "new_comment", issue,
			text(strings.Repeat("a", inboxListBodyPreviewLimit+1)),
			ptr(strings.Repeat("a", inboxListBodyPreviewLimit-1) + "…")},
		{"long comment is cut to the limit", "new_comment", issue, text(long),
			ptr(strings.Repeat("a", inboxListBodyPreviewLimit-1) + "…")},
		// Issue-less notifications render their body in the detail pane from
		// the list cache, so shortening them would lose content.
		{"comment without an issue keeps its full body", "new_comment", pgtype.UUID{}, text(long), ptr(long)},
		// Other types are out of scope even when issue-backed: their body is
		// not merely a preview of something the issue page shows.
		{"other types keep their full body", "task_failed", issue, text(long), ptr(long)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := inboxListBody(tc.notifType, tc.issueID, tc.body)
			switch {
			case tc.want == nil && got != nil:
				t.Fatalf("body = %q, want nil", *got)
			case tc.want != nil && got == nil:
				t.Fatalf("body = nil, want %d characters", utf8.RuneCountInString(*tc.want))
			case tc.want != nil && *got != *tc.want:
				t.Fatalf("body = %d characters %q…, want %d characters",
					utf8.RuneCountInString(*got), truncateForLog(*got),
					utf8.RuneCountInString(*tc.want))
			}
		})
	}

	t.Run("multi-byte text is cut on a character boundary", func(t *testing.T) {
		got := inboxListBody("new_comment", issue, text(longCJK))
		if got == nil {
			t.Fatal("body = nil")
		}
		if !utf8.ValidString(*got) {
			t.Fatalf("preview is not valid UTF-8: %q", truncateForLog(*got))
		}
		if n := utf8.RuneCountInString(*got); n != inboxListBodyPreviewLimit {
			t.Fatalf("preview = %d characters, want %d", n, inboxListBodyPreviewLimit)
		}
		if !strings.HasSuffix(*got, "…") {
			t.Fatalf("preview does not end with an ellipsis: %q", truncateForLog(*got))
		}
	})
}

// Both inbox lists ship the preview, the stored row keeps the whole comment,
// and a notification that needs its full body still gets it.
func TestInboxListsShipCommentPreviewNotFullComment(t *testing.T) {
	workspaceID := dbfx.Workspace(t, "Inbox body preview", "inbox-preview-"+uuid.NewString())
	dbfx.Member(t, workspaceID, testUserID, "owner")
	activeIssue := dbfx.Issue(t, "Active comment issue", testutil.Cols{"workspace_id": workspaceID})
	archivedIssue := dbfx.Issue(t, "Archived comment issue", testutil.Cols{"workspace_id": workspaceID})
	fullComment := strings.Repeat("A long agent reply. ", 300)
	issueLessBody := strings.Repeat("An issue-less notice. ", 300)

	insert := func(cols testutil.Cols) {
		base := testutil.Cols{
			"workspace_id":   workspaceID,
			"recipient_type": "member",
			"recipient_id":   testUserID,
			"severity":       "info",
			"title":          "Notification",
		}
		for k, v := range cols {
			base[k] = v
		}
		dbfx.Insert(t, "inbox_item", base)
	}
	insert(testutil.Cols{"type": "new_comment", "issue_id": activeIssue, "body": fullComment})
	insert(testutil.Cols{"type": "new_comment", "issue_id": archivedIssue, "body": fullComment, "archived": true})
	insert(testutil.Cols{"type": "autopilot_paused", "body": issueLessBody})

	wantPreview := string([]rune(fullComment)[:inboxListBodyPreviewLimit-1]) + "…"
	bodyOf := func(items []InboxItemResponse, issueID string) string {
		t.Helper()
		for _, item := range items {
			if item.IssueID != nil && *item.IssueID == issueID {
				if item.Body == nil {
					t.Fatalf("item for issue %s has no body", issueID)
				}
				return *item.Body
			}
		}
		t.Fatalf("no item for issue %s in %d items", issueID, len(items))
		return ""
	}

	var active []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox),
		inboxRequest(http.MethodGet, "/api/inbox", workspaceID)).
		Want(http.StatusOK).
		JSON(&active)
	if got := bodyOf(active, activeIssue); got != wantPreview {
		t.Errorf("main list body = %d characters, want the %d-character preview",
			utf8.RuneCountInString(got), inboxListBodyPreviewLimit)
	}
	var issueLess *string
	for _, item := range active {
		if item.IssueID == nil {
			issueLess = item.Body
		}
	}
	if issueLess == nil || *issueLess != issueLessBody {
		t.Errorf("issue-less notification lost its full body (its detail pane renders it)")
	}

	var archived []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListArchivedInbox),
		inboxRequest(http.MethodGet, "/api/inbox/archived", workspaceID)).
		Want(http.StatusOK).
		JSON(&archived)
	if got := bodyOf(archived, archivedIssue); got != wantPreview {
		t.Errorf("archived list body = %d characters, want the %d-character preview",
			utf8.RuneCountInString(got), inboxListBodyPreviewLimit)
	}

	// Only the response is shortened; the stored comment is whole.
	if got := dbfx.Count(t,
		`SELECT count(*) FROM inbox_item WHERE workspace_id = $1 AND type = 'new_comment' AND body = $2`,
		workspaceID, fullComment); got != 2 {
		t.Errorf("stored full comments = %d, want 2", got)
	}
}

func truncateForLog(s string) string {
	if r := []rune(s); len(r) > 40 {
		return string(r[:40])
	}
	return s
}

// A notification's `title` is written once, when the notification is created.
// Renaming the issue afterwards must still show the new name in every inbox
// list (main, legacy archived, paged archived) without waiting for a new
// notification to be raised.
func TestInboxListsProjectCurrentIssueTitle(t *testing.T) {
	workspaceID := dbfx.Workspace(t, "Inbox title projection", "inbox-title-"+uuid.NewString())
	dbfx.Member(t, workspaceID, testUserID, "owner")
	activeIssueID := dbfx.Issue(t, "Renamed active issue", testutil.Cols{"workspace_id": workspaceID})
	archivedIssueID := dbfx.Issue(t, "Renamed archived issue", testutil.Cols{"workspace_id": workspaceID})
	for _, row := range []struct {
		issueID  string
		archived bool
	}{{activeIssueID, false}, {archivedIssueID, true}} {
		dbfx.Insert(t, "inbox_item", testutil.Cols{
			"workspace_id":   workspaceID,
			"recipient_type": "member",
			"recipient_id":   testUserID,
			"type":           "new_comment",
			"severity":       "info",
			"issue_id":       row.issueID,
			"title":          "Title before rename",
			"archived":       row.archived,
		})
	}

	wantCurrent := func(label string, items []InboxItemResponse, issueID, want string) {
		t.Helper()
		for _, item := range items {
			if item.IssueID == nil || *item.IssueID != issueID {
				continue
			}
			if item.Title != "Title before rename" {
				t.Errorf("%s: title = %q, want the stored snapshot kept", label, item.Title)
			}
			if item.IssueTitle == nil || *item.IssueTitle != want {
				t.Errorf("%s: issue_title = %v, want %q", label, item.IssueTitle, want)
			}
			return
		}
		t.Fatalf("%s: no row for issue %s in %+v", label, issueID, items)
	}

	var active []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox),
		inboxRequest(http.MethodGet, "/api/inbox", workspaceID)).
		Want(http.StatusOK).JSON(&active)
	wantCurrent("main list", active, activeIssueID, "Renamed active issue")

	var archived []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListArchivedInbox),
		inboxRequest(http.MethodGet, "/api/inbox/archived", workspaceID)).
		Want(http.StatusOK).JSON(&archived)
	wantCurrent("archived list", archived, archivedIssueID, "Renamed archived issue")

	var page archivedInboxPageResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListArchivedInboxPage),
		inboxRequest(http.MethodGet, "/api/inbox/archived/page", workspaceID)).
		Want(http.StatusOK).JSON(&page)
	wantCurrent("archived page", page.Items, archivedIssueID, "Renamed archived issue")
}

// Inbox rows carry the issue identifier so clients link to the canonical issue
// URL; opening `/issues/<uuid>` rewrites the address and remounts the page
// (MUL-9538). Every read that hands a client a row carries it.
func TestInboxItemsCarryIssueIdentifier(t *testing.T) {
	workspaceID := dbfx.Workspace(t, "Inbox identifiers", "inbox-identifier-"+uuid.NewString(),
		testutil.Cols{"issue_prefix": "IDN"})
	dbfx.Member(t, workspaceID, testUserID, "owner")
	issueID := dbfx.Issue(t, "Identified issue", testutil.Cols{"workspace_id": workspaceID, "number": 42})
	insertItem := func(title string, archived bool) string {
		return dbfx.Insert(t, "inbox_item", testutil.Cols{
			"workspace_id":   workspaceID,
			"recipient_type": "member",
			"recipient_id":   testUserID,
			"type":           "new_comment",
			"severity":       "info",
			"issue_id":       issueID,
			"title":          title,
			"archived":       archived,
		})
	}
	activeID := insertItem("Active", false)
	dbfx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id":   workspaceID,
		"recipient_type": "member",
		"recipient_id":   testUserID,
		"type":           "system",
		"severity":       "info",
		"title":          "Issue-less",
	})
	const want = "IDN-42"
	identifier := func(item InboxItemResponse) string {
		if item.IssueIdentifier == nil {
			return "<nil>"
		}
		return *item.IssueIdentifier
	}

	var active []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox),
		inboxRequest(http.MethodGet, "/api/inbox", workspaceID)).Want(http.StatusOK).JSON(&active)
	for _, item := range active {
		got, expected := identifier(item), want
		if item.IssueID == nil {
			expected = "<nil>"
		}
		if got != expected {
			t.Errorf("list %q issue_identifier = %s, want %s", item.Title, got, expected)
		}
	}

	var read InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.MarkInboxRead),
		withURLParam(inboxRequest(http.MethodPost, "/api/inbox/"+activeID+"/read", workspaceID), "id", activeID)).
		Want(http.StatusOK).JSON(&read)
	if got := identifier(read); got != want {
		t.Errorf("mark read issue_identifier = %s, want %s", got, want)
	}

	dbfx.Exec(t, `UPDATE inbox_item SET snoozed_until = now() + interval '1 day', snoozed_at = now() WHERE id = $1`, activeID)
	var snoozed []SnoozedInboxResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListSnoozedInbox),
		inboxRequest(http.MethodGet, "/api/inbox/snoozed", workspaceID)).Want(http.StatusOK).JSON(&snoozed)
	if len(snoozed) != 1 || snoozed[0].IssueIdentifier == nil || *snoozed[0].IssueIdentifier != want {
		t.Errorf("snoozed = %+v, want the issue with issue_identifier %s", snoozed, want)
	}

	// The archived views list an issue only while it has no active row.
	dbfx.Exec(t, `UPDATE inbox_item SET archived = true WHERE workspace_id = $1`, workspaceID)
	var archived []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListArchivedInbox),
		inboxRequest(http.MethodGet, "/api/inbox/archived", workspaceID)).Want(http.StatusOK).JSON(&archived)
	var page archivedInboxPageResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListArchivedInboxPage),
		inboxRequest(http.MethodGet, "/api/inbox/archived/page", workspaceID)).Want(http.StatusOK).JSON(&page)
	for name, items := range map[string][]InboxItemResponse{"archived": archived, "archived page": page.Items} {
		found := false
		for _, item := range items {
			if item.IssueID != nil && *item.IssueID == issueID {
				found = true
				if got := identifier(item); got != want {
					t.Errorf("%s issue_identifier = %s, want %s", name, got, want)
				}
			}
		}
		if !found {
			t.Errorf("%s did not list the issue's row: %+v", name, items)
		}
	}
}

func TestListInboxAndArchivedProjectSourceContextRetryAvailability(t *testing.T) {
	ctx := context.Background()
	workspaceID := dbfx.Workspace(t, "Inbox source context availability", "inbox-sc-avail-"+uuid.NewString())
	dbfx.Member(t, workspaceID, testUserID, "owner")
	runtimeID := dbfx.Runtime(t, "Retry runtime", testutil.Cols{"workspace_id": workspaceID})
	agentID := dbfx.Agent(t, "Retry agent", runtimeID, testutil.Cols{"workspace_id": workspaceID})
	sourceIssueID := dbfx.Issue(t, "Source issue", testutil.Cols{"workspace_id": workspaceID})

	newTaskWithContext := func(capturedAtOffset string) (taskID, contextID, inboxID string) {
		taskID = dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id":          runtimeID,
			"status":              "cancelled",
			"originator_user_id":  testUserID,
			"accountable_user_id": testUserID,
		})
		contextID = dbfx.Insert(t, "issue_source_context", testutil.Cols{
			"id":                  uuid.NewString(),
			"workspace_id":        workspaceID,
			"origin_task_id":      taskID,
			"source_issue_id":     sourceIssueID,
			"anchor_comment_id":   uuid.NewString(),
			"captured_by_user_id": testUserID,
			"snapshot_version":    1,
			"snapshot":            testutil.Raw("'{}'::jsonb"),
			"capture_digest":      "digest-" + uuid.NewString(),
			"state":               "pending",
			"captured_at":         testutil.Raw("now() " + capturedAtOffset),
		})
		t.Cleanup(func() {
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_source_context WHERE id = $1`, contextID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE rerun_of_task_id = $1 OR id = $1`, taskID)
		})
		qcPayload, err := json.Marshal(service.QuickCreateContext{
			Type:            service.QuickCreateContextType,
			Prompt:          "make a child",
			RequesterID:     testUserID,
			WorkspaceID:     workspaceID,
			SourceContextID: contextID,
		})
		if err != nil {
			t.Fatal(err)
		}
		dbfx.Exec(t, `UPDATE agent_task_queue SET context = $1 WHERE id = $2`, qcPayload, taskID)
		detailsJSON, err := json.Marshal(map[string]any{
			"task_id":           taskID,
			"source_context_id": contextID,
			"original_prompt":   "make a child",
		})
		if err != nil {
			t.Fatal(err)
		}
		inboxID = dbfx.Insert(t, "inbox_item", testutil.Cols{
			"workspace_id":   workspaceID,
			"recipient_type": "member",
			"recipient_id":   testUserID,
			"type":           "quick_create_cancelled",
			"severity":       "info",
			"title":          "Quick create cancelled",
			"details":        string(detailsJSON),
		})
		return taskID, contextID, inboxID
	}

	retryableTaskID, _, retryableInboxID := newTaskWithContext("")
	expiredTaskID, _, expiredInboxID := newTaskWithContext("- interval '35 days'")
	plainInboxID := dbfx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id":   workspaceID,
		"recipient_type": "member",
		"recipient_id":   testUserID,
		"type":           "quick_create_cancelled",
		"severity":       "info",
		"title":          "Plain cancelled",
		"details":        `{"task_id":"` + uuid.NewString() + `","original_prompt":"plain request"}`,
	})
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM inbox_item WHERE workspace_id = $1`, workspaceID)
	})

	// Run expired pending context cleanup (35 days old -> abandoned + deleted) under lock.
	lockConn, err := testPool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire cleanup lock connection: %v", err)
	}
	if _, err := lockConn.Exec(ctx, `SELECT pg_advisory_lock($1)`, int64(0x53434f4e54455854)); err != nil {
		lockConn.Release()
		t.Fatalf("acquire cleanup advisory lock: %v", err)
	}
	cleanupSvc := &service.TaskService{
		Queries:              testHandler.Queries,
		TxStarter:            testPool,
		SourceContextStorage: &mockStorage{},
	}
	if _, err := cleanupSvc.CleanupAbandonedSourceContexts(ctx, 20); err != nil {
		_, _ = lockConn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, int64(0x53434f4e54455854))
		lockConn.Release()
		t.Fatalf("CleanupAbandonedSourceContexts: %v", err)
	}
	_, _ = lockConn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, int64(0x53434f4e54455854))
	lockConn.Release()

	findByID := func(items []InboxItemResponse, id string) InboxItemResponse {
		t.Helper()
		for _, item := range items {
			if item.ID == id {
				return item
			}
		}
		t.Fatalf("inbox item %s not found in %+v", id, items)
		return InboxItemResponse{}
	}

	var active []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox),
		inboxRequest(http.MethodGet, "/api/inbox", workspaceID)).
		Want(http.StatusOK).JSON(&active)

	if got := findByID(active, retryableInboxID).SourceContextRetryAvailable; got == nil || !*got {
		t.Fatalf("retryable source_context_retry_available = %v, want true", got)
	}
	if got := findByID(active, expiredInboxID).SourceContextRetryAvailable; got == nil || *got {
		t.Fatalf("expired source_context_retry_available = %v, want false", got)
	}
	if got := findByID(active, plainInboxID).SourceContextRetryAvailable; got != nil {
		t.Fatalf("plain source_context_retry_available = %v, want nil", got)
	}

	// Consuming the pending context via retry makes subsequent retry return 409
	// AND flips GET /api/inbox projection to false immediately.
	testutil.Call(t, inboxWorkspaceHandler(testHandler.RetrySourceContextQuickCreate),
		withURLParam(inboxRequest(http.MethodPost, "/api/tasks/"+retryableTaskID+"/retry-source-context", workspaceID), "taskId", retryableTaskID)).
		Want(http.StatusAccepted)

	var conflict struct {
		Code string `json:"code"`
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.RetrySourceContextQuickCreate),
		withURLParam(inboxRequest(http.MethodPost, "/api/tasks/"+retryableTaskID+"/retry-source-context", workspaceID), "taskId", retryableTaskID)).
		Want(http.StatusConflict).JSON(&conflict)
	if conflict.Code != "source_context_retry_unavailable" {
		t.Fatalf("second retry conflict code = %q, want source_context_retry_unavailable", conflict.Code)
	}

	// Expired context retry must also return 409 source_context_retry_unavailable.
	var expiredConflict struct {
		Code string `json:"code"`
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.RetrySourceContextQuickCreate),
		withURLParam(inboxRequest(http.MethodPost, "/api/tasks/"+expiredTaskID+"/retry-source-context", workspaceID), "taskId", expiredTaskID)).
		Want(http.StatusConflict).JSON(&expiredConflict)
	if expiredConflict.Code != "source_context_retry_unavailable" {
		t.Fatalf("expired retry conflict code = %q, want source_context_retry_unavailable", expiredConflict.Code)
	}

	var refreshed []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox),
		inboxRequest(http.MethodGet, "/api/inbox", workspaceID)).
		Want(http.StatusOK).JSON(&refreshed)
	if got := findByID(refreshed, retryableInboxID).SourceContextRetryAvailable; got == nil || *got {
		t.Fatalf("post-retry source_context_retry_available = %v, want false", got)
	}

	// Archived list and archived paginated endpoints also project unavailability.
	dbfx.Exec(t, `UPDATE inbox_item SET archived = true WHERE id = $1`, retryableInboxID)
	var archived []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListArchivedInbox),
		inboxRequest(http.MethodGet, "/api/inbox/archived", workspaceID)).
		Want(http.StatusOK).JSON(&archived)
	if got := findByID(archived, retryableInboxID).SourceContextRetryAvailable; got == nil || *got {
		t.Fatalf("archived source_context_retry_available = %v, want false", got)
	}

	var page archivedInboxPageResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListArchivedInboxPage),
		inboxRequest(http.MethodGet, "/api/inbox/archived/page", workspaceID)).
		Want(http.StatusOK).JSON(&page)
	if got := findByID(page.Items, retryableInboxID).SourceContextRetryAvailable; got == nil || *got {
		t.Fatalf("archived page source_context_retry_available = %v, want false", got)
	}
}
