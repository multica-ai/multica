package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestCreateIssueNotifyLevel(t *testing.T) {
	for _, level := range []string{"mute", "mentions", "all", "default", "", "bogus"} {
		t.Run(level, func(t *testing.T) {
			body := map[string]any{"title": "Test notification level " + level}
			if level != "" {
				body["notify_level"] = level
			}
			w := httptest.NewRecorder()
			testHandler.CreateIssue(w, newRequest("POST", "/api/issues", body))
			if level == "bogus" {
				if w.Code != http.StatusBadRequest {
					t.Fatalf("invalid level returned %d", w.Code)
				}
				return
			}
			var issue IssueResponse
			if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &issue) != nil {
				t.Fatalf("create: %d %s", w.Code, w.Body)
			}
			t.Cleanup(func() { deleteTestIssue(t, issue.ID) })
			_, inserted, err := inbox.Deliver(t.Context(), testHandler.Queries, nil, inbox.Notification{
				Params: db.CreateInboxItemParams{
					ID: dbid.NewV7(), WorkspaceID: parseUUID(testWorkspaceID), IssueID: parseUUID(issue.ID),
					RecipientType: "member", RecipientID: parseUUID(testUserID), Type: "new_comment",
					Severity: "info", Title: "First comment", Details: []byte("{}"),
				},
			})
			if err != nil || inserted != (level != "mute" && level != "mentions") {
				t.Fatalf("first comment inserted=%v err=%v", inserted, err)
			}
		})
	}
}

func TestNotifyLevelBeforeCreationEvent(t *testing.T) {
	title := uuid.NewString()
	got := make(chan string, 1)
	testHandler.Bus.Subscribe(protocol.EventIssueCreated, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		issue, _ := payload["issue"].(IssueResponse)
		if issue.Title != title {
			return
		}
		wire, _ := json.Marshal(e.Payload)
		if strings.Contains(string(wire), "notify_level") {
			got <- "leaked"
			return
		}
		var level string
		_ = testPool.QueryRow(t.Context(), "SELECT level FROM issue_notification_level WHERE issue_id=$1 AND user_id=$2", issue.ID, testUserID).Scan(&level)
		got <- level
	})
	w := httptest.NewRecorder()
	testHandler.CreateIssue(w, newRequest("POST", "/api/issues", map[string]string{"title": title, "notify_level": "mentions"}))
	var result CreateIssueResponse
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	t.Cleanup(func() { deleteTestIssue(t, result.ID) })
	if result.NotifyLevel == nil || *result.NotifyLevel != "mentions" {
		t.Fatal("missing confirmation")
	}
	select {
	case level := <-got:
		if level != "mentions" {
			t.Fatalf("level at issue:created = %q", level)
		}
	default:
		t.Fatal("missing issue:created")
	}
}

