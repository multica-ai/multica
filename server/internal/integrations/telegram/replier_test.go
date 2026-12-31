package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type fakeTelegramBindingMinter struct {
	calls       int
	raw         string
	displayName string
}

func (f *fakeTelegramBindingMinter) Mint(_ context.Context, _, _ pgtype.UUID, _, displayName string) (BindingToken, error) {
	f.calls++
	f.displayName = displayName
	return BindingToken{Raw: f.raw}, nil
}

func TestReplyNeedsBindingDoesNotMintBearerLinkInGroup(t *testing.T) {
	var got sendMessageParams
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1,"chat":{"id":42,"type":"group"}}}`))
	}))
	defer srv.Close()

	minter := &fakeTelegramBindingMinter{raw: "secret-token"}
	r := NewOutboundReplier(OutboundReplierConfig{
		Binding:    minter,
		Decrypt:    nil,
		AppURL:     "https://multica.example",
		APIBase:    srv.URL,
		HTTPClient: srv.Client(),
		Logger:     testLogger(),
	})
	inst := engine.ResolvedInstallation{
		ID:          telegramTestUUID(1),
		WorkspaceID: telegramTestUUID(2),
		Platform:    db.ChannelInstallation{Config: []byte(`{"bot_token_encrypted":"MTIzOnNlY3JldA=="}`)},
	}
	msg := channel.InboundMessage{Source: channel.Source{
		ChatID: "42", ChatType: channel.ChatTypeGroup, SenderID: "telegram-user",
	}}

	r.Reply(context.Background(), inst, msg, engine.Result{
		Outcome: engine.OutcomeNeedsBinding,
		Sender:  "telegram-user",
	})

	if minter.calls != 0 {
		t.Fatalf("Mint called %d times for a group prompt", minter.calls)
	}
	if !strings.Contains(got.Text, msgBindingGroupHint) {
		t.Fatalf("group prompt = %q, want %q", got.Text, msgBindingGroupHint)
	}
	if strings.Contains(got.Text, "secret-token") || strings.Contains(got.Text, "multica.example") {
		t.Fatalf("group prompt exposed a redeem link: %q", got.Text)
	}
}

func TestReplyNeedsBindingInPrivateChatMintsQuotedLink(t *testing.T) {
	var got sendMessageParams
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1,"chat":{"id":42,"type":"private"}}`))
	}))
	defer srv.Close()

	minter := &fakeTelegramBindingMinter{raw: "one-time-token"}
	r := NewOutboundReplier(OutboundReplierConfig{
		Binding: minter, AppURL: "https://multica.example/", APIBase: srv.URL,
		HTTPClient: srv.Client(), Logger: testLogger(),
	})
	inst := engine.ResolvedInstallation{
		ID: telegramTestUUID(1), WorkspaceID: telegramTestUUID(2),
		Platform: db.ChannelInstallation{Config: []byte(`{"bot_token_encrypted":"MTIzOnNlY3JldA=="}`)},
	}
	msg := channel.InboundMessage{
		MessageID: "42:7",
		Source:    channel.Source{ChatID: "42", ChatType: channel.ChatTypeP2P, SenderID: "telegram-user"},
		Raw:       json.RawMessage(`{"sender_name":"Ada L"}`),
	}
	r.Reply(context.Background(), inst, msg, engine.Result{Outcome: engine.OutcomeNeedsBinding})

	if minter.calls != 1 || !strings.Contains(got.Text, "https://multica.example/telegram/bind?token=one-time-token") {
		t.Fatalf("binding prompt = %+v; mint calls = %d", got, minter.calls)
	}
	if minter.displayName != "Ada L" {
		t.Fatalf("link minted for %q, want the sender's name", minter.displayName)
	}
	if got.ReplyParameters == nil || got.ReplyParameters.MessageID != 7 || !got.ReplyParameters.AllowSendingWithoutReply {
		t.Fatalf("binding prompt lost reply context: %+v", got)
	}
}

