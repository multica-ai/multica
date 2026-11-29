package telegram

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestMenuSaveSynchronizesPrivateScopesAndRetryDoesNotWriteConfig(t *testing.T) {
	var calls []map[string]any
	fail := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		body["method"] = r.URL.Path
		calls = append(calls, body)
		if fail && body["scope"].(map[string]any)["chat_id"] == float64(222) {
			_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"description":"retry","parameters":{"retry_after":3}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer srv.Close()
	cfg, _ := json.Marshal(installConfig{AppID: "12345", BotTokenEncrypted: sealMenuTestToken(t), Menu: testMenu()})
	q := &fakeTelegramInstallQueries{got: db.ChannelInstallation{ID: telegramTestUUID(9), WorkspaceID: telegramTestUUID(1), AgentID: telegramTestUUID(2), Status: "active", Config: cfg}, members: []db.ListTelegramMenuMembersRow{
		{UserID: telegramTestUUID(3), Name: "Alice", ChannelUserID: "111"},
		{UserID: telegramTestUUID(4), Name: "Bob", ChannelUserID: "222"},
	}}
	svc := newTelegramInstallTestService(t, q)
	svc.apiBase, svc.httpClient = srv.URL, srv.Client()
	menu := testMenu()
	menu.Audience = MenuAudience{Mode: "all_bound"}
	out, err := svc.UpdateMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1), menu, true)
	if err != nil {
		t.Fatal(err)
	}
	if out.Menu == nil || len(out.SyncResults) != 2 || !out.SyncResults[0].OK || out.SyncResults[1].OK || out.SyncResults[1].RetryAfter != 3 {
		t.Fatalf("save = %+v", out)
	}
	if len(calls) != 2 || calls[0]["scope"].(map[string]any)["type"] != "chat" {
		t.Fatalf("scopes = %v", calls)
	}
	if !strings.HasSuffix(calls[0]["method"].(string), "/setMyCommands") {
		t.Fatal(calls)
	}
	encoded, _ := json.Marshal(out)
	if strings.Contains(string(encoded), "chat_id") || strings.Contains(string(encoded), "encrypted") {
		t.Fatalf("private routing leaked: %s", encoded)
	}
	writes := q.menuWrites
	fail = false
	out, err = svc.UpdateMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1), nil, false)
	if err != nil || q.menuWrites != writes || !out.SyncResults[1].OK {
		t.Fatalf("retry = %+v, %v, writes %d", out, err, q.menuWrites)
	}
	_, err = svc.UpdateMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(calls[len(calls)-1]["method"].(string), "/deleteMyCommands") {
		t.Fatal(calls)
	}
}

func sealMenuTestToken(t *testing.T) string {
	t.Helper()
	b, err := telegramInstallTestBox(t).Seal([]byte("12345:fake"))
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func TestBindingLifecycleSynchronizesAndCleansCommands(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.URL.Path)
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer srv.Close()
	cfg, _ := json.Marshal(installConfig{AppID: "12345", BotTokenEncrypted: sealMenuTestToken(t), Menu: testMenu()})
	q := &fakeTelegramInstallQueries{got: db.ChannelInstallation{ID: telegramTestUUID(9), WorkspaceID: telegramTestUUID(1), Status: "active", Config: cfg}, members: []db.ListTelegramMenuMembersRow{{UserID: telegramTestUUID(3), Name: "Alice", ChannelUserID: "111"}}}
	svc := newTelegramInstallTestService(t, q)
	svc.apiBase, svc.httpClient = srv.URL, srv.Client()
	ctx := context.Background()
	if !svc.SyncBoundMember(ctx, telegramTestUUID(1), telegramTestUUID(9), "111") || !strings.HasSuffix(methods[0], "/setMyCommands") {
		t.Fatalf("bind sync = %v", methods)
	}
	q.cleanupTargets = []db.ListTelegramMemberMenuTargetsRow{{InstallationID: telegramTestUUID(9), Config: cfg, ChannelUserID: "111"}}
	cleanup, err := svc.MemberMenuCleanup(ctx, telegramTestUUID(1), telegramTestUUID(3))
	if err != nil {
		t.Fatal(err)
	}
	if len(methods) != 1 {
		t.Fatal("cleanup ran before membership commit")
	}
	q.members = nil
	cleanup()
	if svc.SyncBoundMember(ctx, telegramTestUUID(1), telegramTestUUID(9), "111") {
		t.Fatal("unbound member synchronized")
	}
	if len(methods) != 2 || !strings.HasSuffix(methods[1], "/deleteMyCommands") {
		t.Fatal(methods)
	}
}

