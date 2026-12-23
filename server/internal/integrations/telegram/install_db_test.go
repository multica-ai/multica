package telegram

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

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
