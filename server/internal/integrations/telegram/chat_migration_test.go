// Canonical layer for a group that becomes a supergroup: Telegram gives it a
// new chat id, and the conversation and its unfinished replies follow.
package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func migrationUpdate(t *testing.T, message string) Update {
	t.Helper()
	var m Message
	if err := json.Unmarshal([]byte(message), &m); err != nil {
		t.Fatal(err)
	}
	return Update{UpdateID: 1, Message: &m}
}

func TestDispatchMovesChatOnMigration(t *testing.T) {
	for name, message := range map[string]string{
		"old chat": `{"message_id":9,"from":{"id":7},"chat":{"id":-42,"type":"group"},"migrate_to_chat_id":-10042}`,
		"new chat": `{"message_id":1,"from":{"id":1087968824,"is_bot":true},"chat":{"id":-10042,"type":"supergroup"},"migrate_from_chat_id":-42}`,
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			c := &telegramChannel{
				botID:    999,
				moveChat: func(_ context.Context, bot, from, to string) error { got = append(got, bot, from, to); return nil },
				handler: func(context.Context, channel.InboundMessage) error {
					t.Error("the service message reached the engine")
					return nil
				},
			}
			if err := c.dispatch(context.Background(), migrationUpdate(t, message)); err != nil {
				t.Fatal(err)
			}
			if len(got) != 3 || got[0] != "999" || got[1] != "-42" || got[2] != "-10042" {
				t.Errorf("moved %v, want bot 999 from -42 to -10042", got)
			}
		})
	}
}

func TestDispatchReportsAFailedMove(t *testing.T) {
	want := errors.New("database is down")
	c := &telegramChannel{botID: 999, moveChat: func(context.Context, string, string, string) error { return want }}
	err := c.dispatch(context.Background(), migrationUpdate(t, `{"chat":{"id":-42,"type":"group"},"migrate_to_chat_id":-10042}`))
	if !errors.Is(err, want) {
		t.Errorf("err = %v, want the failure, so that Telegram delivers the update again", err)
	}
}

// moverFixture is one bot with conversations in several chats, each with a
// reply on its way that quotes message 5 and edits message 6.
type moverFixture struct {
	resolverFixture
	fx      *testutil.Fixture
	runtime string
	agent   string
	q       *db.Queries
}

func newMoverFixture(t *testing.T) moverFixture {
	t.Helper()
	r := newResolverFixture(t)
	fx := testutil.New(testPool, r.wsID, r.member)
	runtime := fx.Runtime(t, "mover")
	return moverFixture{resolverFixture: r, fx: fx, runtime: runtime, agent: fx.Agent(t, "mover", runtime), q: db.New(testPool)}
}

func (f moverFixture) conversation(t *testing.T, chat string) (session, task string) {
	t.Helper()
	config := `{"chat_id":"` + chat + `"}`
	session = f.fx.ChatSession(t, f.agent)
	binding := f.fx.Insert(t, "channel_chat_session_binding", testutil.Cols{
		"chat_session_id": session, "installation_id": f.instID, "channel_type": string(TypeTelegram),
		"channel_chat_id": chat, "chat_type": "group", "config": config,
	})
	task = f.fx.Task(t, f.agent, testutil.Cols{"chat_session_id": session, "runtime_id": f.runtime})
	f.fx.InsertNoID(t, "channel_task_delivery", testutil.Cols{
		"task_id": task, "binding_id": binding, "installation_id": f.instID, "channel_type": string(TypeTelegram),
		"channel_chat_id": chat, "chat_type": "group", "channel_message_id": chat + ":5", "route_revision": 1,
		"config": config,
	}, "task_id = $1", task)
	f.fx.InsertNoID(t, "channel_reply_delivery", testutil.Cols{
		"turn_id": task, "task_id": task, "binding_id": binding, "installation_id": f.instID,
		"channel_type": string(TypeTelegram), "chat_id": chat, "phase": "streaming", "send_state": "known", "message_id": "6",
	}, "turn_id = $1", task)
	return session, task
}

func (f moverFixture) move(t *testing.T, from, to string) {
	t.Helper()
	if err := NewChatMover(f.q)(context.Background(), f.botID, from, to); err != nil {
		t.Fatal(err)
	}
}

func (f moverFixture) wantConversation(t *testing.T, chat, session string) {
	t.Helper()
	binding, err := f.q.GetChannelChatSessionBinding(context.Background(), db.GetChannelChatSessionBindingParams{
		InstallationID: resolverUUID(t, f.instID), ChannelChatID: chat,
	})
	if err != nil {
		t.Fatalf("conversation in chat %s: %v", chat, err)
	}
	if binding.ChatSessionID != resolverUUID(t, session) {
		t.Errorf("chat %s leads to another conversation", chat)
	}
}

func (f moverFixture) wantReply(t *testing.T, task string, chat, quotes, edits int64) {
	t.Helper()
	delivery, err := f.q.GetChannelTaskDelivery(context.Background(), resolverUUID(t, task))
	if err != nil {
		t.Fatal(err)
	}
	row, err := f.q.GetChannelReplyDelivery(context.Background(), resolverUUID(t, task))
	if err != nil {
		t.Fatal(err)
	}
	gotChat, _, gotQuotes := outboundTarget(telegramBindingFromTaskDelivery(delivery))
	gotEdits := (&deliveryLease{row: row}).messageID()
	if gotChat != chat || gotQuotes != quotes || gotEdits != edits {
		t.Errorf("reply goes to chat %d, quotes %d, edits %d; want chat %d, %d, %d", gotChat, gotQuotes, gotEdits, chat, quotes, edits)
	}
}

func TestChatMoverKeepsConversationAndUnfinishedReplies(t *testing.T) {
	f := newMoverFixture(t)
	session, task := f.conversation(t, "-42")
	otherSession, otherTask := f.conversation(t, "-77")

	// Telegram announces the change in both chats.
	f.move(t, "-42", "-10042")
	f.move(t, "-42", "-10042")

	f.wantConversation(t, "-10042", session)
	f.wantReply(t, task, -10042, 0, 0)
	f.wantConversation(t, "-77", otherSession)
	f.wantReply(t, otherTask, -77, 5, 6)
}

func TestChatMoverLeavesTheNewChatsOwnConversation(t *testing.T) {
	f := newMoverFixture(t)
	oldSession, oldTask := f.conversation(t, "-42")
	newSession, newTask := f.conversation(t, "-10042")

	f.move(t, "-42", "-10042")
	f.wantReply(t, oldTask, -10042, 0, 0)
	// The reply is posted in the new chat before the second announcement.
	f.fx.Exec(t, `UPDATE channel_reply_delivery SET send_state = 'known', message_id = '8' WHERE turn_id = $1`, oldTask)
	f.move(t, "-42", "-10042")

	f.wantConversation(t, "-42", oldSession)
	f.wantConversation(t, "-10042", newSession)
	f.wantReply(t, oldTask, -10042, 0, 8)
	f.wantReply(t, newTask, -10042, 5, 6)
}
