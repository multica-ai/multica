package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestBrowserPushDestination(t *testing.T) {
	for _, raw := range []string{
		"https://web.push.apple.com/device",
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
