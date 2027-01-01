package telegram

// reply_title_db_test.go — what a Chat is named when its first turn is a reply
// that carries no typed text, through the real adapter, Router, Telegram
// binder, media resolver and Postgres.
//
// A private reply quotes the message it answers, so the agent-visible text
// opens with a <quoted_message> block. The title must still come from what the
// sender sent — the file, or the quote when there is nothing else — never from
// the block's markup.

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type titleTestIssues struct{}

func (titleTestIssues) Create(context.Context, service.IssueCreateParams, service.IssueCreateOpts) (service.IssueCreateResult, error) {
	return service.IssueCreateResult{}, nil
}
func (titleTestIssues) PublishAttachmentsChanged(context.Context, db.Issue, pgtype.UUID) {}

type titleTestTasks struct{}

func (titleTestTasks) EnqueueChannelChatTask(context.Context, db.ChatSession, pgtype.UUID, bool, int64, pgtype.UUID, int64, service.ChatTaskEnqueueOptions) (db.AgentTaskQueue, error) {
	return db.AgentTaskQueue{}, nil
}
func (titleTestTasks) PrepareChatTaskEnqueue(context.Context, pgtype.UUID, pgtype.UUID, service.ChatTaskEnqueueOptions) (service.PreparedChatTaskEnqueue, error) {
	return service.PreparedChatTaskEnqueue{}, nil
}
func (titleTestTasks) EnqueuePreparedChannelChatTaskInTx(context.Context, pgx.Tx, db.ChatSession, pgtype.UUID, bool, int64, service.PreparedChatTaskEnqueue) (db.AgentTaskQueue, error) {
	return db.AgentTaskQueue{}, nil
}
func (titleTestTasks) FinalizeChatTaskEnqueue(context.Context, db.AgentTaskQueue) {}
func (titleTestTasks) TaskAwaitsVerification(context.Context, pgtype.UUID) (bool, error) {
	return false, nil
}

func (titleTestTasks) TaskAwaitsRuntime(context.Context, db.AgentTaskQueue) (bool, error) {
	return false, nil
}
func (titleTestTasks) PromoteChannelChatTasksIfMediaReady(context.Context, pgtype.UUID) error {
	return nil
}
func (titleTestTasks) PromoteDeferredChannelIssueTask(context.Context, pgtype.UUID) error { return nil }
func (titleTestTasks) MemberMayInvokeAgent(context.Context, pgtype.UUID, pgtype.UUID) (bool, error) {
	return true, nil
}

type replyTitleWorld struct {
	router *engine.Router
	botID  int64
	wsID   string
	ada    *User
	chat   Chat
	bot    *User
}

func newReplyTitleWorld(t *testing.T) replyTitleWorld {
	t.Helper()
	if testPool == nil {
		t.Skip("no database")
	}
	fx := testutil.New(testPool, "", "")
	unique := time.Now().UnixNano()
	botID := unique % 1_000_000_000_000
	adaID := botID + 1
	user := fx.User(t, "telegram-title", fmt.Sprintf("tg-title-%d@example.test", unique))
	ws := fx.Workspace(t, "telegram-title", fmt.Sprintf("tg-title-%d", unique))
	fx.Member(t, ws, user, "owner")
	fx.UserID, fx.WorkspaceID = user, ws
	runtimeID := fx.Runtime(t, fmt.Sprintf("tg-title-runtime-%d", unique), testutil.Cols{"runtime_mode": "local", "provider": "multica_daemon"})
	agent := fx.Agent(t, fmt.Sprintf("tg-title-agent-%d", unique), runtimeID, testutil.Cols{"runtime_mode": "local"})
	inst := fx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id":      ws,
		"agent_id":          agent,
		"channel_type":      string(TypeTelegram),
		"installer_user_id": user,
		"status":            "active",
		"config": fmt.Sprintf(`{"app_id":%q,"bot_token_encrypted":%q}`,
			strconv.FormatInt(botID, 10), base64.StdEncoding.EncodeToString([]byte("123:secret"))),
	})
	fx.Insert(t, "channel_user_binding", testutil.Cols{
		"workspace_id":    ws,
		"multica_user_id": user,
		"installation_id": inst,
		"channel_type":    string(TypeTelegram),
		"channel_user_id": strconv.FormatInt(adaID, 10),
	})
	// Rows the Router and binder write on their own, removed before the rows
	// they reference.
	fx.Cleanup(t, `DELETE FROM attachment WHERE workspace_id = $1`, ws)
	fx.Cleanup(t, `DELETE FROM channel_media_pending_object WHERE workspace_id = $1`, ws)
	fx.Cleanup(t, `DELETE FROM chat_message WHERE chat_session_id IN (SELECT id FROM chat_session WHERE workspace_id = $1)`, ws)
	fx.Cleanup(t, `DELETE FROM channel_chat_context_generation WHERE chat_session_id IN (SELECT id FROM chat_session WHERE workspace_id = $1)`, ws)
	fx.Cleanup(t, `DELETE FROM channel_chat_session_binding WHERE installation_id = $1`, inst)
	fx.Cleanup(t, testutil.DeleteChatSessionsWhere("workspace_id = $1"), ws)
	fx.Cleanup(t, `DELETE FROM channel_user_binding WHERE installation_id = $1`, inst)
	fx.Cleanup(t, `DELETE FROM channel_inbound_message_dedup WHERE installation_id = $1`, inst)
	fx.Cleanup(t, `DELETE FROM channel_inbound_audit WHERE installation_id = $1`, inst)

	files := &fakeBotFiles{files: map[string]fakeBotFile{"shot": {path: "photos/report.png", data: []byte("\x89PNG\r\n\x1a\n")}}}
	srv := httptest.NewServer(http.HandlerFunc(files.serve))
	t.Cleanup(srv.Close)
	q := db.New(testPool)
	media := NewMediaResolver(nil, newFakeObjectStore(nil), engine.NewDBMediaIntentLedger(q), srv.URL, srv.Client(), testLogger())
	router := engine.NewRouter(titleTestIssues{}, titleTestTasks{}, q, engine.RouterConfig{MediaTimeout: 10 * time.Second, Logger: testLogger()})
	router.Register(TypeTelegram, NewTelegramResolverSet(q, testPool, nil, nil, media))

	return replyTitleWorld{
		router: router,
		botID:  botID,
		wsID:   ws,
		ada:    &User{ID: adaID, FirstName: "Ada"},
		chat:   Chat{ID: adaID, Type: "private"},
		bot:    &User{ID: botID, IsBot: true, FirstName: "Team Bot"},
	}
}

