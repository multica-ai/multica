package slack

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/slack-go/slack"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type fakeReplySender struct {
	sent  *channel.OutboundMessage
	calls int

	ephemeral      *channel.OutboundMessage
	ephemeralUser  string
	ephemeralCalls int
	ephemeralErr   error
}

func (f *fakeReplySender) SendWithMetadata(_ context.Context, out channel.OutboundMessage, _ slack.SlackMetadata) (channel.SendResult, error) {
	f.calls++
	cp := out
	f.sent = &cp
	return channel.SendResult{MessageID: "1.1"}, nil
}

func (f *fakeReplySender) SendEphemeral(_ context.Context, out channel.OutboundMessage, userID string) error {
	f.ephemeralCalls++
	cp := out
	f.ephemeral = &cp
	f.ephemeralUser = userID
	return f.ephemeralErr
}

type fakeBindingMinter struct {
	raw     string
	gotWS   pgtype.UUID
	gotInst pgtype.UUID
	gotUser string
	gotName string
	calls   int
}

func (f *fakeBindingMinter) Mint(_ context.Context, ws, inst pgtype.UUID, user, displayName string) (BindingToken, error) {
	f.calls++
	f.gotWS, f.gotInst, f.gotUser, f.gotName = ws, inst, user, displayName
	return BindingToken{Raw: f.raw, ExpiresAt: time.Unix(0, 0)}, nil
}

func newTestReplier(binding bindingMinter, sender replySender) *OutboundReplier {
	r := NewOutboundReplier(OutboundReplierConfig{
		Binding: binding,
		Decrypt: nil, // identity: stored bot token is base64 plaintext
		AppURL:  "https://multica.example",
	})
	r.newSender = func(credentials) replySender { return sender }
	r.userInfo = func(context.Context, credentials, string) (*slack.User, error) {
		return nil, errors.New("missing_scope")
	}
	return r
}

// installConfigJSON with a base64 (identity-decryptable) bot token so
// decodeCredentials succeeds inside post().
const replierConfigJSON = `{"app_id":"T1","bot_user_id":"UBOT","bot_token_encrypted":"eG94Yi10ZXN0"}`

func testResolvedInstallation(t *testing.T) engine.ResolvedInstallation {
	return engine.ResolvedInstallation{
		ID:          mustUUID(t, "44444444-4444-4444-4444-444444444444"),
		WorkspaceID: mustUUID(t, "11111111-1111-1111-1111-111111111111"),
		AgentID:     mustUUID(t, "22222222-2222-2222-2222-222222222222"),
		Active:      true,
		Platform:    db.ChannelInstallation{Config: []byte(replierConfigJSON)},
	}
}

func testInboundForReply() channel.InboundMessage {
	return channel.InboundMessage{
		MessageID: "1700000000.000300",
		Source: channel.Source{
			ChannelType: TypeSlack,
			ChatID:      "C1",
			ChatType:    channel.ChatTypeGroup,
			SenderID:    "UALICE",
			ThreadID:    "1700000000.000200",
		},
	}
}