func TestPrivateMessageRetriesCommandSyncOnceWithoutInvokingAgent(t *testing.T) {
	var syncs, delivered int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":20}}`))
	}))
	defer srv.Close()
	c := &telegramChannel{botID: 999, menu: testMenu(), api: newBotAPI(srv.URL, "fake", srv.Client()), menuAuthorize: func(context.Context, channel.InboundMessage) error { return nil }, menuSync: func(context.Context, channel.InboundMessage) bool { syncs++; return true }, handler: func(context.Context, channel.InboundMessage) error { delivered++; return nil }}
	for i := 0; i < 2; i++ {
		if err := c.dispatch(context.Background(), Update{Message: &Message{MessageID: int64(i + 1), From: &User{ID: 111}, Chat: Chat{ID: 111, Type: "private"}, Text: "/tools"}}); err != nil {
			t.Fatal(err)
		}
	}
	if syncs != 1 || delivered != 0 {
		t.Fatalf("syncs=%d agent calls=%d", syncs, delivered)
	}
}

func TestSwitchBotCleansOldScopesAndSynchronizesNewBot(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":67890,"is_bot":true,"username":"new_example_bot"}}`))
		case strings.HasSuffix(r.URL.Path, "/getWebhookInfo"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"url":""}}`))
		case strings.HasSuffix(r.URL.Path, "/deleteMyCommands"):
			_, _ = w.Write([]byte(`{"ok":false,"error_code":401,"description":"Unauthorized"}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	defer srv.Close()
	cfg, _ := json.Marshal(installConfig{AppID: "12345", BotTokenEncrypted: sealMenuTestToken(t), Menu: testMenu()})
	q := &fakeTelegramInstallQueries{rowID: telegramTestUUID(9), got: db.ChannelInstallation{ID: telegramTestUUID(9), WorkspaceID: telegramTestUUID(1), AgentID: telegramTestUUID(2), Status: "active", Config: cfg}, members: []db.ListTelegramMenuMembersRow{{UserID: telegramTestUUID(3), ChannelUserID: "111"}}}
	svc := newTelegramInstallTestService(t, q)
	svc.apiBase, svc.httpClient = srv.URL, srv.Client()
	row, err := svc.Register(context.Background(), RegisterParams{WorkspaceID: telegramTestUUID(1), AgentID: telegramTestUUID(2), BotToken: "67890:fake"})
	if err != nil {
		t.Fatalf("old token cleanup blocked reconnect: %v", err)
	}
	out := svc.SyncInstallation(context.Background(), row)
	if len(out) != 1 || !out[0].OK {
		t.Fatalf("new bot sync = %+v", out)
	}
	if !slices.Contains(calls, "/bot12345:fake/deleteMyCommands") || !slices.Contains(calls, "/bot67890:fake/setMyCommands") {
		t.Fatalf("bot scopes = %v", calls)
	}
}

