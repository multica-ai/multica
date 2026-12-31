package handler

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type snoozeFixture struct {
	workspaceID string
	issueID     string
	otherIssue  string
}

func newSnoozeFixture(t *testing.T) snoozeFixture {
	t.Helper()
	workspaceID := dbfx.Workspace(t, "Inbox snooze", "inbox-snooze-"+uuid.NewString())
	dbfx.Member(t, workspaceID, testUserID, "owner")
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE workspace_id = $1`, workspaceID)
	return snoozeFixture{
		workspaceID: workspaceID,
		issueID:     dbfx.Issue(t, "Snoozed issue", testutil.Cols{"workspace_id": workspaceID}),
		otherIssue:  dbfx.Issue(t, "Other issue", testutil.Cols{"workspace_id": workspaceID}),
	}
}

func (f snoozeFixture) insert(t *testing.T, issueID, title string, read bool, createdAt time.Time) string {
	t.Helper()
	return dbfx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id":   f.workspaceID,
		"recipient_type": "member",
		"recipient_id":   testUserID,
		"type":           "new_comment",
		"severity":       "info",
		"issue_id":       issueID,
		"title":          title,
		"read":           read,
		"created_at":     createdAt,
	})
}

func (f snoozeFixture) snooze(t *testing.T, itemID string, until time.Time) *testutil.Response {
	t.Helper()
	req := testutil.WithHeaders(
		testutil.JSONRequest(http.MethodPost, "/api/inbox/"+itemID+"/snooze", map[string]any{"until": until.UTC().Format(time.RFC3339)}),
		"X-User-ID", testUserID,
		"X-Workspace-ID", f.workspaceID,
	)
	return testutil.Call(t, inboxWorkspaceHandler(testHandler.SnoozeInboxItem), withURLParam(req, "id", itemID))
}

func (f snoozeFixture) list(t *testing.T) []InboxItemResponse {
	t.Helper()
	var items []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox), inboxRequest(http.MethodGet, "/api/inbox", f.workspaceID)).
		Want(http.StatusOK).JSON(&items)
	return items
}

func (f snoozeFixture) snoozed(t *testing.T) []SnoozedInboxResponse {
	t.Helper()
	var rows []SnoozedInboxResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListSnoozedInbox), inboxRequest(http.MethodGet, "/api/inbox/snoozed", f.workspaceID)).
		Want(http.StatusOK).JSON(&rows)
	return rows
}

func (f snoozeFixture) unreadCount(t *testing.T) int64 {
	t.Helper()
	var resp struct {
		Count int64 `json:"count"`
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.CountUnreadInbox), inboxRequest(http.MethodGet, "/api/inbox/unread-count", f.workspaceID)).
		Want(http.StatusOK).JSON(&resp)
	return resp.Count
}

func inboxIssueIDs(items []InboxItemResponse) map[string]int {
	ids := map[string]int{}
	for _, item := range items {
		if item.IssueID != nil {
			ids[*item.IssueID]++
		}
	}
	return ids
}

func TestSnoozeInboxTakesTheWholeIssueOutUntilItsTime(t *testing.T) {
	f := newSnoozeFixture(t)
	now := time.Now()
	f.insert(t, f.issueID, "older", false, now.Add(-2*time.Hour))
	newest := f.insert(t, f.issueID, "newest", true, now.Add(-time.Hour))
	f.insert(t, f.otherIssue, "other", false, now.Add(-time.Hour))

	until := now.Add(48 * time.Hour).Truncate(time.Second)
	f.snooze(t, newest, until).Want(http.StatusOK)

	if ids := inboxIssueIDs(f.list(t)); ids[f.issueID] != 0 || ids[f.otherIssue] != 1 {
		t.Fatalf("listed issues = %v, want only the other issue", ids)
	}
	if got := f.unreadCount(t); got != 1 {
		t.Fatalf("unread count = %d, want 1 (the snoozed issue does not count)", got)
	}
	rows := f.snoozed(t)
	if len(rows) != 1 || rows[0].IssueID != f.issueID || rows[0].ItemID != newest || rows[0].Updates != 0 {
		t.Fatalf("snoozed = %+v, want the issue with its newest row and no updates", rows)
	}
	if rows[0].IssueTitle == nil || *rows[0].IssueTitle != "Snoozed issue" || rows[0].IssueStatus == nil || *rows[0].IssueStatus != "todo" {
		t.Fatalf("snoozed issue title/status = %v/%v, want the issue's own", rows[0].IssueTitle, rows[0].IssueStatus)
	}
	if got, err := time.Parse(time.RFC3339, rows[0].SnoozedUntil); err != nil || !got.Equal(until) {
		t.Fatalf("snoozed_until = %q, want %s", rows[0].SnoozedUntil, until)
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE id = $1 AND read = false", newest); got != 1 {
		t.Fatal("the newest row stayed read; a snoozed issue comes back unread")
	}

	// Its time passes: back in the list, carrying when it came back.
	dbfx.Exec(t, `UPDATE inbox_item SET snoozed_until = now() - interval '1 minute' WHERE issue_id = $1`, f.issueID)
	items := f.list(t)
	if ids := inboxIssueIDs(items); ids[f.issueID] != 2 {
		t.Fatalf("listed issues after the snooze ran out = %v, want both rows of the issue", ids)
	}
	for _, item := range items {
		if item.IssueID != nil && *item.IssueID == f.issueID && item.SnoozedUntil == nil {
			t.Fatal("a row back from a snooze lost snoozed_until")
		}
	}
	if got := len(f.snoozed(t)); got != 0 {
		t.Fatalf("snoozed after the time passed = %d, want 0", got)
	}
}

func TestSnoozeInboxRejectsTimesOutsideTheWindow(t *testing.T) {
	f := newSnoozeFixture(t)
	item := f.insert(t, f.issueID, "row", false, time.Now())
	f.snooze(t, item, time.Now().Add(-time.Minute)).Want(http.StatusBadRequest)
	f.snooze(t, item, time.Now().Add(inbox.MaxSnooze+time.Hour)).Want(http.StatusBadRequest)
	if got := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE id = $1 AND snoozed_until IS NOT NULL", item); got != 0 {
		t.Fatal("a rejected snooze was written")
	}
}

func TestUnsnoozeInboxBringsTheIssueBack(t *testing.T) {
	f := newSnoozeFixture(t)
	item := f.insert(t, f.issueID, "row", true, time.Now())
	f.snooze(t, item, time.Now().Add(time.Hour)).Want(http.StatusOK)

	req := testutil.WithHeaders(
		testutil.JSONRequest(http.MethodPost, "/api/inbox/"+item+"/unsnooze", map[string]any{"read": true}),
		"X-User-ID", testUserID,
		"X-Workspace-ID", f.workspaceID,
	)
	testutil.Call(t, inboxWorkspaceHandler(testHandler.UnsnoozeInboxItem), withURLParam(req, "id", item)).Want(http.StatusOK)

	if ids := inboxIssueIDs(f.list(t)); ids[f.issueID] != 1 {
		t.Fatalf("listed issues = %v, want the issue back", ids)
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE id = $1 AND read = true AND snoozed_until IS NULL AND snoozed_at IS NULL", item); got != 1 {
		t.Fatal("undo did not restore the row as read and unsnoozed")
	}
}

func TestInboxRowsWrittenIntoASnoozeJoinItUnlessTheyWakeIt(t *testing.T) {
	f := newSnoozeFixture(t)
	item := f.insert(t, f.issueID, "row", false, time.Now().Add(-time.Hour))
	f.snooze(t, item, time.Now().Add(24*time.Hour)).Want(http.StatusOK)

	create := func(notifType string, details string) db.InboxItem {
		t.Helper()
		row, inserted, err := inbox.Deliver(context.Background(), testHandler.Queries, nil, inbox.Notification{Params: db.CreateInboxItemParams{
			WorkspaceID:   parseUUID(f.workspaceID),
			RecipientType: "member",
			RecipientID:   parseUUID(testUserID),
			Type:          notifType,
			Severity:      "info",
			IssueID:       parseUUID(f.issueID),
			Title:         "Snoozed issue",
			Details:       []byte(details),
		}, IgnorePreferences: true}) // About snoozes, not preferences: status changes start muted.
		if err != nil || !inserted {
			t.Fatalf("create %s: inserted=%v err=%v", notifType, inserted, err)
		}
		return row
	}

	for _, quiet := range []struct{ notifType, details string }{
		{"new_comment", `{}`},
		{"status_changed", `{}`},
		{"mentioned", `{"mention_via":"all"}`},
		{"mentioned", `{"mention_via":"squad"}`},
	} {
		row := create(quiet.notifType, quiet.details)
		if !inbox.IsSnoozed(row, time.Now()) {
			t.Fatalf("%s %s woke the snooze", quiet.notifType, quiet.details)
		}
	}
	rows := f.snoozed(t)
	if len(rows) != 1 || rows[0].Updates != 4 {
		t.Fatalf("snoozed = %+v, want one issue with 4 updates", rows)
	}
	if ids := inboxIssueIDs(f.list(t)); ids[f.issueID] != 0 {
		t.Fatalf("listed issues = %v, want the snoozed issue still out", ids)
	}

	woke := create("mentioned", `{"mention_via":"member"}`)
	if woke.SnoozedUntil.Valid {
		t.Fatal("a mention by name did not wake the snooze")
	}
	if got := len(f.snoozed(t)); got != 0 {
		t.Fatalf("snoozed after the wake = %d, want 0", got)
	}
	if ids := inboxIssueIDs(f.list(t)); ids[f.issueID] != 6 {
		t.Fatalf("listed issues = %v, want all six rows back", ids)
	}

	// Without a snooze a new row is written as before.
	if row := create("new_comment", `{}`); row.SnoozedUntil.Valid {
		t.Fatal("a row on an issue that is not snoozed was written snoozed")
	}
}

func TestInboxBatchActionsSkipSnoozedIssues(t *testing.T) {
	f := newSnoozeFixture(t)
	snoozedItem := f.insert(t, f.issueID, "snoozed", false, time.Now())
	f.insert(t, f.otherIssue, "listed", false, time.Now())
	f.snooze(t, snoozedItem, time.Now().Add(time.Hour)).Want(http.StatusOK)

	testutil.Call(t, inboxWorkspaceHandler(testHandler.MarkAllInboxRead), inboxRequest(http.MethodPost, "/api/inbox/mark-all-read", f.workspaceID)).Want(http.StatusOK)
	if got := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE id = $1 AND read = false", snoozedItem); got != 1 {
		t.Fatal("mark all read read a snoozed issue")
	}
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ArchiveAllInbox), inboxRequest(http.MethodPost, "/api/inbox/archive-all", f.workspaceID)).Want(http.StatusOK)
	if got := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE id = $1 AND archived = false", snoozedItem); got != 1 {
		t.Fatal("archive all archived a snoozed issue")
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND archived = false", f.otherIssue); got != 0 {
		t.Fatal("archive all left the listed issue")
	}

	// Viewing the snoozed issue elsewhere leaves it unread.
	testutil.Call(t, inboxWorkspaceHandler(testHandler.MarkIssueInboxRead),
		withURLParam(inboxRequest(http.MethodPost, "/api/inbox/issues/"+f.issueID+"/read", f.workspaceID), "issueId", f.issueID)).
		Want(http.StatusOK)
	if got := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE id = $1 AND read = false", snoozedItem); got != 1 {
		t.Fatal("viewing a snoozed issue read it")
	}

	// Archiving it ends the snooze, so a restore does not bring it back hidden.
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ArchiveInboxItem),
		withURLParam(inboxRequest(http.MethodPost, "/api/inbox/"+snoozedItem+"/archive", f.workspaceID), "id", snoozedItem)).
		Want(http.StatusOK)
	if got := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE id = $1 AND archived = true AND snoozed_until IS NULL", snoozedItem); got != 1 {
		t.Fatal("archiving kept the snooze")
	}
}

// subscribeInboxEvents records the inbox events published for one workspace.
// Bus handlers are never unsubscribed in this suite, and Publish is
// synchronous, so the slice is complete once a request returns.
func subscribeInboxEvents(workspaceID string) *[]string {
	var seen []string
	var mu sync.Mutex
	for _, eventType := range []string{
		protocol.EventInboxNew, protocol.EventInboxSnoozed, protocol.EventInboxUnsnoozed, protocol.EventInboxBatchRead,
		protocol.EventInboxRead, protocol.EventInboxUnread, protocol.EventInboxArchived, protocol.EventInboxBatchArchived,
	} {
		testHandler.Bus.Subscribe(eventType, func(e events.Event) {
			if e.WorkspaceID != workspaceID {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, e.Type)
		})
	}
	return &seen
}

func TestSnoozeInboxRefreshesClientsThatPredateIt(t *testing.T) {
	f := newSnoozeFixture(t)
	item := f.insert(t, f.issueID, "row", false, time.Now())
	seen := subscribeInboxEvents(f.workspaceID)

	f.snooze(t, item, time.Now().Add(time.Hour)).Want(http.StatusOK)
	want := []string{protocol.EventInboxSnoozed, protocol.EventInboxBatchRead}
	if !slices.Equal(*seen, want) {
		t.Fatalf("snooze published %v, want %v", *seen, want)
	}

	// A row written into the snooze is announced as snoozed only: never as new,
	// and without the refresh, since the list does not change.
	*seen = nil
	row, inserted, err := inbox.Deliver(context.Background(), testHandler.Queries, nil, inbox.Notification{Params: db.CreateInboxItemParams{
		WorkspaceID:   parseUUID(f.workspaceID),
		RecipientType: "member",
		RecipientID:   parseUUID(testUserID),
		Type:          "new_comment",
		Severity:      "info",
		IssueID:       parseUUID(f.issueID),
		Title:         "Snoozed issue",
		Details:       []byte(`{}`),
	}})
	if err != nil || !inserted {
		t.Fatalf("create: inserted=%v err=%v", inserted, err)
	}
	if got := inbox.NewItemEventType(row); got != protocol.EventInboxSnoozed {
		t.Fatalf("a row written into a snooze is announced as %s, want %s", got, protocol.EventInboxSnoozed)
	}

	req := testutil.WithHeaders(
		testutil.JSONRequest(http.MethodPost, "/api/inbox/"+item+"/unsnooze", map[string]any{}),
		"X-User-ID", testUserID,
		"X-Workspace-ID", f.workspaceID,
	)
	testutil.Call(t, inboxWorkspaceHandler(testHandler.UnsnoozeInboxItem), withURLParam(req, "id", item)).Want(http.StatusOK)
	want = []string{protocol.EventInboxUnsnoozed, protocol.EventInboxBatchRead}
	if !slices.Equal(*seen, want) {
		t.Fatalf("unsnooze published %v, want %v", *seen, want)
	}
}

func TestWakesSnooze(t *testing.T) {
	cases := []struct {
		notifType string
		details   string
		want      bool
	}{
		{"issue_assigned", ``, true},
		{"task_failed", `{}`, true},
		{"children_done", `{}`, true},
		{"app_action_requested", `{}`, true},
		{"app_action_reminder", `{}`, true},
		{"mentioned", `{"mention_via":"member"}`, true},
		{"mentioned", `{}`, true},
		{"mentioned", `{"mention_via":"all"}`, false},
		{"mentioned", `{"mention_via":"squad"}`, false},
		{"new_comment", `{}`, false},
		{"status_changed", `{}`, false},
		{"reaction_added", `{}`, false},
		{"issue_snoozed", `{}`, false},
	}
	for _, c := range cases {
		if got := inbox.WakesSnooze(c.notifType, []byte(c.details)); got != c.want {
			t.Errorf("WakesSnooze(%s, %s) = %v, want %v", c.notifType, c.details, got, c.want)
		}
	}
}

func (f snoozeFixture) snoozeIssue(t *testing.T, issueID string, until time.Time) *testutil.Response {
	t.Helper()
	req := testutil.WithHeaders(
		testutil.JSONRequest(http.MethodPost, "/api/inbox/issues/"+issueID+"/snooze", map[string]any{"until": until.UTC().Format(time.RFC3339)}),
		"X-User-ID", testUserID,
		"X-Workspace-ID", f.workspaceID,
	)
	return testutil.Call(t, inboxWorkspaceHandler(testHandler.SnoozeInboxIssue), withURLParam(req, "issueId", issueID))
}

func (f snoozeFixture) unsnoozeIssue(t *testing.T, issueID string, body map[string]any) *testutil.Response {
	t.Helper()
	req := testutil.WithHeaders(
		testutil.JSONRequest(http.MethodPost, "/api/inbox/issues/"+issueID+"/unsnooze", body),
		"X-User-ID", testUserID,
		"X-Workspace-ID", f.workspaceID,
	)
	return testutil.Call(t, inboxWorkspaceHandler(testHandler.UnsnoozeInboxIssue), withURLParam(req, "issueId", issueID))
}

func TestSnoozeInboxIssueCreatesStandaloneReminderAndResurfaces(t *testing.T) {
	f := newSnoozeFixture(t)
	now := time.Now()
	until := now.Add(24 * time.Hour).Truncate(time.Second)

	var resp struct {
		IssueID      string `json:"issue_id"`
		ItemID       string `json:"item_id"`
		SnoozedUntil string `json:"snoozed_until"`
		Count        int    `json:"count"`
		Created      bool   `json:"created"`
	}
	f.snoozeIssue(t, f.issueID, until).Want(http.StatusOK).JSON(&resp)
	if !resp.Created || resp.Count != 1 || resp.ItemID == "" || resp.IssueID != f.issueID {
		t.Fatalf("standalone snooze response = %+v, want created=true count=1", resp)
	}

	// Hidden from live inbox and unread count while snoozed; listed in Snoozed as standalone.
	if ids := inboxIssueIDs(f.list(t)); ids[f.issueID] != 0 {
		t.Fatalf("listed issues while snoozed = %v, want 0 for snoozed issue", ids)
	}
	if got := f.unreadCount(t); got != 0 {
		t.Fatalf("unread count while snoozed = %d, want 0", got)
	}
	rows := f.snoozed(t)
	if len(rows) != 1 || rows[0].IssueID != f.issueID || !rows[0].Standalone || rows[0].Updates != 0 {
		t.Fatalf("snoozed = %+v, want 1 standalone row with 0 updates", rows)
	}

	// Rescheduling updates the existing reminder in place without creating a second row.
	later := until.Add(24 * time.Hour)
	var resp2 struct {
		Count   int  `json:"count"`
		Created bool `json:"created"`
	}
	f.snoozeIssue(t, f.issueID, later).Want(http.StatusOK).JSON(&resp2)
	if resp2.Created || resp2.Count != 1 {
		t.Fatalf("reschedule response = %+v, want created=false count=1", resp2)
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE workspace_id = $1 AND issue_id = $2", f.workspaceID, f.issueID); got != 1 {
		t.Fatalf("row count after reschedule = %d, want 1", got)
	}

	// When the snooze expires, the reminder surfaces unread in the main inbox.
	dbfx.Exec(t, `UPDATE inbox_item SET snoozed_until = now() - interval '1 minute' WHERE issue_id = $1`, f.issueID)
	items := f.list(t)
	if len(items) != 1 || items[0].Type != "issue_snoozed" || items[0].Read {
		t.Fatalf("returned items = %+v, want 1 unread issue_snoozed row", items)
	}
	if got := f.unreadCount(t); got != 1 {
		t.Fatalf("unread count after wake = %d, want 1", got)
	}
}

func TestUnsnoozeInboxIssueDiscardVsBringBack(t *testing.T) {
	f := newSnoozeFixture(t)
	until := time.Now().Add(24 * time.Hour).Truncate(time.Second)

	// Pure standalone snooze + discard deletes it cleanly without polluting the inbox.
	f.snoozeIssue(t, f.issueID, until).Want(http.StatusOK)
	var discarded struct {
		Count     int `json:"count"`
		Discarded int `json:"discarded"`
	}
	f.unsnoozeIssue(t, f.issueID, map[string]any{"discard": true}).Want(http.StatusOK).JSON(&discarded)
	if discarded.Discarded != 1 || discarded.Count != 0 {
		t.Fatalf("discard response = %+v, want discarded=1 count=0", discarded)
	}
	if got := len(f.snoozed(t)); got != 0 {
		t.Fatalf("snoozed after discard = %d, want 0", got)
	}
	if got := len(f.list(t)); got != 0 {
		t.Fatalf("inbox after discard = %d, want 0", got)
	}

	// Standalone snooze + real comment joins -> standalone becomes false, and discard preserves the real comment.
	f.snoozeIssue(t, f.issueID, until).Want(http.StatusOK)
	if _, inserted, err := inbox.Deliver(context.Background(), testHandler.Queries, nil, inbox.Notification{Params: db.CreateInboxItemParams{
		WorkspaceID:   parseUUID(f.workspaceID),
		RecipientType: "member",
		RecipientID:   parseUUID(testUserID),
		Type:          "new_comment",
		Severity:      "info",
		IssueID:       parseUUID(f.issueID),
		Title:         "Snoozed issue",
		Details:       []byte(`{}`),
	}, IgnorePreferences: true}); err != nil || !inserted {
		t.Fatalf("deliver comment into snooze: inserted=%v err=%v", inserted, err)
	}
	rows := f.snoozed(t)
	if len(rows) != 1 || rows[0].Standalone || rows[0].Updates != 1 {
		t.Fatalf("snoozed after real comment joined = %+v, want standalone=false updates=1", rows)
	}
	f.unsnoozeIssue(t, f.issueID, map[string]any{"discard": true}).Want(http.StatusOK).JSON(&discarded)
	if discarded.Discarded != 1 || discarded.Count != 1 {
		t.Fatalf("discard with real comment = %+v, want discarded=1 count=1", discarded)
	}
	items := f.list(t)
	if len(items) != 1 || items[0].Type != "new_comment" {
		t.Fatalf("inbox after discard with real comment = %+v, want only the real comment", items)
	}

	// Standalone snooze without discard moves it into the inbox immediately.
	f.snoozeIssue(t, f.otherIssue, until).Want(http.StatusOK)
	f.unsnoozeIssue(t, f.otherIssue, map[string]any{}).Want(http.StatusOK)
	if ids := inboxIssueIDs(f.list(t)); ids[f.otherIssue] != 1 {
		t.Fatalf("inbox after bring-back = %v, want otherIssue in inbox", ids)
	}
}

func TestSnoozeInboxIssueRejectsHiddenPrivateProject(t *testing.T) {
	f := newSnoozeFixture(t)
	privateProj := dbfx.Insert(t, "project", testutil.Cols{
		"workspace_id": f.workspaceID,
		"title":        "Private Secret",
		"visibility":   "private",
	})
	hiddenIssue := dbfx.Issue(t, "Hidden secret issue", testutil.Cols{
		"workspace_id": f.workspaceID,
		"project_id":   privateProj,
	})

	f.snoozeIssue(t, hiddenIssue, time.Now().Add(time.Hour)).Want(http.StatusNotFound)
	if got := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE workspace_id = $1 AND issue_id = $2", f.workspaceID, hiddenIssue); got != 0 {
		t.Fatalf("snoozing hidden private project issue wrote %d rows, want 0", got)
	}
}

func TestUndoSnoozePreservesUnreadOnNewComment(t *testing.T) {
	f := newSnoozeFixture(t)
	until := time.Now().Add(24 * time.Hour).Truncate(time.Second)

	// Start with an already-read notification on the issue.
	origID := f.insert(t, f.issueID, "Snoozed issue", true, time.Now().Add(-time.Minute))

	// Snooze by issue (e.g. from the board context menu).
	f.snoozeIssue(t, f.issueID, until).Want(http.StatusOK)

	// Another comment arrives while the issue is snoozed (updates = 1).
	time.Sleep(10 * time.Millisecond)
	newComment, inserted, err := inbox.Deliver(context.Background(), testHandler.Queries, nil, inbox.Notification{
		Params: db.CreateInboxItemParams{
			WorkspaceID:   parseUUID(f.workspaceID),
			RecipientType: "member",
			RecipientID:   parseUUID(testUserID),
			Type:          "new_comment",
			Severity:      "info",
			IssueID:       parseUUID(f.issueID),
			Title:         "Snoozed issue",
			Details:       []byte(`{}`),
		},
		IgnorePreferences: true,
	})
	if err != nil || !inserted {
		t.Fatalf("deliver comment into snooze: inserted=%v err=%v", inserted, err)
	}
	newCommentID := uuidToString(newComment.ID)

	// Undo the snooze with read=true (without even needing read_item_id):
	// the original pre-snooze notification is restored to read=true, while
	// the unseen comment that arrived during the snooze stays read=false.
	f.unsnoozeIssue(t, f.issueID, map[string]any{"read": true}).Want(http.StatusOK)

	items := f.list(t)
	byID := map[string]bool{}
	for _, it := range items {
		byID[it.ID] = it.Read
	}
	if !byID[origID] {
		t.Fatalf("original pre-snooze row %s read = false, want true", origID)
	}
	if byID[newCommentID] {
		t.Fatalf("new comment %s that arrived during snooze was marked read=true, want false", newCommentID)
	}
	if got := f.unreadCount(t); got != 1 {
		t.Fatalf("unread count after undo = %d, want 1", got)
	}
}

func TestConcurrentSnoozeInboxIssueCreatesSingleRow(t *testing.T) {
	f := newSnoozeFixture(t)
	base := time.Now().Add(24 * time.Hour).Truncate(time.Second)

	const workers = 4
	type result struct {
		status  int
		created bool
		itemID  string
	}
	results := make([]result, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			until := base.Add(time.Duration(idx+1) * time.Hour)
			req := testutil.WithHeaders(
				testutil.JSONRequest(http.MethodPost, "/api/inbox/issues/"+f.issueID+"/snooze", map[string]any{"until": until.UTC().Format(time.RFC3339)}),
				"X-User-ID", testUserID,
				"X-Workspace-ID", f.workspaceID,
			)
			resp := testutil.Call(t, inboxWorkspaceHandler(testHandler.SnoozeInboxIssue), withURLParam(req, "issueId", f.issueID))
			var body struct {
				Created bool   `json:"created"`
				ItemID  string `json:"item_id"`
			}
			resp.JSON(&body)
			results[idx] = result{status: resp.Code, created: body.Created, itemID: body.ItemID}
		}(i)
	}
	close(start)
	wg.Wait()

	createdCount := 0
	var sharedID string
	for i, res := range results {
		if res.status != http.StatusOK {
			t.Fatalf("worker %d status = %d, want 200", i, res.status)
		}
		if res.created {
			createdCount++
		}
		if sharedID == "" {
			sharedID = res.itemID
		} else if res.itemID != sharedID {
			t.Fatalf("concurrent snooze produced distinct item_ids: %s vs %s", sharedID, res.itemID)
		}
	}
	if createdCount != 1 {
		t.Fatalf("created count = %d, want 1 (%+v)", createdCount, results)
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE workspace_id = $1 AND issue_id = $2", f.workspaceID, f.issueID); got != 1 {
		t.Fatalf("db row count after concurrent snooze = %d, want 1", got)
	}
}

func TestDiscardDoesNotDeleteReturnedOrExpiredReminder(t *testing.T) {
	f := newSnoozeFixture(t)
	until := time.Now().Add(24 * time.Hour).Truncate(time.Second)

	// Case 1: Snooze -> bring back now -> stale discard must leave the returned row intact.
	f.snoozeIssue(t, f.issueID, until).Want(http.StatusOK)
	f.unsnoozeIssue(t, f.issueID, map[string]any{}).Want(http.StatusOK)
	var res struct {
		Count     int `json:"count"`
		Discarded int `json:"discarded"`
	}
	f.unsnoozeIssue(t, f.issueID, map[string]any{"discard": true}).Want(http.StatusOK).JSON(&res)
	if res.Discarded != 0 || res.Count != 0 {
		t.Fatalf("stale discard after bring-back = %+v, want discarded=0 count=0", res)
	}
	if ids := inboxIssueIDs(f.list(t)); ids[f.issueID] != 1 {
		t.Fatalf("returned row was deleted by stale discard: inbox=%v", ids)
	}

	// Case 2: Snooze -> expires naturally -> discard must leave the resurfaced reminder intact.
	f.snoozeIssue(t, f.otherIssue, until).Want(http.StatusOK)
	dbfx.Exec(t, `UPDATE inbox_item SET snoozed_until = now() - interval '1 minute' WHERE issue_id = $1`, f.otherIssue)
	f.unsnoozeIssue(t, f.otherIssue, map[string]any{"discard": true}).Want(http.StatusOK).JSON(&res)
	if res.Discarded != 0 || res.Count != 0 {
		t.Fatalf("discard after natural expiry = %+v, want discarded=0 count=0", res)
	}
	if ids := inboxIssueIDs(f.list(t)); ids[f.otherIssue] != 1 {
		t.Fatalf("naturally expired reminder was deleted by discard: inbox=%v", ids)
	}
}

func TestSnoozeInboxIssueRetriesWhenNotificationArrivesConcurrently(t *testing.T) {
	f := newSnoozeFixture(t)
	until := time.Now().Add(24 * time.Hour).Truncate(time.Second)

	var deliveredID string
	var hookOnce sync.Once
	beforeCreateSnoozedItemHook = func(ctx context.Context) {
		hookOnce.Do(func() {
			// Deliver a real comment on a separate DB connection right after
			// SnoozeInboxByIssue returned 0 rows and before CreateSnoozedInboxItem
			// runs its NOT EXISTS guard.
			row, inserted, err := inbox.Deliver(ctx, testHandler.Queries, nil, inbox.Notification{
				Params: db.CreateInboxItemParams{
					WorkspaceID:   parseUUID(f.workspaceID),
					RecipientType: "member",
					RecipientID:   parseUUID(testUserID),
					Type:          "new_comment",
					Severity:      "info",
					IssueID:       parseUUID(f.issueID),
					Title:         "Snoozed issue",
					Details:       []byte(`{}`),
				},
				IgnorePreferences: true,
			})
			if err != nil || !inserted {
				t.Errorf("concurrent inbox.Deliver failed: inserted=%v err=%v", inserted, err)
				return
			}
			deliveredID = uuidToString(row.ID)
		})
	}
	t.Cleanup(func() { beforeCreateSnoozedItemHook = nil })

	var resp struct {
		IssueID string `json:"issue_id"`
		ItemID  string `json:"item_id"`
		Count   int    `json:"count"`
		Created bool   `json:"created"`
	}
	f.snoozeIssue(t, f.issueID, until).Want(http.StatusOK).JSON(&resp)
	if deliveredID == "" {
		t.Fatal("hook did not deliver concurrent comment")
	}
	if resp.Created || resp.Count != 1 || resp.ItemID != deliveredID {
		t.Fatalf("snooze response = %+v, want created=false count=1 item_id=%s", resp, deliveredID)
	}
	if ids := inboxIssueIDs(f.list(t)); ids[f.issueID] != 0 {
		t.Fatalf("inbox still lists snoozed issue: %v", ids)
	}
	rows := f.snoozed(t)
	if len(rows) != 1 || rows[0].IssueID != f.issueID || rows[0].ItemID != deliveredID || rows[0].Standalone {
		t.Fatalf("snoozed = %+v, want 1 non-standalone row for delivered comment %s", rows, deliveredID)
	}
}
