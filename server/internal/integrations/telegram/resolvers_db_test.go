package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// These tests run the inbound resolvers against the real channel_* queries:
// they decide which installation a bot update belongs to, which Multica user
// sent it, and whether it was already processed.

type resolverFixture struct {
	fx       *testutil.Fixture
	set      engine.ResolverSet
	botID    string
	wsID     string
	instID   string
	member   string
	memberID string // member row id, for removing the user from the workspace
}

func newResolverFixture(t *testing.T) resolverFixture {
	t.Helper()
	if testPool == nil {
		t.Skip("no database")
	}
	fx := testutil.New(testPool, "", "")
	unique := time.Now().UnixNano()
	botID := fmt.Sprintf("%d", unique)
	user := fx.User(t, "telegram-sender", fmt.Sprintf("tg-sender-%d@example.test", unique))
	ws := fx.Workspace(t, "telegram-resolvers", fmt.Sprintf("tg-resolvers-%d", unique))
	memberID := fx.Member(t, ws, user, "member")
	inst := fx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id":      ws,
		"agent_id":          testutil.Raw("gen_random_uuid()"),
		"channel_type":      string(TypeTelegram),
		"installer_user_id": user,
		"config":            fmt.Sprintf(`{"app_id":%q}`, botID),
	})
	fx.Cleanup(t, `DELETE FROM channel_user_binding WHERE installation_id = $1`, inst)
	fx.Cleanup(t, `DELETE FROM channel_inbound_message_dedup WHERE installation_id = $1`, inst)
	fx.Cleanup(t, `DELETE FROM channel_inbound_audit WHERE installation_id = $1`, inst)
	return resolverFixture{
		fx:       fx,
		set:      NewTelegramResolverSet(db.New(testPool), testPool, nil, nil, nil),
		botID:    botID,
		wsID:     ws,
		instID:   inst,
		member:   user,
		memberID: memberID,
	}
}

func resolverUUID(t *testing.T, s string) pgtype.UUID {
	t.Helper()
	var u pgtype.UUID
	if err := u.Scan(s); err != nil {
		t.Fatalf("uuid %q: %v", s, err)
	}
	return u
}

func (r resolverFixture) message(t *testing.T, botID, senderID, messageID string) channel.InboundMessage {
	t.Helper()
	raw, err := json.Marshal(telegramRawEvent{BotID: botID, EventType: "message"})
	if err != nil {
		t.Fatal(err)
	}
	return channel.InboundMessage{
		EventID:   "upd-" + messageID,
		MessageID: messageID,
		Source:    channel.Source{ChatID: "-100" + senderID, SenderID: senderID},
		Raw:       raw,
	}
}

func (r resolverFixture) bind(t *testing.T, instID, userID, telegramUserID string) {
	t.Helper()
	r.fx.Insert(t, "channel_user_binding", testutil.Cols{
		"workspace_id":    r.wsID,
		"multica_user_id": userID,
		"installation_id": instID,
		"channel_type":    string(TypeTelegram),
		"channel_user_id": telegramUserID,
	})
}

func (r resolverFixture) installation(t *testing.T) engine.ResolvedInstallation {
	t.Helper()
	inst, err := r.set.Installation.ResolveInstallation(context.Background(), r.message(t, r.botID, "1", "1"))
	if err != nil {
		t.Fatalf("resolve installation: %v", err)
	}
	return inst
}

func TestTelegramResolveInstallationRoutesByBotID(t *testing.T) {
	r := newResolverFixture(t)
	ctx := context.Background()

	inst := r.installation(t)
	if inst.ID != resolverUUID(t, r.instID) || inst.WorkspaceID != resolverUUID(t, r.wsID) || !inst.Active {
		t.Fatalf("resolved = %+v", inst)
	}

	if _, err := r.set.Installation.ResolveInstallation(ctx, r.message(t, r.botID+"9", "1", "2")); !errors.Is(err, engine.ErrInstallationNotFound) {
		t.Fatalf("unknown bot err = %v, want ErrInstallationNotFound", err)
	}

	empty := r.message(t, r.botID, "1", "3")
	empty.Raw = nil
	if _, err := r.set.Installation.ResolveInstallation(ctx, empty); err == nil || errors.Is(err, engine.ErrInstallationNotFound) {
		t.Fatalf("empty raw err = %v, want a decode error", err)
	}

	r.fx.Exec(t, `UPDATE channel_installation SET status = 'revoked' WHERE id = $1`, r.instID)
	if inst := r.installation(t); inst.Active {
		t.Fatal("revoked installation resolved as active")
	}
}