func TestInstallationWithExplicitlyRemovedMenuClearsPrivateScopes(t *testing.T) {
	var method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":12345,"is_bot":true,"username":"example_bot"}}`))
		case strings.HasSuffix(r.URL.Path, "/getWebhookInfo"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"url":""}}`))
		default:
			method = r.URL.Path
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	defer srv.Close()
	cfg, _ := json.Marshal(installConfig{AppID: "12345", BotTokenEncrypted: sealMenuTestToken(t), Menu: testMenu()})
	q := &fakeTelegramInstallQueries{rowID: telegramTestUUID(9), got: db.ChannelInstallation{ID: telegramTestUUID(9), WorkspaceID: telegramTestUUID(1), AgentID: telegramTestUUID(2), Config: cfg}, members: []db.ListTelegramMenuMembersRow{{UserID: telegramTestUUID(3), ChannelUserID: "111"}}}
	svc := newTelegramInstallTestService(t, q)
	svc.apiBase, svc.httpClient = srv.URL, srv.Client()
	_, out, err := svc.RegisterAndSync(context.Background(), RegisterParams{WorkspaceID: telegramTestUUID(1), AgentID: telegramTestUUID(2), BotToken: "12345:fake", MenuPresent: true})
	if err != nil || len(out) != 1 || !out[0].OK || !strings.HasSuffix(method, "/deleteMyCommands") {
		t.Fatalf("remove scope = %+v method=%s error=%v", out, method, err)
	}
}

func TestMissingPrivateChatIsCleanOnlyForCommandDeletion(t *testing.T) {
	for _, tc := range []struct {
		name        string
		menu        *MenuConfig
		code        int
		description string
		wantOK      bool
	}{
		{"delete absent scope", nil, 400, "Bad Request: chat not found", true},
		{"set absent scope", testMenu(), 400, "Bad Request: chat not found", false},
		{"delete transport service failure", nil, 500, "Internal Server Error", false},
		{"delete invalid credentials", nil, 401, "Unauthorized", false},
		{"delete different bad request", nil, 400, "Bad Request: invalid scope", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": tc.code, "description": tc.description})
			}))
			defer srv.Close()
			cfg, _ := json.Marshal(installConfig{AppID: "12345", BotTokenEncrypted: sealMenuTestToken(t), Menu: testMenu()})
			q := &fakeTelegramInstallQueries{got: db.ChannelInstallation{ID: telegramTestUUID(9), WorkspaceID: telegramTestUUID(1), Status: "active", Config: cfg}, members: []db.ListTelegramMenuMembersRow{{UserID: telegramTestUUID(3), ChannelUserID: "111"}}}
			svc := newTelegramInstallTestService(t, q)
			svc.apiBase, svc.httpClient = srv.URL, srv.Client()
			settings, err := svc.UpdateMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1), tc.menu, true)
			if err != nil {
				t.Fatal(err)
			}
			out := settings.SyncResults
			if len(out) != 1 || out[0].OK != tc.wantOK {
				t.Fatalf("sync results=%+v, want success %v", out, tc.wantOK)
			}
			if tc.wantOK && (out[0].Error != "" || out[0].RetryAfter != 0) {
				t.Fatalf("already-clean scope reported failure: %+v", out[0])
			}
		})
	}
}

func TestSelectedAudienceIgnoresAbsentScopeAndRegistersOnFirstPrivateMessage(t *testing.T) {
	var mu sync.Mutex
	started := map[int64]bool{}
	registrations := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Scope struct {
				ChatID int64 `json:"chat_id"`
			} `json:"scope"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/setMyCommands") {
			registrations++
		}
		if !started[body.Scope.ChatID] {
			_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer srv.Close()
	cfg, _ := json.Marshal(installConfig{AppID: "12345", BotTokenEncrypted: sealMenuTestToken(t), Menu: testMenu()})
	q := &fakeTelegramInstallQueries{got: db.ChannelInstallation{ID: telegramTestUUID(9), WorkspaceID: telegramTestUUID(1), Status: "active", Config: cfg}, members: []db.ListTelegramMenuMembersRow{{UserID: telegramTestUUID(3), ChannelUserID: "111"}, {UserID: telegramTestUUID(4), ChannelUserID: "222"}}}
	svc := newTelegramInstallTestService(t, q)
	svc.apiBase, svc.httpClient = srv.URL, srv.Client()
	out := svc.SyncInstallation(context.Background(), q.got)
	if len(out) != 2 || out[0].OK || !out[1].OK {
		t.Fatalf("before first chat: %+v", out)
	}
	mu.Lock()
	started[111] = true
	mu.Unlock()
	delivered := 0
	c := &telegramChannel{botID: 12345, menu: testMenu(), menuSync: svc.SyncPrivateMessage, handler: func(context.Context, channel.InboundMessage) error { delivered++; return nil }}
	for i := int64(1); i <= 2; i++ {
		if err := c.dispatch(context.Background(), Update{Message: &Message{MessageID: i, From: &User{ID: 111}, Chat: Chat{ID: 111, Type: "private"}, Text: "hello"}}); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	count := registrations
	mu.Unlock()
	if delivered != 2 || count != 2 {
		t.Fatalf("delivered=%d registrations=%d; first message must supplement once", delivered, count)
	}
	outAfterRemoval, err := svc.UpdateMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1), nil, true)
	if err != nil || len(outAfterRemoval.SyncResults) != 2 {
		t.Fatalf("menu removal results=%+v error=%v", outAfterRemoval, err)
	}
	for _, result := range outAfterRemoval.SyncResults {
		if !result.OK {
			t.Fatalf("removed menu left a false failure: %+v", result)
		}
	}
}

func TestMenuFreeInstallationDoesNotSynchronizeCommands(t *testing.T) {
	commands := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":12345,"is_bot":true,"username":"example_bot"}}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/getWebhookInfo") {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"url":""}}`))
			return
		}
		commands++
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer srv.Close()
	cfg, _ := json.Marshal(installConfig{AppID: "12345", BotTokenEncrypted: sealMenuTestToken(t)})
	q := &fakeTelegramInstallQueries{rowID: telegramTestUUID(9), got: db.ChannelInstallation{ID: telegramTestUUID(9), WorkspaceID: telegramTestUUID(1), AgentID: telegramTestUUID(2), Status: "active", Config: cfg}, members: []db.ListTelegramMenuMembersRow{{UserID: telegramTestUUID(3), ChannelUserID: "111"}}}
	svc := newTelegramInstallTestService(t, q)
	svc.apiBase, svc.httpClient = srv.URL, srv.Client()
	inst, results, err := svc.RegisterAndSync(context.Background(), RegisterParams{WorkspaceID: telegramTestUUID(1), AgentID: telegramTestUUID(2), BotToken: "12345:rotated"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Revoke(context.Background(), inst.ID); err != nil {
		t.Fatal(err)
	}
	svc.ClearInstallationCommands(context.Background(), inst)
	if commands != 0 || len(results) != 0 {
		t.Fatalf("menu-free connection/revocation issued %d commands calls, results=%+v", commands, results)
	}
	_, results, err = svc.RegisterAndSync(context.Background(), RegisterParams{WorkspaceID: telegramTestUUID(1), AgentID: telegramTestUUID(2), BotToken: "12345:rotated", MenuPresent: true})
	if err != nil || commands != 0 || len(results) != 0 {
		t.Fatalf("explicit null without a prior menu issued %d calls, results=%+v error=%v", commands, results, err)
	}

}
