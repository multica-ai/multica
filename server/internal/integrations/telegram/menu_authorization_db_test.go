package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestMenuAuthorizationUsesCurrentAudienceAndMembershipWithRealQueries(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	f := dbfx.New(testPool, "", "")
	f.UserID = f.User(t, "Bound member", "menu-bound-"+uuid.NewString()+"@example.test")
	f.WorkspaceID = f.Workspace(t, "Menu authorization", "menu-auth-"+uuid.NewString())
	memberID := f.Member(t, f.WorkspaceID, f.UserID, "owner")
	botID := time.Now().UnixNano()
	menu := testMenu()
	menu.Audience.UserIDs = []string{f.UserID}
	cfg, _ := json.Marshal(installConfig{AppID: strconv.FormatInt(botID, 10), Menu: menu})
	instID := f.Insert(t, "channel_installation", dbfx.Cols{"workspace_id": f.WorkspaceID, "agent_id": f.Agent(t, "Menu bot", f.Runtime(t, "Menu runtime")), "channel_type": "telegram", "installer_user_id": f.UserID, "config": cfg})
	f.Insert(t, "channel_user_binding", dbfx.Cols{"workspace_id": f.WorkspaceID, "installation_id": instID, "multica_user_id": f.UserID, "channel_type": "telegram", "channel_user_id": "111"})
	toUUID := func(id string) pgtype.UUID {
		var value pgtype.UUID
		if err := value.Scan(id); err != nil {
			t.Fatal(err)
		}
		return value
	}
	q := db.New(testPool)
	svc, err := NewInstallService(q, testPool, telegramInstallTestBox(t), testLogger())
	if err != nil {
		t.Fatal(err)
	}
	authorize := NewMenuAuthorizer(q, func(context.Context, pgtype.UUID, pgtype.UUID) (bool, error) { return true, nil })
	msg, ok := inboundFromUpdate(Update{Message: &Message{MessageID: 1, From: &User{ID: 111}, Chat: Chat{ID: 111, Type: "private"}, Text: "/tools"}}, botID, "")
	if !ok {
		t.Fatal("private message not parsed")
	}
	if err := authorize(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	menu.Audience.UserIDs = nil
	if _, err := svc.UpdateMenu(context.Background(), toUUID(instID), toUUID(f.WorkspaceID), menu, true); err != nil {
		t.Fatal(err)
	}
	if err := authorize(context.Background(), msg); !errors.Is(err, engine.ErrSenderNotMember) {
		t.Fatalf("removed audience still authorized: %v", err)
	}
	menu.Audience = MenuAudience{Mode: "all_bound"}
	if _, err := svc.UpdateMenu(context.Background(), toUUID(instID), toUUID(f.WorkspaceID), menu, true); err != nil {
		t.Fatal(err)
	}
	if err := authorize(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "DELETE FROM member WHERE id = $1", memberID)
	if err := authorize(context.Background(), msg); !errors.Is(err, engine.ErrSenderNotMember) {
		t.Fatalf("departed member still authorized: %v", err)
	}
	out, err := svc.GetMenu(context.Background(), toUUID(instID), toUUID(f.WorkspaceID))
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range out.Members {
		if member.UserID == f.UserID {
			t.Fatal("binding join returned a departed member")
		}
	}
}
