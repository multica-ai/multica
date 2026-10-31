package telegram

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestReconnectPreservesMenuWithRealQueries(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	f := dbfx.New(testPool, "", "")
	f.UserID = f.User(t, "Menu owner", "menu-owner-"+uuid.NewString()+"@example.test")
	f.WorkspaceID = f.Workspace(t, "Menu reconnect", "menu-reconnect-"+uuid.NewString())
	f.Member(t, f.WorkspaceID, f.UserID, "owner")
	agentID := f.Agent(t, "Menu agent", f.Runtime(t, "Menu runtime"))
	appID := strconv.FormatInt(time.Now().UnixNano(), 10)
	menu := testMenu()
	config, _ := json.Marshal(installConfig{AppID: appID, Menu: menu, BotTokenEncrypted: "unused-test-ciphertext"})
	id := f.Insert(t, "channel_installation", dbfx.Cols{"workspace_id": f.WorkspaceID, "agent_id": agentID, "channel_type": "telegram", "installer_user_id": f.UserID, "config": config})
	svc, err := NewInstallService(db.New(testPool), testPool, telegramInstallTestBox(t), testLogger())
	if err != nil {
		t.Fatal(err)
	}
	srv := telegramInstallAPIServer(t, "")
	defer srv.Close()
	svc.apiBase, svc.httpClient = srv.URL, srv.Client()
	toUUID := func(id string) pgtype.UUID {
		var value pgtype.UUID
		if err := value.Scan(id); err != nil {
			t.Fatal(err)
		}
		return value
	}
	params := RegisterParams{WorkspaceID: toUUID(f.WorkspaceID), AgentID: toUUID(agentID), InitiatorID: toUUID(f.UserID), BotToken: appID + ":rotated"}
	_, err = svc.Register(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	out, err := svc.GetMenu(context.Background(), toUUID(id), params.WorkspaceID)
	if err != nil || !reflect.DeepEqual(out.Menu, menu) {
		t.Fatalf("reconnect readback=%+v error=%v", out, err)
	}
	params.MenuPresent = true
	_, err = svc.Register(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	out, err = svc.GetMenu(context.Background(), toUUID(id), params.WorkspaceID)
	if err != nil || out.Menu != nil {
		t.Fatalf("explicit removal readback=%+v error=%v", out, err)
	}
}