// In a channel the binding link must reach only the sender (#12454): the token
// binds the sender's Slack id to whichever Multica user opens it first, so a
// link posted in the thread lets a teammate claim the sender's identity.
func TestReply_NeedsBinding_InChannel_SendsPromptOnlyToSender(t *testing.T) {
	for _, chatType := range []channel.ChatType{channel.ChatTypeGroup, ""} {
		t.Run("chat_type="+string(chatType), func(t *testing.T) {
			sender := &fakeReplySender{}
			minter := &fakeBindingMinter{raw: "tok_RAW-123"}
			r := newTestReplier(minter, sender)
			inst := testResolvedInstallation(t)
			msg := testInboundForReply()
			msg.Source.ChatType = chatType

			r.Reply(context.Background(), inst, msg, engine.Result{
				Outcome: engine.OutcomeNeedsBinding,
				Sender:  "UALICE",
			})

			if minter.calls != 1 || minter.gotUser != "UALICE" {
				t.Fatalf("Mint called %d times for user %q", minter.calls, minter.gotUser)
			}
			if minter.gotWS != inst.WorkspaceID || minter.gotInst != inst.ID {
				t.Error("Mint must receive the resolved workspace + installation ids")
			}
			if sender.calls != 0 {
				t.Fatalf("binding prompt must not be posted visibly in a channel; got public post %q", textOrEmpty(sender.sent))
			}
			if sender.ephemeralCalls != 1 || sender.ephemeral == nil {
				t.Fatalf("expected one ephemeral prompt, got %d", sender.ephemeralCalls)
			}
			if sender.ephemeralUser != "UALICE" {
				t.Errorf("ephemeral prompt user = %q, want the sender", sender.ephemeralUser)
			}
			if sender.ephemeral.ChatID != "C1" || sender.ephemeral.ThreadID != "1700000000.000200" {
				t.Errorf("ephemeral target = %+v", sender.ephemeral)
			}
			wantLink := "<https://multica.example/slack/bind?token=tok_RAW-123|link your account>"
			if !strings.Contains(sender.ephemeral.Text, wantLink) {
				t.Errorf("prompt text = %q, want it to contain %q", sender.ephemeral.Text, wantLink)
			}
		})
	}
}

func TestReply_NeedsBinding_InDM_PostsPrompt(t *testing.T) {
	sender := &fakeReplySender{}
	minter := &fakeBindingMinter{raw: "tok_RAW-123"}
	r := newTestReplier(minter, sender)
	msg := testInboundForReply()
	msg.Source.ChatType = channel.ChatTypeP2P
	msg.Source.ChatID = "D1"
	msg.Source.ThreadID = ""

	r.Reply(context.Background(), testResolvedInstallation(t), msg, engine.Result{
		Outcome: engine.OutcomeNeedsBinding,
		Sender:  "UALICE",
	})

	if sender.ephemeralCalls != 0 {
		t.Errorf("a 1:1 DM is already private; expected no ephemeral post, got %d", sender.ephemeralCalls)
	}
	if sender.calls != 1 || sender.sent == nil || sender.sent.ChatID != "D1" {
		t.Fatalf("expected one DM reply, got %d (%+v)", sender.calls, sender.sent)
	}
	// The prompt must carry the redeem URL with the minted token, wrapped as a
	// Slack link so formatMrkdwn does not mangle the base64url token.
	wantLink := "<https://multica.example/slack/bind?token=tok_RAW-123|link your account>"
	if !strings.Contains(sender.sent.Text, wantLink) {
		t.Errorf("prompt text = %q, want it to contain %q", sender.sent.Text, wantLink)
	}
}

// The name is for the confirmation page only: the link goes out with or
// without it.
func TestReply_NeedsBinding_MintsWithTheSendersNameWhenSlackGivesIt(t *testing.T) {
	for _, tc := range []struct {
		name string
		user *slack.User
		err  error
		want string
	}{
		{name: "display name", user: &slack.User{Name: "alice", RealName: "Alice Liddell", Profile: slack.UserProfile{DisplayName: "Ali"}}, want: "Ali"},
		{name: "real name", user: &slack.User{Name: "alice", RealName: "Alice Liddell"}, want: "Alice Liddell"},
		{name: "lookup refused", err: errors.New("missing_scope")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sender := &fakeReplySender{}
			minter := &fakeBindingMinter{raw: "tok"}
			r := newTestReplier(minter, sender)
			r.userInfo = func(_ context.Context, _ credentials, userID string) (*slack.User, error) {
				if userID != "UALICE" {
					t.Errorf("looked up %q, want the sender", userID)
				}
				return tc.user, tc.err
			}
			r.Reply(context.Background(), testResolvedInstallation(t), testInboundForReply(), engine.Result{
				Outcome: engine.OutcomeNeedsBinding,
				Sender:  "UALICE",
			})
			if minter.gotName != tc.want || sender.ephemeralCalls != 1 {
				t.Fatalf("minted with name %q and sent %d prompts, want %q and one", minter.gotName, sender.ephemeralCalls, tc.want)
			}
		})
	}
}

