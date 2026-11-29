package telegram

import (
	"context"
	"encoding/json"
	"errors"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"strings"
	"testing"
)

func TestRegisterPersistsInstallationMenu(t *testing.T) {
	srv := telegramInstallAPIServer(t, "")
	defer srv.Close()
	q := &fakeTelegramInstallQueries{rowID: telegramTestUUID(9)}
	svc := newTelegramInstallTestService(t, q)
	svc.apiBase, svc.httpClient = srv.URL, srv.Client()
	_, err := svc.Register(context.Background(), RegisterParams{
		WorkspaceID: telegramTestUUID(1), AgentID: telegramTestUUID(2),
		InitiatorID: telegramTestUUID(3), BotToken: "12345:fake", Menu: func() *MenuConfig { m := testMenu(); m.Audience = MenuAudience{Mode: "all_bound"}; return m }(),
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg installConfig
	if err := json.Unmarshal(q.upsert.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Menu == nil || cfg.Menu.Pages[0].Actions[0].Request != "Show my task status." {
		t.Fatalf("menu was not saved: %s", q.upsert.Config)
	}
}

func TestRegisterRejectsInvalidMenuBeforeContactingTelegram(t *testing.T) {
	q := &fakeTelegramInstallQueries{}
	svc := newTelegramInstallTestService(t, q)
	svc.apiBase = "http://127.0.0.1:1"
	m := testMenu()
	m.Pages[0].Actions[0].Request = ""
	if _, err := svc.Register(context.Background(), RegisterParams{BotToken: "12345:fake", Menu: m}); !errors.Is(err, ErrInvalidMenuConfig) {
		t.Fatalf("want menu validation error before any network call, got %v", err)
	}
	if q.upsertCalled {
		t.Fatal("invalid config persisted")
	}
}

func TestReconnectWithoutMenuPreservesSavedMenu(t *testing.T) {
	srv := telegramInstallAPIServer(t, "")
	defer srv.Close()
	cfg, _ := json.Marshal(installConfig{Menu: testMenu(), AppID: "12345"})
	q := &fakeTelegramInstallQueries{listed: []db.ChannelInstallation{{AgentID: telegramTestUUID(2), Config: cfg}}}
	svc := newTelegramInstallTestService(t, q)
	svc.apiBase, svc.httpClient = srv.URL, srv.Client()
	_, err := svc.Register(context.Background(), RegisterParams{
		WorkspaceID: telegramTestUUID(1), AgentID: telegramTestUUID(2), BotToken: "12345:rotated",
	})
	if err != nil {
		t.Fatal(err)
	}
	var saved installConfig
	if err := json.Unmarshal(q.upsert.Config, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Menu == nil || saved.Menu.Pages[0].Command != "tools" {
		t.Fatal("reconnect lost menu")
	}
}

func TestMenuUpdateDoesNotRequireOrReplaceToken(t *testing.T) {
	cfg, _ := json.Marshal(installConfig{AppID: "12345", BotTokenEncrypted: "opaque-ciphertext", Menu: testMenu()})
	q := &fakeTelegramInstallQueries{members: []db.ListTelegramMenuMembersRow{{UserID: telegramTestUUID(3), Name: "Alice", ChannelUserID: "111"}}, got: db.ChannelInstallation{ID: telegramTestUUID(9), WorkspaceID: telegramTestUUID(1), AgentID: telegramTestUUID(2), Status: "active", Config: cfg}}
	svc := newTelegramInstallTestService(t, q)
	changed := testMenu()
	changed.RootText = "Updated"
	out, err := svc.UpdateMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1), changed, true)
	if err != nil || out.Menu.RootText != "Updated" {
		t.Fatalf("update = %+v, %v", out, err)
	}
	read, err := svc.GetMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1))
	if err != nil || read.Menu.RootText != "Updated" {
		t.Fatalf("read = %+v, %v", read, err)
	}
	var saved installConfig
	_ = json.Unmarshal(q.got.Config, &saved)
	if saved.BotTokenEncrypted != "opaque-ciphertext" {
		t.Fatal("menu update replaced credentials")
	}
	before := q.menuWrites
	_, err = svc.UpdateMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1), nil, false)
	if err != nil || q.menuWrites != before {
		t.Fatalf("omitted menu wrote config: %v", err)
	}
	out, err = svc.UpdateMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1), nil, true)
	if err != nil || out.Menu != nil {
		t.Fatalf("remove = %+v, %v", out, err)
	}
}

func TestMenuAudienceOnlyAddsBoundMembersAndRetainsUnboundSelections(t *testing.T) {
	cfg, _ := json.Marshal(installConfig{AppID: "12345", Menu: nil})
	q := &fakeTelegramInstallQueries{got: db.ChannelInstallation{ID: telegramTestUUID(9), WorkspaceID: telegramTestUUID(1), AgentID: telegramTestUUID(2), Status: "active", Config: cfg}}
	svc := newTelegramInstallTestService(t, q)
	_, err := svc.UpdateMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1), testMenu(), true)
	if !errors.Is(err, ErrInvalidMenuConfig) {
		t.Fatalf("unbound selection accepted: %v", err)
	}
	q.members = []db.ListTelegramMenuMembersRow{{UserID: telegramTestUUID(3), Name: "Alice", ChannelUserID: "111"}}
	_, err = svc.UpdateMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1), testMenu(), true)
	if err != nil {
		t.Fatal(err)
	}
	q.members = nil
	menu := testMenu()
	menu.RootText = "Still selected"
	out, err := svc.UpdateMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1), menu, true)
	if err != nil || len(out.Menu.Audience.UserIDs) != 1 {
		t.Fatalf("existing unbound selection lost: %+v, %v", out, err)
	}
}

func TestMenuSettingsNeverExposeTelegramIdentity(t *testing.T) {
	cfg, _ := json.Marshal(installConfig{AppID: "12345", BotTokenEncrypted: "ciphertext", Menu: testMenu()})
	q := &fakeTelegramInstallQueries{got: db.ChannelInstallation{ID: telegramTestUUID(9), WorkspaceID: telegramTestUUID(1), Config: cfg}, members: []db.ListTelegramMenuMembersRow{{UserID: telegramTestUUID(3), Name: "Alice", ChannelUserID: "987654321"}}}
	out, err := newTelegramInstallTestService(t, q).GetMenu(context.Background(), telegramTestUUID(9), telegramTestUUID(1))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "987654321") || strings.Contains(string(raw), "ciphertext") || len(out.Members) != 1 {
		t.Fatalf("unsafe settings: %s", raw)
	}
}
