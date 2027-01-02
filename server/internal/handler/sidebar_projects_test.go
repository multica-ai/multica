package handler

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

func TestSidebarProjects(t *testing.T) {
	h, _ := newWorkbenchHandler(t, true)
	const path = "/api/issue-view-preferences?scope_type=v1_projects"
	user := func(role string) string {
		u := dbfx.User(t, "Sidebar", time.Now().Format("150405.000000000")+"@example.org")
		dbfx.Member(t, testWorkspaceID, u, role)
		t.Cleanup(func() { testPool.Exec(context.Background(), "DELETE FROM issue_view_preference WHERE user_id=$1", u) })
		return u
	}
	get := func(u string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.GetIssueViewPreference(w, newRequestAs(u, "GET", path, nil))
		return w
	}
	check := func(w *httptest.ResponseRecorder, want ...string) {
		t.Helper()
		var doc struct{ Prefs sidebarList }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &doc) != nil || !slices.Equal(doc.Prefs.Order, want) {
			t.Fatalf("want %v, got %d %s", want, w.Code, w.Body.String())
		}
	}
	put := func(u, scope string, list sidebarList) {
		t.Helper()
		w := httptest.NewRecorder()
		h.PutIssueViewPreference(w, newRequestAs(u, "PUT", path, map[string]any{"scope_type": scope, "prefs": list}))
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	provider := featureflag.NewStaticProvider()
	h.FeatureFlags = featureflag.NewService(provider)
	provider.Set(featureflags.NewInbox, featureflag.Rule{Default: true})
	owner := user("member")
	if w := get(owner); w.Code != 403 {
		t.Fatalf("inbox-only sidebar access: %d", w.Code)
	}
	provider.Set(featureflags.NewLayout, featureflag.Rule{AllowBy: "workspace_id", Allow: []string{testWorkspaceID}})
	if h.layoutTourEnabled(t.Context(), testWorkspaceID, owner) {
		t.Fatal("standalone flags enabled the tour")
	}
	if w := get(user("guest")); w.Code != 403 {
		t.Fatalf("guest: %d %s", w.Code, w.Body.String())
	}
	fresh := user("member")
	check(get(fresh))
	dbfx.Issue(t, "After first visit", testutil.Cols{"creator_id": fresh, "project_id": dbfx.Project(t, "Other")})
	check(get(fresh))
	u := user("member")
	own := testutil.Cols{"creator_type": "member", "creator_id": u}
	pin := dbfx.Project(t, "Pin", own)
	dbfx.Insert(t, "pinned_item", testutil.Cols{"workspace_id": testWorkspaceID, "user_id": u, "item_type": "project", "item_id": pin, "position": 0})
	dbfx.Project(t, "Old", testutil.Cols{"creator_type": "member", "creator_id": u, "created_at": time.Now().AddDate(0, 0, -31)})
	dbfx.Project(t, "Closed", testutil.Cols{"creator_type": "member", "creator_id": u, "status": "completed"})
	dbfx.Project(t, "Hidden", testutil.Cols{"creator_type": "member", "creator_id": u, "visibility": "private"})
	agent := dbfx.Agent(t, "Sidebar lead", dbfx.Runtime(t, "Sidebar"))
	message := func(kind string) string {
		p := dbfx.Project(t, kind)
		s := dbfx.ChatSession(t, agent, testutil.Cols{"creator_id": u, "is_project_main": true, "project_id": p})
		dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": s, "role": "user", "content": "hello", "message_kind": kind})
		return p
	}
	message("project_checkin")
	chatted := message("message")
	task := dbfx.Project(t, "Task")
	dbfx.Issue(t, "Created", testutil.Cols{"project_id": task, "creator_id": u})
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { results <- get(u) }()
	}
	for range 2 {
		check(<-results, task, chatted)
	}
	put(u, "v1_sidebar", sidebarList{Order: []string{pin}})
	check(get(u), task, chatted)
	put(u, sidebarProjects, sidebarList{Removed: []string{task, chatted}})
	check(get(u))
	dbfx.Issue(t, "Later", testutil.Cols{"project_id": task, "creator_id": u})
	check(get(u))
	other := user("member")
	existing := dbfx.Project(t, "Preexisting", testutil.Cols{"creator_type": "member", "creator_id": other})
	put(other, "v1_sidebar", sidebarList{Order: []string{chatted, task}, Added: []string{chatted, task}, Removed: []string{existing}})
	check(get(other), chatted, task)
	// A rollback leaves installed clients with their original read/write access.
	provider.Set(featureflags.MulticaV1, featureflag.Rule{Default: true})
	provider.Set(featureflags.NewLayout, featureflag.Rule{Default: false})
	if h.layoutTourEnabled(t.Context(), testWorkspaceID, owner) {
		t.Fatal("layout rollback consumed the tour")
	}
	check(get(other), chatted, task)
	put(other, sidebarProjects, sidebarList{Removed: []string{chatted}})
	check(get(other), task)
}