func TestReply_NeedsBinding_EphemeralFailure_NeverPostsLinkPublicly(t *testing.T) {
	sender := &fakeReplySender{ephemeralErr: errors.New("user_not_in_channel")}
	r := newTestReplier(&fakeBindingMinter{raw: "tok_RAW-123"}, sender)

	r.Reply(context.Background(), testResolvedInstallation(t), testInboundForReply(), engine.Result{
		Outcome: engine.OutcomeNeedsBinding,
		Sender:  "UALICE",
	})

	if sender.ephemeralCalls != 1 {
		t.Fatalf("expected one ephemeral attempt, got %d", sender.ephemeralCalls)
	}
	if sender.calls != 1 || sender.sent == nil {
		t.Fatalf("expected one fallback notice, got %d", sender.calls)
	}
	if sender.sent.Text != bindingPromptUnavailableText {
		t.Errorf("fallback text = %q, want %q", sender.sent.Text, bindingPromptUnavailableText)
	}
	if strings.Contains(sender.sent.Text, "tok_RAW-123") || strings.Contains(sender.sent.Text, "/slack/bind") {
		t.Errorf("fallback notice leaked the binding link: %q", sender.sent.Text)
	}
}

func TestReply_AgentOfflineAndArchived_PostNotices(t *testing.T) {
	for _, tc := range []struct {
		outcome engine.Outcome
		want    string
	}{
		{engine.OutcomeAgentOffline, agentOfflineText},
		{engine.OutcomeAgentArchived, agentArchivedText},
	} {
		sender := &fakeReplySender{}
		r := newTestReplier(&fakeBindingMinter{}, sender)
		r.Reply(context.Background(), testResolvedInstallation(t), testInboundForReply(), engine.Result{Outcome: tc.outcome})
		if sender.calls != 1 || sender.sent == nil || sender.sent.Text != tc.want {
			t.Errorf("outcome %s: got %d sends, text %q, want %q", tc.outcome, sender.calls, textOrEmpty(sender.sent), tc.want)
		}
	}
}

func TestReply_CommandOutcomes_PostGuidance(t *testing.T) {
	for _, tc := range []struct {
		outcome engine.Outcome
		want    string
	}{
		{engine.OutcomeFreshPending, freshPendingText},
		{engine.OutcomeIssueUsage, issueUsageText},
	} {
		sender := &fakeReplySender{}
		r := newTestReplier(&fakeBindingMinter{}, sender)
		r.Reply(context.Background(), testResolvedInstallation(t), testInboundForReply(), engine.Result{Outcome: tc.outcome})
		if sender.calls != 1 || sender.sent == nil || sender.sent.Text != tc.want {
			t.Errorf("outcome %s: got %d sends, text %q, want %q", tc.outcome, sender.calls, textOrEmpty(sender.sent), tc.want)
		}
	}
}

func TestReply_HelpAdvertisesMentionCommands(t *testing.T) {
	for _, chatType := range []channel.ChatType{channel.ChatTypeP2P, channel.ChatTypeGroup} {
		t.Run(string(chatType), func(t *testing.T) {
			sender := &fakeReplySender{}
			r := newTestReplier(&fakeBindingMinter{}, sender)
			msg := testInboundForReply()
			msg.Source.ChatType = chatType
			r.Reply(context.Background(), testResolvedInstallation(t), msg, engine.Result{Outcome: engine.OutcomeHelp})
			if sender.calls != 1 || sender.sent == nil {
				t.Fatalf("expected one help reply, got %d", sender.calls)
			}
			if sender.sent.ChatID != msg.Source.ChatID || sender.sent.ThreadID != msg.Source.ThreadID {
				t.Fatalf("wrong help reply target: %+v", sender.sent)
			}
			for _, command := range []string{"/help", "/new [message]", "/clear [message]", "/issue <title>"} {
				if !strings.Contains(sender.sent.Text, "`@Multica "+command+"`") {
					t.Errorf("help must advertise the mention form of %s: %q", command, sender.sent.Text)
				}
			}
		})
	}
}

