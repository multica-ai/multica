package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestBrowserPushDestination(t *testing.T) {
	for _, raw := range []string{
		"https://web.push.apple.com/device",
		"https://WEB.PUSH.APPLE.COM:443/device",
		"https://updates.push.services.mozilla.com/wpush/v2/device",
		"https://fcm.googleapis.com/fcm/send/device",
		"https://fcm.googleapis.com/wp/device",
		"https://wns2-example.notify.windows.com/w/?token=device",
		"https://cloud.notify.windows.com:443/?token=device",
	} {
		if !pushEndpointAllowed(raw) {
			t.Errorf("rejected %s", raw)
		}
	}
	for _, raw := range []string{
		"https://example.org/wp/device",
		"http://web.push.apple.com/device",
		"https://web.push.apple.com:80/device",
		"https://fcm.googleapis.com@localhost/wp/device",
		"https://fcm.googleapis.com/other",
		"https://web.push.apple.com.example.org/device",
		"https://fake-notify.windows.com/device",
		"https://edge.notify.windows.com.example.org/device",
		"https://edge.notify.windows.com@other.example.org/device",
		"https://notify.windows.com/device",
		"https://.notify.windows.com/device",
		"https://..notify.windows.com/device",
		"https://edge..notify.windows.com/device",
		"https://a..b.notify.windows.com/device",
		"https://edge.notify.windows.com:8443/device",
		"http://edge.notify.windows.com/device",
		"https://edge.notify.windows.com/",
	} {
		if pushEndpointAllowed(raw) {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestBrowserPushChatAudience(t *testing.T) {
	e := events.Event{Type: protocol.EventChatDone, WorkspaceID: "w", ChatSessionOwnerID: "owner", ChatSessionID: "s"}
	p := protocol.ChatDonePayload{MessageID: "m", ChatSessionID: "s"}
	e.Payload = p
	if _, ok := browserAlertFor(e); ok {
		t.Fatal("completion without personal alert")
	}
	p.Notification = &protocol.ChatReplyNotification{WorkspaceID: "w"}
	e.Payload = p
	if a, ok := browserAlertFor(e); !ok || a.user != "owner" || a.id != "m" || a.chat != "s" {
		t.Fatal(a)
	}
	e.Type = protocol.EventProjectChatActivity
	e.Payload = protocol.ProjectChatActivityPayload{WorkspaceID: "w", ChatSessionID: "s", MessageID: "m"}
	if a, ok := browserAlertFor(e); !ok || !a.project {
		t.Fatal(a)
	}
	e.WorkspaceID = "other"
	if _, ok := browserAlertFor(e); ok {
		t.Fatal("mixed workspaces")
	}
}

type pushClient func(*http.Request) (*http.Response, error)

func (f pushClient) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestBrowserPushExpiryPlan(t *testing.T) {
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// A tiny fixture can favor a sequential scan even with a usable index.
	if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	query := generatedQueries(t, filepath.Join("..", "..", "pkg", "db", "generated", "browser_push.sql.go"))["DeleteExpiredBrowserPush"]
	var plan string
	if err := tx.QueryRow(ctx, "EXPLAIN (COSTS OFF, FORMAT JSON) "+query).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan, "Seq Scan") || !strings.Contains(plan, "idx_browser_push_expires") {
		t.Fatalf("cleanup must seek expired subscriptions: %s", plan)
	}
}

func TestBrowserPushDeliveryAccess(t *testing.T) {
	ws := testWorkspaceID
	user := dbfx.User(t, "Push recipient", randomID()+"@example.test")
	member := dbfx.Member(t, ws, user, "member")
	agent := dbfx.Agent(t, "Chat agent", "", testutil.Cols{"owner_id": user})
	session := dbfx.ChatSession(t, agent, testutil.Cols{"creator_id": user})
	project := dbfx.Project(t, "Private", testutil.Cols{"visibility": "private"})
	issue := dbfx.Issue(t, "Private issue", testutil.Cols{"project_id": project})
	inboxAlert := func(issueID any) browserAlert {
		id := dbfx.Insert(t, "inbox_item", testutil.Cols{
			"workspace_id": ws, "recipient_type": "member", "recipient_id": user,
			"type": "mentioned", "title": "Alert", "issue_id": issueID,
		})
		return browserAlert{workspace: ws, user: user, id: id}
	}
	chat := browserAlert{workspace: ws, user: user, chat: session, id: randomID()}
	standalone, private := inboxAlert(nil), inboxAlert(issue)

	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "https://web.push.apple.com/" + randomID()
	dbfx.InsertNoID(t, "browser_push", testutil.Cols{
		"endpoint": endpoint, "user_id": user, "login_id": randomID(), "application_key": pub,
		"p256dh": key, "auth_secret": "AAAAAAAAAAAAAAAAAAAAAA", "expires_at": time.Now().Add(time.Hour),
	}, "endpoint = $1", endpoint)
	calls := 0
	h := &Handler{Queries: testHandler.Queries, browserPush: &browserPushConfig{
		private: priv, public: pub, contact: "admin@example.org",
		client: pushClient(func(*http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody}, nil
		}),
	}}
	check := func(name string, alert browserAlert, want int) {
		t.Helper()
		calls = 0
		h.deliverBrowserAlert(t.Context(), alert)
		if calls != want {
			t.Errorf("%s: got %d deliveries, want %d", name, calls, want)
		}
	}
	check("member chat", chat, 1)
	check("member standalone inbox", standalone, 1)
	check("nonparticipant private issue", private, 0)
	provider := featureflag.NewStaticProvider()
	h.FeatureFlags = featureflag.NewService(provider)
	dbfx.Exec(t, `UPDATE inbox_item SET details = '{"request_waiting":"true"}' WHERE id IN ($1, $2)`, standalone.id, private.id)
	provider.Set(featureflags.NewLayout, featureflag.Rule{Default: true})
	check("layout alone still announces waiting", standalone, 1)
	provider.Set(featureflags.MulticaV1, featureflag.Rule{Default: true})
	check("legacy waiting tab", standalone, 0)
	dbfx.Exec(t, "UPDATE browser_push SET classic = true WHERE endpoint = $1", endpoint)
	check("legacy classic device", standalone, 1)
	provider.Set(featureflags.NewInbox, featureflag.Rule{Default: true})
	check("explicit inbox on a classic device", standalone, 0)
	dbfx.Exec(t, "UPDATE browser_push SET classic = false WHERE endpoint = $1", endpoint)
	provider.Set(featureflags.NewInbox, featureflag.Rule{Default: false})
	check("inbox rollback in the trial", standalone, 1)
	provider.Set(featureflags.NewInbox, featureflag.Rule{Default: true})
	// Reuse the same queued alerts and subscription after a role change.
	dbfx.Exec(t, "UPDATE member SET role = 'guest' WHERE id = $1", member)
	check("guest chat", chat, 0)
	check("guest standalone inbox", standalone, 0)
	check("guest outside project", private, 0)
	dbfx.InsertNoID(t, "project_member", testutil.Cols{
		"workspace_id": ws, "project_id": project, "user_id": user,
	}, "project_id = $1 AND user_id = $2", project, user)
	check("guest in project", private, 1)
}

func TestBrowserPushSessionDelivery(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WEB_PUSH_PRIVATE_KEY", priv)
	t.Setenv("WEB_PUSH_CONTACT", "admin@example.org")
	cfg := loadBrowserPush()
	if cfg == nil || cfg.public != pub {
		t.Fatal("configuration")
	}
	h := &Handler{Queries: q, browserPush: cfg}
	uid, ws := parseUUID(testUserID), parseUUID(testWorkspaceID)
	user, err := q.GetUser(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	login := func() string {
		cookie, err := h.issueJWT(user, auth.SessionClientLogin)
		if err != nil {
			t.Fatal(err)
		}
		return cookie
	}
	token, other := login(), login()
	_, deviceKey, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	sub := webpush.Subscription{Endpoint: "https://web.push.apple.com/" + randomID(), Keys: webpush.Keys{Auth: "AAAAAAAAAAAAAAAAAAAAAA", P256dh: deviceKey}}
	call := func(cookie, action, tab string) bool {
		t.Helper()
		req := newRequest("POST", "/api/me/browser-push", browserPushRequest{UserID: testUserID, Subscription: sub, ApplicationKey: pub, Tab: tab, Action: action})
		req.AddCookie(&http.Cookie{Name: auth.AuthCookieName, Value: cookie})
		w := httptest.NewRecorder()
		h.BrowserPush(w, req)
		var out struct {
			Active bool `json:"active"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%s %d %s", action, w.Code, w.Body.String())
		}
		return out.Active
	}
	if call(token, "check", "") || !call(token, "subscribe", "") || !call(token, "subscribe", "") || call(other, "check", "") {
		t.Fatal("session binding")
	}
	call(other, "unsubscribe", "")
	if !call(token, "check", "") {
		t.Fatal("other session removed subscription")
	}
	pref := func(data string) {
		if _, err := q.UpsertNotificationPreference(ctx, db.UpsertNotificationPreferenceParams{UserID: uid, WorkspaceID: ws, Preferences: []byte(data)}); err != nil {
			t.Fatal(err)
		}
	}
	pref("{}")
	bus := events.New()
	var a browserAlert
	bus.Subscribe(protocol.EventInboxNew, func(e events.Event) { a, _ = browserAlertFor(e) })
	_, added, err := inbox.Deliver(ctx, q, bus, inbox.Notification{Params: db.CreateInboxItemParams{WorkspaceID: ws, RecipientType: "member", RecipientID: uid, Type: "mentioned", Title: "private", Severity: "info", Details: []byte("{}")}})
	if err != nil || !added || a.id == "" {
		t.Fatalf("inbox %v %v", added, err)
	}
	calls := 0
	cfg.client = pushClient(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != sub.Endpoint || r.Header.Get("Authorization") == "" || r.Header.Get("Content-Encoding") != "aes128gcm" {
			t.Fatal("invalid push request")
		}
		return &http.Response{StatusCode: 410, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	call(token, "focus", "one")
	call(token, "focus", "two")
	call(token, "blur", "one")
	h.deliverBrowserAlert(ctx, a)
	call(token, "blur", "two")
	pref(`{"system_notifications":"muted"}`)
	h.deliverBrowserAlert(ctx, a)
	if calls != 0 {
		t.Fatal("focus or mute ignored")
	}
	pref("{}")
	h.deliverBrowserAlert(ctx, a)
	if calls != 1 || call(token, "check", "") {
		t.Fatalf("deliver and remove expired endpoint, calls=%d", calls)
	}
	call(token, "subscribe", "")
	req := newRequest("POST", "/auth/logout", nil)
	req.AddCookie(&http.Cookie{Name: auth.AuthCookieName, Value: token})
	h.Logout(httptest.NewRecorder(), req)
	if call(token, "check", "") {
		t.Fatal("logout did not revoke")
	}
}
