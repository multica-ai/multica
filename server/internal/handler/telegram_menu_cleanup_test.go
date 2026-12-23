package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/integrations/telegram"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type menuCleanupTransport func(*http.Request) (*http.Response, error)

func (fn menuCleanupTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestDeleteMemberCleansTelegramCommandsAfterCommit(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	f.WorkspaceID = f.Workspace(t, "Telegram cleanup", "telegram-cleanup-"+uuid.NewString())
	f.Member(t, f.WorkspaceID, testUserID, "owner")
	removed := f.User(t, "Removed member", "menu-removed-"+uuid.NewString()+"@example.test")
	memberID := f.Member(t, f.WorkspaceID, removed, "member")
	agentID := f.Agent(t, "Cleanup bot", f.Runtime(t, "Cleanup runtime"))
	box, err := secretbox.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	token := "12345:cleanup-" + uuid.NewString()
	sealed, err := box.Seal([]byte(token))
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(map[string]any{"app_id": uuid.NewString(), "bot_token_encrypted": base64.StdEncoding.EncodeToString(sealed), "menu": telegram.MenuConfig{
		Audience: telegram.MenuAudience{Mode: "selected", UserIDs: []string{removed}}, RootText: "Choose", BackText: "Back", Pages: []telegram.MenuPage{{Command: "tasks", Title: "Tasks", Actions: []telegram.MenuAction{{ID: "status", Label: "Status", Request: "Show tasks"}}}},
	}})
	instID := f.Insert(t, "channel_installation", testutil.Cols{"workspace_id": f.WorkspaceID, "agent_id": agentID, "channel_type": "telegram", "installer_user_id": testUserID, "config": cfg})
	f.Insert(t, "channel_user_binding", testutil.Cols{"workspace_id": f.WorkspaceID, "installation_id": instID, "multica_user_id": removed, "channel_type": "telegram", "channel_user_id": "111"})
	svc, err := telegram.NewInstallService(testHandler.Queries, testPool, box, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := *testHandler
	h.TelegramInstall = svc
	called := make(chan int64, 1)
	original := http.DefaultTransport
	http.DefaultTransport = menuCleanupTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.telegram.org" || req.URL.Path != "/bot"+token+"/deleteMyCommands" {
			return original.RoundTrip(req)
		}
		var body struct {
			Scope struct {
				Type   string `json:"type"`
				ChatID int64  `json:"chat_id"`
			} `json:"scope"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Scope.Type != "chat" {
			t.Errorf("cleanup scope=%s", body.Scope.Type)
		}
		_, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{WorkspaceID: parseUUID(f.WorkspaceID), UserID: parseUUID(removed)})
		if err != pgx.ErrNoRows {
			t.Errorf("cleanup ran before membership removal committed: %v", err)
		}
		called <- body.Scope.ChatID
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":true}`))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = original })
	req := newRequest(http.MethodDelete, "/api/workspaces/"+f.WorkspaceID+"/members/"+memberID, nil)
	req.Header.Set("X-Workspace-ID", f.WorkspaceID)
	req = withURLParams(req, "id", f.WorkspaceID, "memberId", memberID)
	testutil.Call(t, h.DeleteMember, req).Want(http.StatusNoContent)
	select {
	case chatID := <-called:
		if chatID != 111 {
			t.Fatalf("cleanup chat=%d", chatID)
		}
	default:
		t.Fatal("member removal did not clean private commands")
	}
	out, err := svc.GetMenu(context.Background(), parseUUID(instID), parseUUID(f.WorkspaceID))
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range out.Members {
		if member.UserID == removed {
			t.Fatal("departed member remains a menu candidate")
		}
	}
}

type failingMenuCleanupQueries struct {
	*pgxpool.Pool
	calls *atomic.Int32
}

func (q failingMenuCleanupQueries) Query(context.Context, string, ...any) (pgx.Rows, error) {
	q.calls.Add(1)
	return nil, errors.New("simulated menu binding lookup failure")
}

func TestDeleteMemberContinuesWhenTelegramCleanupLookupFails(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	f.WorkspaceID = f.Workspace(t, "Menu lookup failure", "menu-lookup-failure-"+uuid.NewString())
	f.Member(t, f.WorkspaceID, testUserID, "owner")
	removed := f.User(t, "Removed member", "menu-lookup-"+uuid.NewString()+"@example.test")
	memberID := f.Member(t, f.WorkspaceID, removed, "member")
	box, err := secretbox.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	calls := &atomic.Int32{}
	svc, err := telegram.NewInstallService(db.New(failingMenuCleanupQueries{Pool: testPool, calls: calls}), testPool, box, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := *testHandler
	h.TelegramInstall = svc
	req := newRequest(http.MethodDelete, "/api/workspaces/"+f.WorkspaceID+"/members/"+memberID, nil)
	req.Header.Set("X-Workspace-ID", f.WorkspaceID)
	req = withURLParams(req, "id", f.WorkspaceID, "memberId", memberID)
	testutil.Call(t, h.DeleteMember, req).Want(http.StatusNoContent)
	if calls.Load() == 0 {
		t.Fatal("cleanup lookup failure was not exercised")
	}
	_, err = h.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{WorkspaceID: parseUUID(f.WorkspaceID), UserID: parseUUID(removed)})
	if err != pgx.ErrNoRows {
		t.Fatalf("member removal did not commit: %v", err)
	}
}
