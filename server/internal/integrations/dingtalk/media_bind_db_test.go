package dingtalk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// A callback's attachment ends up linked to the chat message the callback
// became, with its original name, and the stored body links to it in place of
// the marker. This runs the same resolve and bind calls the Router makes.
func TestMediaBindDB_AttachmentReachesChatMessage(t *testing.T) {
	richText := textCallback(convTypeP2P, false)
	richText.Msgtype = "richText"
	richText.Content = json.RawMessage(`{"richText":[
		{"text":"look"},
		{"pictureDownloadCode":"pdl-1"},
		{"type":"picture","downloadCode":"dl-1"}
	]}`)
	for _, tc := range []struct {
		name     string
		callback *botCallbackData
		code     string
		file     []byte
		filename string // "" skips the filename check
		// body is the stored message; %s is the attachment id.
		body string
	}{
		{"file callback", loadCapture(t, "022-095821-file"), "<downloadCode-13>", zipBytes,
			"report.docx", "[report.docx](/api/attachments/%s/download)"},
		{"rich text with an unavailable picture", richText, "dl-1", pngBytes,
			"", "look\n[Image unavailable]\n![](/api/attachments/%s/download)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := dingtalkInstallTestDB(t)
			// The router always gives media resolution a deadline, so keep one,
			// but far beyond what the work needs: a stalled CI runner must make
			// this slower rather than fail it.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			fx := dbfx.New(pool, "", "")
			suffix := util.UUIDToString(dbid.NewV7())
			fx.UserID = fx.User(t, "Sender", "dingtalk-bind-"+suffix+"@multica.test")
			fx.WorkspaceID = fx.Workspace(t, "DingTalk media bind", "dingtalk-bind-"+suffix)
			fx.Member(t, fx.WorkspaceID, fx.UserID, "owner")
			agentID := fx.Agent(t, "Agent", fx.Runtime(t, "Runtime"))
			appID := "bind-" + suffix
			config, err := json.Marshal(installConfig{AppID: appID, RobotCode: "robot",
				AppSecretEncrypted: base64.StdEncoding.EncodeToString([]byte("secret"))})
			if err != nil {
				t.Fatal(err)
			}
			installationID := fx.Insert(t, "channel_installation", dbfx.Cols{"workspace_id": fx.WorkspaceID, "agent_id": agentID,
				"channel_type": "dingtalk", "config": string(config), "installer_user_id": fx.UserID, "status": "active"})
			fx.Cleanup(t, "DELETE FROM dingtalk_bot_identity WHERE installation_id = $1", installationID)
			fx.Cleanup(t, "DELETE FROM dingtalk_group_presence WHERE installation_id = $1", installationID)
			fx.Cleanup(t, "DELETE FROM channel_media_pending_object WHERE workspace_id = $1", fx.WorkspaceID)
			q := db.New(pool)
			set := NewDingTalkResolverSet(q, pool, nil, nil, nil, nil)

			env := newMediaTestEnvWith(t, map[string]mediaTestFile{tc.code: {body: tc.file}})
			// The bind attaches only refs whose intent row it can claim.
			env.resolver.ledger = engine.NewDBMediaIntentLedger(q)

			msg, ok := inboundFromCallback(tc.callback, appID)
			if !ok {
				t.Fatal("callback rejected")
			}
			inst, err := set.Installation.ResolveInstallation(ctx, msg)
			if err != nil {
				t.Fatal(err)
			}
			userID := util.MustParseUUID(fx.UserID)
			sid, err := set.Session.EnsureSession(ctx, engine.EnsureSessionParams{Installation: inst, Sender: userID, Message: msg})
			if err != nil {
				t.Fatal(err)
			}
			for _, table := range []string{"chat_session", "channel_chat_session_binding", "channel_chat_context_generation", "chat_message", "agent_task_queue", "attachment"} {
				key := "chat_session_id"
				if table == "chat_session" {
					key = "id"
				}
				fx.Cleanup(t, "DELETE FROM "+table+" WHERE "+key+" = $1", sid)
			}
			appended, err := set.Session.AppendMessage(ctx, engine.AppendParams{SessionID: sid, Sender: userID,
				InstallationID: inst.ID, Message: msg, MediaPendingSeconds: 60})
			if err != nil {
				t.Fatal(err)
			}
			resolved := env.resolver.ResolveMedia(ctx, inst, engine.ResolvedIdentity{UserID: userID}, sid, appended.MessageID, msg)
			if _, err := set.Session.BindMedia(ctx, engine.BindMediaParams{MessageID: appended.MessageID, SessionID: sid,
				WorkspaceID: inst.WorkspaceID, Sender: userID, Body: resolved.Text, MediaRefs: resolved.MediaRefs,
				PersistBody: resolved.Text != msg.Text}); err != nil {
				t.Fatal(err)
			}

			var count int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM attachment WHERE chat_message_id = $1", appended.MessageID).Scan(&count); err != nil || count != 1 {
				t.Fatalf("attachments linked to the message = %d, err=%v; want 1", count, err)
			}
			var id, filename, content string
			if err := pool.QueryRow(ctx, "SELECT id::text, filename FROM attachment WHERE chat_message_id = $1", appended.MessageID).Scan(&id, &filename); err != nil {
				t.Fatal(err)
			}
			if tc.filename != "" && filename != tc.filename {
				t.Fatalf("attachment filename = %q, want %q", filename, tc.filename)
			}
			if err := pool.QueryRow(ctx, "SELECT content FROM chat_message WHERE id = $1", appended.MessageID).Scan(&content); err != nil {
				t.Fatal(err)
			}
			if want := fmt.Sprintf(tc.body, id); content != want {
				t.Fatalf("stored body = %q, want %q", content, want)
			}
		})
	}
}
