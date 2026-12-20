package lark

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

// fakeIdentityStore is the identity resolver's store seam: binding lookup,
// membership re-check, and the accepted-inbound audit.
type fakeIdentityStore struct {
	binding    UserBinding
	bindingErr error
	member     bool
	memberErr  error
	accepted   []RecordInboundAcceptedParams
	acceptErr  error
}

func (f *fakeIdentityStore) GetLarkUserBindingByOpenID(context.Context, GetUserBindingByOpenIDParams) (UserBinding, error) {
	if f.bindingErr != nil {
		return UserBinding{}, f.bindingErr
	}
	return f.binding, nil
}

func (f *fakeIdentityStore) IsWorkspaceMember(context.Context, pgtype.UUID, pgtype.UUID) (bool, error) {
	return f.member, f.memberErr
}

func (f *fakeIdentityStore) RecordLarkInboundAccepted(_ context.Context, arg RecordInboundAcceptedParams) error {
	f.accepted = append(f.accepted, arg)
	return f.acceptErr
}

func openAccessMessage(t *testing.T, chatType channel.ChatType) channel.InboundMessage {
	t.Helper()
	raw, err := json.Marshal(InboundMessage{EventType: "im.message.receive_v1"})
	if err != nil {
		t.Fatalf("marshal raw: %v", err)
	}
	return channel.InboundMessage{
		EventID:   "evt-1",
		MessageID: "om-1",
		Type:      channel.MsgTypeText,
		Text:      "hello",
		Raw:       raw,
		Source: channel.Source{
			ChannelType: channel.TypeFeishu,
			ChatID:      "oc_group",
			ChatType:    chatType,
			SenderID:    "ou_stranger",
		},
	}
}

func openAccessInstallation(enabled bool) engine.ResolvedInstallation {
	return engine.ResolvedInstallation{
		ID:              binderUUID(1),
		WorkspaceID:     binderUUID(2),
		AgentID:         binderUUID(3),
		InstallerUserID: binderUUID(9),
		Active:          true,
		Platform:        Installation{GroupOpenAccessEnabled: enabled},
	}
}

// TestFeishuResolveSender_GroupOpenAccess pins who the switch admits and who it
// does not. Off, the two refusals keep their product verdicts. On, a group
// chat sender the binding / membership checks refused acts as the installer
// and is flagged; a bound member keeps their own identity, and a private chat
// keeps the refusal it had.
func TestFeishuResolveSender_GroupOpenAccess(t *testing.T) {
	var (
		installer = binderUUID(9)
		memberID  = binderUUID(7)
	)
	cases := []struct {
		name           string
		openAccess     bool
		chatType       channel.ChatType
		bindingErr     error
		member         bool
		wantErr        error
		wantUser       pgtype.UUID
		wantOpenAccess bool
		wantAudit      int
	}{
		{"off: unbound group sender", false, channel.ChatTypeGroup, pgx.ErrNoRows, false, engine.ErrSenderUnbound, pgtype.UUID{}, false, 0},
		{"off: bound non-member group sender", false, channel.ChatTypeGroup, nil, false, engine.ErrSenderNotMember, pgtype.UUID{}, false, 0},
		{"off: bound member", false, channel.ChatTypeGroup, nil, true, nil, memberID, false, 0},
		{"on: unbound group sender", true, channel.ChatTypeGroup, pgx.ErrNoRows, false, nil, installer, true, 1},
		{"on: bound non-member group sender", true, channel.ChatTypeGroup, nil, false, nil, installer, true, 1},
		{"on: bound member", true, channel.ChatTypeGroup, nil, true, nil, memberID, false, 0},
		{"on: unbound private sender", true, channel.ChatTypeP2P, pgx.ErrNoRows, false, engine.ErrSenderUnbound, pgtype.UUID{}, false, 0},
		{"on: bound non-member private sender", true, channel.ChatTypeP2P, nil, false, engine.ErrSenderNotMember, pgtype.UUID{}, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeIdentityStore{
				binding:    UserBinding{MulticaUserID: memberID},
				bindingErr: tc.bindingErr,
				member:     tc.member,
			}
			r := &feishuIdentityResolver{store: store}
			got, err := r.ResolveSender(context.Background(), openAccessInstallation(tc.openAccess), openAccessMessage(t, tc.chatType))
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				if got.UserID.Valid || got.OpenAccess {
					t.Fatalf("refused sender resolved to %+v", got)
				}
			} else {
				if err != nil {
					t.Fatalf("ResolveSender: %v", err)
				}
				if got.UserID != tc.wantUser || got.OpenAccess != tc.wantOpenAccess {
					t.Fatalf("identity = %+v, want user %v open_access %v", got, tc.wantUser, tc.wantOpenAccess)
				}
			}
			if len(store.accepted) != tc.wantAudit {
				t.Fatalf("audit rows = %d, want %d", len(store.accepted), tc.wantAudit)
			}
		})
	}
}