func TestIssueNotifyLevelScopeAndReset(t *testing.T) {
	id := dbfx.Issue(t, "Private notification choice")
	otherIssue := dbfx.Issue(t, "Other issue")
	other := dbfx.User(t, "Subscriber", uuid.NewString()+"@example.test")
	dbfx.Member(t, testWorkspaceID, other, "member")
	dbfx.Cleanup(t, `DELETE FROM issue_notification_level WHERE issue_id=$1`, id)
	request := func(issue, user, workspace, method string, body any) *httptest.ResponseRecorder {
		req := withURLParam(newRequest(method, "/api/issues/"+issue+"/notify-level", body), "id", issue)
		req.Header.Set("X-User-ID", user)
		req.Header.Set("X-Workspace-ID", workspace)
		w := httptest.NewRecorder()
		testHandler.IssueNotifyLevel(w, req)
		return w
	}
	check := func(issue, user, want string) {
		t.Helper()
		w := request(issue, user, testWorkspaceID, "GET", nil)
		var data map[string]string
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || data["notify_level"] != want {
			t.Fatalf("want %q got %d %s", want, w.Code, w.Body)
		}
	}
	set := func(level string) {
		w := request(id, testUserID, testWorkspaceID, "PUT", map[string]string{"notify_level": level})
		if w.Code != 200 {
			t.Errorf("put %s: %d %s", level, w.Code, w.Body)
		}
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() { set("mute") })
	}
	wg.Wait()
	check(id, testUserID, "mute")
	check(otherIssue, testUserID, "default")
	check(id, other, "default")
	if n := dbfx.Count(t, "SELECT count(*) FROM issue_subscriber WHERE issue_id=$1", id); n != 0 {
		t.Error("level created a subscription")
	}
	for _, body := range []any{nil, json.RawMessage(`{"notify_level":"mute","notify_level":"all"}`), map[string]string{"notify_level": "loud"}, map[string]string{"notify_level": "all", "user_id": other}} {
		if w := request(id, testUserID, testWorkspaceID, "PUT", body); w.Code != 400 {
			t.Errorf("invalid body: %d", w.Code)
		}
	}
	for _, method := range []string{"GET", "PUT"} {
		if w := request(id, testUserID, uuid.NewString(), method, map[string]string{"notify_level": "all"}); w.Code < 400 {
			t.Errorf("cross-workspace %s succeeded", method)
		}
		req := withURLParam(newRequest(method, "/api/issues/"+id+"/notify-level", map[string]string{"notify_level": "all"}), "id", id)
		req.Header.Set("X-Actor-Source", "task_token")
		w := httptest.NewRecorder()
		testHandler.IssueNotifyLevel(w, req)
		if w.Code != 403 {
			t.Errorf("unverified token %s = %d", method, w.Code)
		}
	}
	check(id, testUserID, "mute")
	for _, level := range []string{"mentions", "all", "default", "default"} {
		set(level)
		check(id, testUserID, level)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM issue_notification_level WHERE issue_id=$1", id); n != 0 {
		t.Error("reset left a row")
	}
}

func TestCreateIssueNotifyLevelRollsBack(t *testing.T) {
	title := uuid.NewString()
	_, err := testHandler.IssueService.Create(t.Context(), service.IssueCreateParams{
		WorkspaceID: parseUUID(testWorkspaceID), Title: title, CreatorType: "member", CreatorID: parseUUID(testUserID),
		Status: "todo", Priority: "none", NotifyLevel: new("mute"), NotifyUserID: parseUUID(uuid.NewString()),
	}, service.IssueCreateOpts{})
	if err == nil || !strings.Contains(err.Error(), "no longer a member") || countIssuesWithTitle(t, title) != 0 {
		t.Fatalf("expected missing member to roll back create: %v", err)
	}
}

func TestIssueNotifyLevelClearedOnMemberRemoval(t *testing.T) {
	user := dbfx.User(t, "Member", uuid.NewString()+"@example.test")
	member := dbfx.Member(t, testWorkspaceID, user, "member")
	id := dbfx.Issue(t, "Unsubscribed issue")
	dbfx.Cleanup(t, `DELETE FROM issue_notification_level WHERE issue_id=$1`, id)
	n, err := testHandler.Queries.SetIssueNotificationLevel(t.Context(), db.SetIssueNotificationLevelParams{
		WorkspaceID: parseUUID(testWorkspaceID), IssueID: parseUUID(id), UserID: parseUUID(user), Level: "mute",
	})
	if err != nil || n != 1 {
		t.Fatalf("set level = %d, err = %v", n, err)
	}
	req := newRequest("DELETE", "/api/workspaces/"+testWorkspaceID+"/members/"+member, nil)
	req = withURLParams(req, "id", testWorkspaceID, "memberId", member)
	w := httptest.NewRecorder()
	testHandler.DeleteMember(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM issue_notification_level WHERE issue_id=$1", id); n != 0 {
		t.Fatal("member removal left a notification preference")
	}
}