func TestReplyTellsSenderTheyMayNotRunTheAgent(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source channel.Source
		// wantQuoted is the message the notice replies to; 0 means none.
		wantQuoted int64
	}{
		{
			name:       "private chat is answered in place",
			source:     channel.Source{ChatID: "42", ChatType: channel.ChatTypeP2P, SenderID: "42"},
			wantQuoted: 19,
		},
		{
			name:   "group is answered in the sender's private chat",
			source: channel.Source{ChatID: "-100", ChatType: channel.ChatTypeGroup, SenderID: "42", ThreadID: "8"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []sendMessageParams
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body sendMessageParams
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request: %v", err)
				}
				got = append(got, body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1,"chat":{"id":42,"type":"private"}}}`))
			}))
			defer srv.Close()

			r := NewOutboundReplier(OutboundReplierConfig{APIBase: srv.URL, HTTPClient: srv.Client(), Logger: testLogger()})
			inst := engine.ResolvedInstallation{Platform: db.ChannelInstallation{Config: []byte(`{"bot_token_encrypted":"MTIzOnNlY3JldA=="}`)}}
			msg := channel.InboundMessage{MessageID: tc.source.ChatID + ":19", Text: "hello", AddressedToBot: true, Source: tc.source}

			r.Reply(context.Background(), inst, msg, engine.Result{
				Outcome: engine.OutcomeInvokeDenied, DropReason: engine.DropReasonInvokeDenied,
			})

			if len(got) != 1 {
				t.Fatalf("got %d replies, want 1: %+v", len(got), got)
			}
			if got[0].ChatID != 42 || got[0].MessageThreadID != 0 || got[0].Text != msgInvokeDenied {
				t.Errorf("notice = %+v, want %q in the sender's private chat", got[0], msgInvokeDenied)
			}
			var quoted int64
			if got[0].ReplyParameters != nil {
				quoted = got[0].ReplyParameters.MessageID
			}
			if quoted != tc.wantQuoted {
				t.Errorf("notice quotes message %d, want %d", quoted, tc.wantQuoted)
			}
		})
	}
}

func TestReplyCoversCommandAndIssueOutcomes(t *testing.T) {
	var got []sendMessageParams
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body sendMessageParams
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		got = append(got, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1,"chat":{"id":42,"type":"private"}}}`))
	}))
	defer srv.Close()

	r := NewOutboundReplier(OutboundReplierConfig{APIBase: srv.URL, HTTPClient: srv.Client(), Logger: testLogger()})
	inst := engine.ResolvedInstallation{Platform: db.ChannelInstallation{Config: []byte(`{"bot_token_encrypted":"MTIzOnNlY3JldA=="}`)}}
	msg := channel.InboundMessage{
		MessageID: "42:19", Text: "/issue title", AddressedToBot: true,
		Source: channel.Source{ChatID: "42", ChatType: channel.ChatTypeP2P, ThreadID: "8"},
	}
	issueID := telegramTestUUID(7)

	for _, res := range []engine.Result{
		{Outcome: engine.OutcomeFreshPending},
		{Outcome: engine.OutcomeHelp},
		{Outcome: engine.OutcomeChatStarted},
		{Outcome: engine.OutcomeIssueUsage},
		{Outcome: engine.OutcomeAgentWaiting},
		{Outcome: engine.OutcomeNeedsVerification, VerifyURL: "https://app.example/dev/chat?session=1"},
		{Outcome: engine.OutcomeIngested, IssueID: issueID, IssueIdentifier: "MUL-7", IssueTitle: "Title", IssueDuplicate: true},
		{Outcome: engine.OutcomeDropped, DropReason: engine.DropReasonNonWorkspaceMember},
		{Outcome: engine.OutcomeDropped, DropReason: engine.DropReasonRevokedInstallation},
	} {
		r.Reply(context.Background(), inst, msg, res)
	}

	want := []string{msgFreshPending, strings.ReplaceAll(engine.HelpTextEnglish, "`", ""), msgChatStarted, msgIssueUsage, msgAgentWaiting,
		"🔒 This needs your two-step verification before it can run. Verify in Multica:\nhttps://app.example/dev/chat?session=1",
		issueDuplicateText(engine.Result{IssueID: issueID, IssueIdentifier: "MUL-7", IssueTitle: "Title"}), msgIssueNotMember, msgIssueDisabled}
	if len(got) != len(want) {
		t.Fatalf("got %d replies, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Text != want[i] {
			t.Errorf("reply[%d] = %q, want %q", i, got[i].Text, want[i])
		}
		if got[i].MessageThreadID != 8 || got[i].ReplyParameters == nil ||
			got[i].ReplyParameters.MessageID != 19 || !got[i].ReplyParameters.AllowSendingWithoutReply {
			t.Errorf("reply[%d] lost topic/reply context: %+v", i, got[i])
		}
	}
}

func TestDroppedReplyOnlyAnswersAddressedIssueCommands(t *testing.T) {
	res := engine.Result{Outcome: engine.OutcomeDropped, DropReason: engine.DropReasonNonWorkspaceMember}
	if got := droppedReplyText(res, channel.InboundMessage{Text: "hello", AddressedToBot: true}); got != "" {
		t.Fatalf("plain message reply = %q", got)
	}
	if got := droppedReplyText(res, channel.InboundMessage{Text: "/issue title", AddressedToBot: false}); got != "" {
		t.Fatalf("unaddressed issue reply = %q", got)
	}
}