// TestFeishuResolveSender_GroupOpenAccessAudit pins the shape of the audit row
// an admitted sender leaves: who, which chat, which event - and no body.
func TestFeishuResolveSender_GroupOpenAccessAudit(t *testing.T) {
	store := &fakeIdentityStore{bindingErr: pgx.ErrNoRows}
	r := &feishuIdentityResolver{store: store}
	if _, err := r.ResolveSender(context.Background(), openAccessInstallation(true), openAccessMessage(t, channel.ChatTypeGroup)); err != nil {
		t.Fatalf("ResolveSender: %v", err)
	}
	if len(store.accepted) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(store.accepted))
	}
	got := store.accepted[0]
	if got.ActorKind != actorKindGroupOpenAccess {
		t.Errorf("actor_kind = %q, want %q", got.ActorKind, actorKindGroupOpenAccess)
	}
	if got.EventType != "im.message.receive_v1" {
		t.Errorf("event_type = %q, want the platform event type", got.EventType)
	}
	if got.InstallationID != binderUUID(1) {
		t.Errorf("installation_id = %v, want %v", got.InstallationID, binderUUID(1))
	}
	for name, value := range map[string]pgtype.Text{
		"channel_chat_id":    got.ChannelChatID,
		"channel_event_id":   got.ChannelEventID,
		"channel_message_id": got.ChannelMessageID,
		"channel_sender_id":  got.ChannelSenderID,
	} {
		if !value.Valid || value.String == "" {
			t.Errorf("%s = %#v, want the inbound event's value", name, value)
		}
	}
	if got.ChannelSenderID.String != "ou_stranger" {
		t.Errorf("channel_sender_id = %q, want the sender's open_id", got.ChannelSenderID.String)
	}
}

// TestFeishuResolveSender_GroupOpenAccessAuditFailureRefuses pins the
// fail-closed half: a sender is never admitted without the audit row, and the
// failure is an error rather than a product verdict, so the Router releases
// the dedup claim and the platform's redelivery is the message's next chance.
func TestFeishuResolveSender_GroupOpenAccessAuditFailureRefuses(t *testing.T) {
	store := &fakeIdentityStore{bindingErr: pgx.ErrNoRows, acceptErr: errors.New("audit unavailable")}
	r := &feishuIdentityResolver{store: store}
	got, err := r.ResolveSender(context.Background(), openAccessInstallation(true), openAccessMessage(t, channel.ChatTypeGroup))
	if err == nil {
		t.Fatal("audit failure must refuse the sender")
	}
	if errors.Is(err, engine.ErrSenderUnbound) || errors.Is(err, engine.ErrSenderNotMember) {
		t.Fatalf("audit failure must not become a product verdict: %v", err)
	}
	if got.UserID.Valid || got.OpenAccess {
		t.Fatalf("refused sender resolved to %+v", got)
	}
}

// TestFeishuResolveSender_GroupOpenAccessWithoutPlatform keeps an installation
// the resolver cannot read the switch from on the refused path.
func TestFeishuResolveSender_GroupOpenAccessWithoutPlatform(t *testing.T) {
	store := &fakeIdentityStore{bindingErr: pgx.ErrNoRows}
	r := &feishuIdentityResolver{store: store}
	inst := openAccessInstallation(true)
	inst.Platform = nil
	if _, err := r.ResolveSender(context.Background(), inst, openAccessMessage(t, channel.ChatTypeGroup)); !errors.Is(err, engine.ErrSenderUnbound) {
		t.Fatalf("err = %v, want ErrSenderUnbound", err)
	}
	if len(store.accepted) != 0 {
		t.Fatalf("audit rows = %d, want 0", len(store.accepted))
	}
}

// TestFeishuSessionBinder_CarriesOpenAccess pins the binder half: the flag
// reaches the shared session, which snapshots it with the context generation.
func TestFeishuSessionBinder_CarriesOpenAccess(t *testing.T) {
	f := &fakeChatSession{}
	b := &feishuSessionBinder{session: f}
	msg := openAccessMessage(t, channel.ChatTypeGroup)

	if _, err := b.StartSession(context.Background(), engine.StartSessionParams{
		Installation: openAccessInstallation(true), Creator: binderUUID(9), Sender: binderUUID(9),
		OpenAccess: true, Message: msg, PersistMessage: true,
	}); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if !f.startIn.OpenAccess {
		t.Error("StartSession dropped the open-access flag")
	}

	if _, err := b.AppendMessage(context.Background(), engine.AppendParams{
		SessionID: binderUUID(1), Sender: binderUUID(9), InstallationID: binderUUID(1),
		OpenAccess: true, Message: msg,
	}); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	if !f.appendIn.OpenAccess {
		t.Error("AppendMessage dropped the open-access flag")
	}
}