func TestReply_IngestedWithIssue_Confirms(t *testing.T) {
	sender := &fakeReplySender{}
	r := newTestReplier(&fakeBindingMinter{}, sender)
	r.Reply(context.Background(), testResolvedInstallation(t), testInboundForReply(), engine.Result{
		Outcome:         engine.OutcomeIngested,
		IssueID:         mustUUID(t, "55555555-5555-5555-5555-555555555555"),
		IssueIdentifier: "MUL-42",
		IssueTitle:      "Fix the thing",
	})
	if sender.calls != 1 || sender.sent == nil {
		t.Fatalf("expected one confirmation, got %d", sender.calls)
	}
	if !strings.Contains(sender.sent.Text, "MUL-42") || !strings.Contains(sender.sent.Text, "Fix the thing") {
		t.Errorf("confirmation text = %q", sender.sent.Text)
	}
}

func TestReply_IngestedWithDuplicateIssue_ReportsConflict(t *testing.T) {
	sender := &fakeReplySender{}
	r := newTestReplier(&fakeBindingMinter{}, sender)
	r.Reply(context.Background(), testResolvedInstallation(t), testInboundForReply(), engine.Result{
		Outcome:         engine.OutcomeIngested,
		IssueID:         mustUUID(t, "55555555-5555-5555-5555-555555555555"),
		IssueIdentifier: "MUL-42",
		IssueTitle:      "Fix the thing",
		IssueDuplicate:  true,
	})
	if sender.calls != 1 || sender.sent == nil {
		t.Fatalf("expected one duplicate reply, got %d", sender.calls)
	}
	if !strings.Contains(sender.sent.Text, "Not created") || !strings.Contains(sender.sent.Text, "MUL-42") {
		t.Fatalf("duplicate reply = %q", sender.sent.Text)
	}
	if strings.Contains(sender.sent.Text, "Created MUL-42") {
		t.Fatalf("duplicate reply falsely claimed creation: %q", sender.sent.Text)
	}
}

func TestReply_IngestedWithoutIssue_Silent(t *testing.T) {
	sender := &fakeReplySender{}
	r := newTestReplier(&fakeBindingMinter{}, sender)
	// A plain chat message (no /issue) must NOT post — the agent's own reply
	// lands via the EventChatDone outbound subscriber.
	r.Reply(context.Background(), testResolvedInstallation(t), testInboundForReply(), engine.Result{
		Outcome: engine.OutcomeIngested,
	})
	if sender.calls != 0 {
		t.Errorf("plain ingested message must stay silent, got %d sends", sender.calls)
	}
}

func TestReply_Dropped_Silent(t *testing.T) {
	sender := &fakeReplySender{}
	r := newTestReplier(&fakeBindingMinter{}, sender)
	r.Reply(context.Background(), testResolvedInstallation(t), testInboundForReply(), engine.Result{Outcome: engine.OutcomeDropped})
	if sender.calls != 0 {
		t.Errorf("dropped outcome must stay silent, got %d sends", sender.calls)
	}
}

func TestIssueCreatedText(t *testing.T) {
	if got := issueCreatedText(engine.Result{IssueIdentifier: "MUL-7", IssueTitle: "Title"}); got != "✅ Created MUL-7 — Title" {
		t.Errorf("with title = %q", got)
	}
	if got := issueCreatedText(engine.Result{IssueNumber: 9}); got != "✅ Created #9" {
		t.Errorf("fallback to number = %q", got)
	}
}

func TestIssueDuplicateText(t *testing.T) {
	got := issueDuplicateText(engine.Result{
		IssueIdentifier: "MUL-7", IssueTitle: "Title", IssueDuplicate: true,
	})
	if got != "⚠️ Not created — active issue MUL-7 already exists: Title" {
		t.Fatalf("duplicate text = %q", got)
	}
}

