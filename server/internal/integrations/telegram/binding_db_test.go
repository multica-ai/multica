package telegram

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type bindingFixture struct {
	fx             *testutil.Fixture
	svc            *BindingTokenService
	workspaceID    pgtype.UUID
	installationID pgtype.UUID
	member         pgtype.UUID
	outsider       pgtype.UUID
}

func newBindingFixture(t *testing.T) bindingFixture {
	t.Helper()
	if testPool == nil {
		t.Skip("no database")
	}
	fx := testutil.New(testPool, "", "")
	unique := time.Now().UnixNano()
	member := fx.User(t, "telegram-binder", fmt.Sprintf("binder-%d@example.test", unique))
	outsider := fx.User(t, "telegram-outsider", fmt.Sprintf("outsider-%d@example.test", unique))
	ws := fx.Workspace(t, "telegram-binding", fmt.Sprintf("tg-binding-%d", unique))
	fx.Member(t, ws, member, "member")
	inst := fx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id":      ws,
		"agent_id":          testutil.Raw("gen_random_uuid()"),
		"channel_type":      string(TypeTelegram),
		"installer_user_id": member,
	})
	fx.Cleanup(t, `DELETE FROM channel_user_binding WHERE installation_id = $1`, inst)
	fx.Cleanup(t, `DELETE FROM channel_binding_token WHERE installation_id = $1`, inst)
	return bindingFixture{
		fx:             fx,
		svc:            NewBindingTokenService(db.New(testPool), testPool),
		workspaceID:    mustUUID(t, ws),
		installationID: mustUUID(t, inst),
		member:         mustUUID(t, member),
		outsider:       mustUUID(t, outsider),
	}
}

func mustUUID(t *testing.T, s string) pgtype.UUID {
	t.Helper()
	var u pgtype.UUID
	if err := u.Scan(s); err != nil {
		t.Fatalf("uuid %q: %v", s, err)
	}
	return u
}

func (b bindingFixture) mint(t *testing.T, telegramUserID string) string {
	t.Helper()
	tok, err := b.svc.Mint(context.Background(), b.workspaceID, b.installationID, telegramUserID, "Test User")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	return tok.Raw
}

func (b bindingFixture) consumed(t *testing.T, raw string) bool {
	t.Helper()
	return b.fx.Count(t, `SELECT count(*) FROM channel_binding_token WHERE token_hash = $1 AND consumed_at IS NOT NULL`, hashBindingToken(raw)) == 1
}

func (b bindingFixture) boundTo(t *testing.T, telegramUserID string) string {
	t.Helper()
	var owner string
	b.fx.QueryRow(t, `SELECT COALESCE((SELECT multica_user_id::text FROM channel_user_binding WHERE installation_id = $1 AND channel_user_id = $2), '')`, b.installationID, telegramUserID).Scan(&owner)
	return owner
}

func TestRedeemAndBindBindsMemberOnce(t *testing.T) {
	b := newBindingFixture(t)
	raw := b.mint(t, "1001")
	got, err := b.svc.RedeemAndBind(context.Background(), raw, b.member)
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}
	if got.TelegramUserID != "1001" || got.WorkspaceID != b.workspaceID || got.InstallationID != b.installationID {
		t.Fatalf("redeemed = %+v", got)
	}
	if owner := b.boundTo(t, "1001"); owner != uuidString(b.member) {
		t.Fatalf("binding owner = %q", owner)
	}
	if _, err := b.svc.RedeemAndBind(context.Background(), raw, b.member); !errors.Is(err, ErrBindingTokenInvalid) {
		t.Fatalf("replay err = %v", err)
	}
}

func TestRedeemAndBindRejectsNonMemberWithoutBurningToken(t *testing.T) {
	b := newBindingFixture(t)
	raw := b.mint(t, "1002")
	if _, err := b.svc.RedeemAndBind(context.Background(), raw, b.outsider); !errors.Is(err, ErrBindingNotWorkspaceMember) {
		t.Fatalf("outsider err = %v", err)
	}
	if b.consumed(t, raw) || b.boundTo(t, "1002") != "" {
		t.Fatal("non-member attempt consumed the token or wrote a binding")
	}
	if _, err := b.svc.RedeemAndBind(context.Background(), raw, b.member); err != nil {
		t.Fatalf("member redeem after refusal: %v", err)
	}
}

func TestRedeemAndBindCannotTakeAnotherUsersTelegramID(t *testing.T) {
	b := newBindingFixture(t)
	if _, err := b.svc.RedeemAndBind(context.Background(), b.mint(t, "1003"), b.member); err != nil {
		t.Fatalf("first bind: %v", err)
	}
	other := b.fx.User(t, "telegram-second", fmt.Sprintf("second-%d@example.test", time.Now().UnixNano()))
	b.fx.Member(t, uuidString(b.workspaceID), other, "member")
	raw := b.mint(t, "1003")
	if _, err := b.svc.RedeemAndBind(context.Background(), raw, mustUUID(t, other)); !errors.Is(err, ErrBindingAlreadyAssigned) {
		t.Fatalf("second user err = %v", err)
	}
	if b.consumed(t, raw) {
		t.Fatal("refused takeover consumed the token")
	}
	if owner := b.boundTo(t, "1003"); owner != uuidString(b.member) {
		t.Fatalf("binding moved to %q", owner)
	}
	// The original owner re-redeeming is idempotent.
	if _, err := b.svc.RedeemAndBind(context.Background(), raw, b.member); err != nil {
		t.Fatalf("owner re-redeem: %v", err)
	}
}

func TestRedeemAndBindRejectsExpiredAndForeignChannelTokens(t *testing.T) {
	b := newBindingFixture(t)
	insert := func(raw, channelType string, created, expires string) {
		b.fx.InsertNoID(t, "channel_binding_token", testutil.Cols{
			"token_hash":      hashBindingToken(raw),
			"workspace_id":    uuidString(b.workspaceID),
			"installation_id": uuidString(b.installationID),
			"channel_type":    channelType,
			"channel_user_id": "1004",
			"created_at":      testutil.Raw(created),
			"expires_at":      testutil.Raw(expires),
		}, "token_hash = $1", hashBindingToken(raw))
	}
	insert("expired-token", string(TypeTelegram), "now() - interval '20 minutes'", "now() - interval '5 minutes'")
	insert("slack-token", "slack", "now()", "now() + interval '10 minutes'")
	for _, raw := range []string{"expired-token", "slack-token"} {
		if _, err := b.svc.RedeemAndBind(context.Background(), raw, b.member); !errors.Is(err, ErrBindingTokenInvalid) {
			t.Fatalf("%s err = %v", raw, err)
		}
	}
	if b.consumed(t, "slack-token") || b.boundTo(t, "1004") != "" {
		t.Fatal("foreign-channel token was consumed or bound")
	}
}

func TestRedeemAndBindConcurrentRedeemsHaveOneWinner(t *testing.T) {
	b := newBindingFixture(t)
	raw := b.mint(t, "1005")
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = b.svc.RedeemAndBind(context.Background(), raw, b.member)
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrBindingTokenInvalid):
			t.Fatalf("unexpected err: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("winners = %d, want 1", ok)
	}
}

func uuidString(u pgtype.UUID) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", u.Bytes[0:4], u.Bytes[4:6], u.Bytes[6:8], u.Bytes[8:10], u.Bytes[10:16])
}