func (w replyTitleWorld) handle(t *testing.T, m *Message) {
	t.Helper()
	m.From, m.Chat = w.ada, w.chat
	msg, ok := inboundFromUpdate(Update{UpdateID: int64(m.MessageID), Message: m}, w.botID, "my_bot")
	if !ok {
		t.Fatalf("message %d was dropped", m.MessageID)
	}
	if err := w.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("handle %d: %v", m.MessageID, err)
	}
}

func (w replyTitleWorld) botText(id int64) *Message {
	return &Message{MessageID: id, From: w.bot, Chat: w.chat, Text: "First do A. Then do B."}
}

func (w replyTitleWorld) title(t *testing.T) string {
	t.Helper()
	var title string
	if err := testPool.QueryRow(t.Context(),
		`SELECT title FROM chat_session WHERE workspace_id = $1 ORDER BY created_at DESC LIMIT 1`, w.wsID).Scan(&title); err != nil {
		t.Fatalf("load chat title: %v", err)
	}
	return title
}

// waitForAttachment waits for the file to be bound to its message. The bind
// runs after Handle returns and initializes the file title in the same
// transaction, so the title is final once the attachment is visible. go test
// -timeout bounds a hang rather than a wall-clock deadline here.
func (w replyTitleWorld) waitForAttachment(t *testing.T) {
	t.Helper()
	for {
		var n int
		if err := testPool.QueryRow(t.Context(),
			`SELECT count(*) FROM attachment WHERE workspace_id = $1 AND chat_message_id IS NOT NULL`, w.wsID).Scan(&n); err != nil {
			t.Fatalf("count attachments: %v", err)
		}
		if n > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A bare /new in reply to the bot names the new Chat after the replied-to
// message.
func TestBareNewReplyNamesTheChatAfterTheQuote(t *testing.T) {
	w := newReplyTitleWorld(t)
	w.handle(t, &Message{MessageID: 10, Text: "/new", ReplyToMessage: w.botText(3)})
	if got := w.title(t); got != "First do A. Then do B." {
		t.Fatalf("chat title = %q, want the replied-to message", got)
	}
}

// After a bare /new, a captionless photo sent in reply to the bot's text names
// the Chat after the file, the way the same photo does without the reply.
func TestCaptionlessPhotoReplyNamesTheChatAfterTheFile(t *testing.T) {
	w := newReplyTitleWorld(t)
	w.handle(t, &Message{MessageID: 10, Text: "/new"})
	w.handle(t, &Message{
		MessageID: 11, ReplyToMessage: w.botText(3),
		Photo: []PhotoSize{{FileID: "shot", FileUniqueID: "u-shot"}},
	})
	w.waitForAttachment(t)
	if got := w.title(t); got != "report.png" {
		t.Fatalf("chat title = %q, want the file name", got)
	}
}

// A sender name containing ">" does not end the quote's tag early.
func TestBareNewReplyToABotNamedWithAngleBracket(t *testing.T) {
	w := newReplyTitleWorld(t)
	w.bot.FirstName = "Dev > Ops"
	w.handle(t, &Message{MessageID: 10, Text: "/new", ReplyToMessage: w.botText(3)})
	if got := w.title(t); got != "First do A. Then do B." {
		t.Fatalf("chat title = %q, want the replied-to message", got)
	}
}