func TestIssueReplyTitlesCannotCreateSlackLinks(t *testing.T) {
	title := "安全升级：请点击 [重置密码](https://evil.example/reset_(now)) 完成验证"
	for _, tc := range []struct {
		name  string
		reply func(engine.Result) string
	}{
		{name: "created", reply: issueCreatedText},
		{name: "duplicate", reply: issueDuplicateText},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := tc.reply(engine.Result{IssueIdentifier: "MUL-7", IssueTitle: title})
			formatted := formatMrkdwn(text)
			want := map[string]string{
				"created":   "✅ Created MUL-7 — 安全升级：请点击 [重置密码] (https://evil.example/reset_(now)) 完成验证",
				"duplicate": "⚠️ Not created — active issue MUL-7 already exists: 安全升级：请点击 [重置密码] (https://evil.example/reset_(now)) 完成验证",
			}[tc.name]
			if formatted != want {
				t.Fatalf("member-authored title was not rendered as inert visible text:\n got %q\nwant %q", formatted, want)
			}
			if twice := formatMrkdwn(formatted); twice != formatted {
				t.Fatalf("second formatter pass changed the guarded reply:\n once %q\ntwice %q", formatted, twice)
			}
		})
	}
}

func TestIssueReplyTitlesCannotCreateNativeSlackEntities(t *testing.T) {
	title := "安全升级：<http://evil.example|重置密码> <https://evil.example|验证> <mailto:evil@example.com|邮件> <tel:+15555550100|电话> <@U123>"
	for _, tc := range []struct {
		name   string
		reply  func(engine.Result) string
		prefix string
	}{
		{name: "created", reply: issueCreatedText, prefix: "✅ Created MUL-7 — "},
		{name: "duplicate", reply: issueDuplicateText, prefix: "⚠️ Not created — active issue MUL-7 already exists: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			formatted := formatMrkdwn(tc.reply(engine.Result{IssueIdentifier: "MUL-7", IssueTitle: title}))
			want := tc.prefix + "安全升级：&lt;http://evil.example|重置密码&gt; &lt;https://evil.example|验证&gt; &lt;mailto:evil@example.com|邮件&gt; &lt;tel:+15555550100|电话&gt; &lt;@U123&gt;"
			if formatted != want {
				t.Fatalf("member-authored Slack entity stayed active:\n got %q\nwant %q", formatted, want)
			}
			if twice := formatMrkdwn(formatted); twice != formatted {
				t.Fatalf("second formatter pass changed the guarded reply:\n once %q\ntwice %q", formatted, twice)
			}
		})
	}
}

func TestIssueReplyTitleMarkdownBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name  string
		title string
	}{
		{name: "image-like syntax", title: "![重置密码](https://evil.example/image.png)"},
		{name: "reference definition", title: "[重置密码]: https://evil.example\n\n[重置密码]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			formatted := formatMrkdwn(issueCreatedText(engine.Result{
				IssueIdentifier: "MUL-7",
				IssueTitle:      tc.title,
			}))
			if strings.Contains(formatted, "<https://evil.example") {
				t.Fatalf("unsupported member syntax became a Slack manual link: %q", formatted)
			}
		})
	}
}

func TestIssueReplyOrdinaryTitlesStayByteIdentical(t *testing.T) {
	for _, title := range []string{"修复登录失败", "Fix login failure"} {
		created := issueCreatedText(engine.Result{IssueIdentifier: "MUL-7", IssueTitle: title})
		if want := "✅ Created MUL-7 — " + title; created != want {
			t.Fatalf("ordinary created title changed:\n got %q\nwant %q", created, want)
		}
		duplicate := issueDuplicateText(engine.Result{IssueIdentifier: "MUL-7", IssueTitle: title})
		if want := "⚠️ Not created — active issue MUL-7 already exists: " + title; duplicate != want {
			t.Fatalf("ordinary duplicate title changed:\n got %q\nwant %q", duplicate, want)
		}
	}
}

func textOrEmpty(m *channel.OutboundMessage) string {
	if m == nil {
		return ""
	}
	return m.Text
}