func TestTelegramResolveSenderRequiresBindingAndMembership(t *testing.T) {
	r := newResolverFixture(t)
	ctx := context.Background()
	inst := r.installation(t)
	r.bind(t, r.instID, r.member, "2001")

	got, err := r.set.Identity.ResolveSender(ctx, inst, r.message(t, r.botID, "2001", "1"))
	if err != nil || got.UserID != resolverUUID(t, r.member) {
		t.Fatalf("bound member = %+v, %v", got, err)
	}

	if _, err := r.set.Identity.ResolveSender(ctx, inst, r.message(t, r.botID, "2002", "2")); !errors.Is(err, engine.ErrSenderUnbound) {
		t.Fatalf("unbound sender err = %v, want ErrSenderUnbound", err)
	}

	// A binding made through another bot does not carry over.
	other := r.fx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id":      r.wsID,
		"agent_id":          testutil.Raw("gen_random_uuid()"),
		"channel_type":      string(TypeTelegram),
		"installer_user_id": r.member,
		"config":            fmt.Sprintf(`{"app_id":"%s-other"}`, r.botID),
	})
	r.fx.Cleanup(t, `DELETE FROM channel_user_binding WHERE installation_id = $1`, other)
	r.bind(t, other, r.member, "2003")
	if _, err := r.set.Identity.ResolveSender(ctx, inst, r.message(t, r.botID, "2003", "3")); !errors.Is(err, engine.ErrSenderUnbound) {
		t.Fatalf("other installation's binding err = %v, want ErrSenderUnbound", err)
	}

	// The binding outlives membership (no foreign key), so a user who left the
	// workspace must be refused even though their binding row is still there.
	r.fx.Exec(t, `DELETE FROM member WHERE id = $1`, r.memberID)
	if _, err := r.set.Identity.ResolveSender(ctx, inst, r.message(t, r.botID, "2001", "4")); !errors.Is(err, engine.ErrSenderNotMember) {
		t.Fatalf("removed member err = %v, want ErrSenderNotMember", err)
	}
}

func TestTelegramDedupClaimsEachMessageOnce(t *testing.T) {
	r := newResolverFixture(t)
	ctx := context.Background()
	inst := resolverUUID(t, r.instID)

	first, err := r.set.Dedup.Claim(ctx, inst, "m1")
	if err != nil || !first.Valid {
		t.Fatalf("first claim = %v, %v", first, err)
	}
	if _, err := r.set.Dedup.Claim(ctx, inst, "m1"); !errors.Is(err, engine.ErrDuplicate) {
		t.Fatalf("in-flight claim err = %v, want ErrDuplicate", err)
	}

	// Releasing lets a retry take the message again, under a new token.
	if err := r.set.Dedup.Release(ctx, inst, "m1", first); err != nil {
		t.Fatalf("release: %v", err)
	}
	second, err := r.set.Dedup.Claim(ctx, inst, "m1")
	if err != nil || second == first {
		t.Fatalf("reclaim = %v, %v", second, err)
	}

	// The released token no longer owns the claim.
	if err := r.set.Dedup.Mark(ctx, inst, "m1", first); err != nil {
		t.Fatalf("stale mark: %v", err)
	}
	if n := r.fx.Count(t, `SELECT count(*) FROM channel_inbound_message_dedup WHERE installation_id = $1 AND message_id = 'm1' AND processed_at IS NOT NULL`, r.instID); n != 0 {
		t.Fatal("a stale token marked the message processed")
	}

	if err := r.set.Dedup.Mark(ctx, inst, "m1", second); err != nil {
		t.Fatalf("mark: %v", err)
	}
	if err := r.set.Dedup.Release(ctx, inst, "m1", second); err != nil {
		t.Fatalf("release after mark: %v", err)
	}
	if _, err := r.set.Dedup.Claim(ctx, inst, "m1"); !errors.Is(err, engine.ErrDuplicate) {
		t.Fatalf("processed claim err = %v, want ErrDuplicate", err)
	}

	// Another message on the same installation is independent.
	if _, err := r.set.Dedup.Claim(ctx, inst, "m2"); err != nil {
		t.Fatalf("other message claim: %v", err)
	}
}

func TestTelegramRecordDropAuditsWithoutBody(t *testing.T) {
	r := newResolverFixture(t)
	msg := r.message(t, r.botID, "3001", "41")
	msg.Text = "secret text"
	if err := r.set.Audit.RecordDrop(context.Background(), resolverUUID(t, r.instID), msg, engine.DropReasonUnboundUser); err != nil {
		t.Fatalf("record drop: %v", err)
	}
	var chatID, eventType, reason, messageID string
	r.fx.QueryRow(t, `SELECT channel_chat_id, event_type, drop_reason, channel_message_id FROM channel_inbound_audit WHERE installation_id = $1`, r.instID).
		Scan(&chatID, &eventType, &reason, &messageID)
	if chatID != "-1003001" || eventType != "message" || reason != string(engine.DropReasonUnboundUser) || messageID != "41" {
		t.Fatalf("audit row = %q %q %q %q", chatID, eventType, reason, messageID)
	}
}
