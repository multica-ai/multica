package telegram

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Connecting a different bot to an agent keeps the installation row. The new
// bot numbers its private messages from 1 again, so the old bot's processed
// messages must not make the new bot's look like duplicates.
func TestRegisterADifferentBotForgetsProcessedMessages(t *testing.T) {
	for _, tc := range []struct {
		name          string
		swap          bool
		wantDuplicate bool
	}{
		{name: "different bot", swap: true},
		{name: "same bot, new token", wantDuplicate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newMoverFixture(t)
			r.fx.Exec(t, `UPDATE channel_installation SET agent_id = $1 WHERE id = $2`, r.agent, r.instID)
			ctx := context.Background()
			inst := resolverUUID(t, r.instID)
			r.bind(t, r.instID, r.member, "42")
			// A reply is still streaming into the old bot's message 6.
			_, task := r.conversation(t, "42")
			// Another agent's bot has processed a message with the same key.
			other := newResolverFixture(t)
			for _, f := range []resolverFixture{r.resolverFixture, other} {
				id := resolverUUID(t, f.instID)
				claim, err := f.set.Dedup.Claim(ctx, id, "42:1")
				if err != nil {
					t.Fatalf("claim: %v", err)
				}
				if err := f.set.Dedup.Mark(ctx, id, "42:1", claim); err != nil {
					t.Fatalf("mark: %v", err)
				}
			}

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.HasSuffix(req.URL.Path, "/getMe") {
					_, _ = w.Write([]byte(`{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"Multica","username":"multica_test_bot"}}`))
					return
				}
				_, _ = w.Write([]byte(`{"ok":true,"result":{"url":""}}`))
			}))
			defer srv.Close()
			svc, err := NewInstallService(db.New(testPool), testPool, telegramInstallTestBox(t), testLogger())
			if err != nil {
				t.Fatal(err)
			}
			svc.apiBase, svc.httpClient = srv.URL, srv.Client()

			botID := r.botID
			if tc.swap {
				botID += "7"
			}
			resolved := r.installation(t)
			row, err := svc.Register(ctx, RegisterParams{
				WorkspaceID: resolved.WorkspaceID, AgentID: resolved.AgentID,
				InitiatorID: resolverUUID(t, r.member), BotToken: fmt.Sprintf("%s:secret", botID),
			})
			if err != nil {
				t.Fatalf("register: %v", err)
			}
			if row.ID != inst {
				t.Fatalf("installation id = %v, want the existing %v", row.ID, inst)
			}

			_, err = r.set.Dedup.Claim(ctx, inst, "42:1")
			if got := errors.Is(err, engine.ErrDuplicate); got != tc.wantDuplicate || (err != nil && !got) {
				t.Errorf("claim of message 42:1 after register = %v, want duplicate = %v", err, tc.wantDuplicate)
			}
			if _, err := other.set.Dedup.Claim(ctx, resolverUUID(t, other.instID), "42:1"); !errors.Is(err, engine.ErrDuplicate) {
				t.Errorf("another agent's bot: claim = %v, want ErrDuplicate", err)
			}
			_, err = r.q.GetChannelTaskDelivery(ctx, resolverUUID(t, task))
			if gone := errors.Is(err, pgx.ErrNoRows); gone != tc.swap || (err != nil && !gone) {
				t.Errorf("task delivery after register: err = %v, want removed = %v", err, tc.swap)
			}
			reply, err := r.q.GetChannelReplyDelivery(ctx, resolverUUID(t, task))
			if err != nil {
				t.Fatalf("reply delivery after register: %v", err)
			}
			wantPhase, wantReason := "streaming", ""
			if tc.swap {
				wantPhase, wantReason = deliveryPhaseSettled, "bot_swapped"
			}
			if reply.Phase != wantPhase || reply.SettledReason != wantReason {
				t.Errorf("reply delivery after register: phase %q reason %q, want %q %q", reply.Phase, reply.SettledReason, wantPhase, wantReason)
			}
			// Telegram user ids are the same for every bot, so the link stays.
			if _, err := r.set.Identity.ResolveSender(ctx, resolved, r.message(t, botID, "42", "42:2")); err != nil {
				t.Errorf("linked member after register: %v", err)
			}
		})
	}
}

// Telegram numbers the topics of a private chat per bot, so the previous bot's
// topic 11 and the new bot's topic 11 are different conversations. The private
// chat itself has the same id for every bot and continues.
func TestRegisterADifferentBotStartsItsOwnPrivateTopics(t *testing.T) {
	for _, tc := range []struct {
		name string
		swap bool
	}{
		{name: "different bot", swap: true},
		{name: "same bot, new token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newMoverFixture(t)
			r.fx.Exec(t, `UPDATE channel_installation SET agent_id = $1 WHERE id = $2`, r.agent, r.instID)
			r.fx.Cleanup(t, `DELETE FROM chat_session WHERE agent_id = $1`, r.agent)
			r.fx.Cleanup(t, `DELETE FROM channel_chat_context_generation WHERE chat_session_id IN (SELECT id FROM chat_session WHERE agent_id = $1)`, r.agent)
			r.fx.Cleanup(t, `DELETE FROM channel_chat_session_binding WHERE installation_id = $1`, r.instID)
			ctx := context.Background()
			session := func(botID string, thread int64) pgtype.UUID {
				t.Helper()
				id, err := strconv.ParseInt(botID, 10, 64)
				if err != nil {
					t.Fatal(err)
				}
				msg, ok := inboundFromUpdate(Update{UpdateID: 1, Message: &Message{
					MessageID: 30, From: &User{ID: 42, FirstName: "Grace"}, Chat: Chat{ID: 42, Type: "private"},
					Text: "where were we?", MessageThreadID: thread, IsTopicMessage: thread != 0,
				}}, id, "multica_test_bot")
				if !ok {
					t.Fatal("message was dropped")
				}
				inst, err := r.set.Installation.ResolveInstallation(ctx, msg)
				if err != nil {
					t.Fatalf("resolve installation: %v", err)
				}
				got, err := r.set.Session.EnsureSession(ctx, engine.EnsureSessionParams{
					Installation: inst, Sender: resolverUUID(t, r.member), Message: msg,
				})
				if err != nil {
					t.Fatalf("ensure session: %v", err)
				}
				return got
			}
			topic, chat := session(r.botID, 11), session(r.botID, 0)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.HasSuffix(req.URL.Path, "/getMe") {
					_, _ = w.Write([]byte(`{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"Multica","username":"multica_test_bot"}}`))
					return
				}
				_, _ = w.Write([]byte(`{"ok":true,"result":{"url":""}}`))
			}))
			defer srv.Close()
			svc, err := NewInstallService(db.New(testPool), testPool, telegramInstallTestBox(t), testLogger())
			if err != nil {
				t.Fatal(err)
			}
			svc.apiBase, svc.httpClient = srv.URL, srv.Client()
			botID := r.botID
			if tc.swap {
				// Still an int64, unlike the fixture's id with a digit appended.
				botID = "7" + botID[1:]
			}
			if _, err := svc.Register(ctx, RegisterParams{
				WorkspaceID: resolverUUID(t, r.wsID), AgentID: resolverUUID(t, r.agent),
				InitiatorID: resolverUUID(t, r.member), BotToken: botID + ":new-secret",
			}); err != nil {
				t.Fatalf("register: %v", err)
			}

			if same := session(botID, 11) == topic; same == tc.swap {
				t.Errorf("topic 11 continues the earlier chat = %v, want %v", same, !tc.swap)
			}
			if session(botID, 0) != chat {
				t.Error("the private chat outside topics no longer continues its chat")
			}
		})
	}
}
