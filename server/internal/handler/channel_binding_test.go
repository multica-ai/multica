package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/integrations/dingtalk"
	"github.com/multica-ai/multica/server/internal/integrations/lark"
	"github.com/multica-ai/multica/server/internal/integrations/slack"
	"github.com/multica-ai/multica/server/internal/integrations/telegram"
	"github.com/multica-ai/multica/server/internal/integrations/wecom"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// channelBindingFixture is a workspace with two members and one bot, plus a
// signed-in user who is not in it.
type channelBindingFixture struct {
	h                       *Handler
	fx                      *testutil.Fixture
	workspace, slug         string
	member, other, outsider string
	memberEmail             string
	runtime                 string
	bots                    int
	// mailbox receives every account email; mailErr is what sending returns.
	mailbox chan service.OutboundEmail
	mailErr error
}

func newChannelBindingFixture(t *testing.T) *channelBindingFixture {
	t.Helper()
	unique := fmt.Sprint(time.Now().UnixNano())
	f := &channelBindingFixture{
		slug:        "chat-link-" + unique,
		memberEmail: "chat-link-member-" + unique + "@example.test",
		mailbox:     make(chan service.OutboundEmail, 4),
	}
	f.member = dbfx.User(t, "Member", f.memberEmail)
	f.other = dbfx.User(t, "Other", "chat-link-other-"+unique+"@example.test")
	f.outsider = dbfx.User(t, "Outsider", "chat-link-outsider-"+unique+"@example.test")
	f.workspace = dbfx.Workspace(t, "Acme & Co", f.slug)
	f.fx = testutil.New(testPool, f.workspace, f.member)
	f.fx.Member(t, f.workspace, f.member, "member")
	f.fx.Member(t, f.workspace, f.other, "member")
	f.runtime = f.fx.Runtime(t, "chat-link-runtime")
	f.fx.Cleanup(t, `DELETE FROM channel_user_binding WHERE workspace_id = $1`, f.workspace)
	f.fx.Cleanup(t, `DELETE FROM channel_binding_token WHERE workspace_id = $1`, f.workspace)

	email := service.NewEmailService()
	email.SetAccountEmailSender(func(msg service.OutboundEmail) error {
		f.mailbox <- msg
		return f.mailErr
	})
	f.h = &Handler{
		Queries: testHandler.Queries, Bus: events.New(), EmailService: email,
		cfg:                   Config{AppURL: "https://app.multica.test/"},
		LarkBindingTokens:     lark.NewBindingTokenService(testHandler.Queries, testPool),
		SlackBindingTokens:    slack.NewBindingTokenService(testHandler.Queries, testPool),
		DingTalkBindingTokens: dingtalk.NewBindingTokenService(testHandler.Queries, testPool),
		WecomBindingTokens:    wecom.NewBindingTokenService(testHandler.Queries, testPool),
		TelegramBindingTokens: telegram.NewBindingTokenService(testHandler.Queries, testPool),
	}
	return f
}

// installation connects a bot to an agent of its own; an agent has at most one
// bot per platform.
func (f *channelBindingFixture) installation(t *testing.T, channelType string) string {
	t.Helper()
	name := "Release Bot"
	if f.bots++; f.bots > 1 {
		name += fmt.Sprint(" ", f.bots)
	}
	return f.fx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id": f.workspace, "agent_id": f.fx.Agent(t, name, f.runtime), "channel_type": channelType,
		"config":            []byte(fmt.Sprintf(`{"app_id":"chat-link-%d","team_id":"T-chat-link"}`, time.Now().UnixNano())),
		"installer_user_id": f.other,
	})
}

func (f *channelBindingFixture) bind(t *testing.T, installation, channelType, channelUserID, user string) string {
	t.Helper()
	return f.fx.Insert(t, "channel_user_binding", testutil.Cols{
		"workspace_id": f.workspace, "installation_id": installation, "channel_type": channelType,
		"channel_user_id": channelUserID, "multica_user_id": user,
	})
}

func (f *channelBindingFixture) preview(t *testing.T, user, channelType, token string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, f.h.PreviewChannelBinding, newRequestAsUser(user, http.MethodPost, "/api/channel-binding/preview",
		PreviewChannelBindingRequest{ChannelType: channelType, Token: token}))
}

func (f *channelBindingFixture) list(t *testing.T, user string) []MyChannelBindingResponse {
	t.Helper()
	var out struct{ Bindings []MyChannelBindingResponse }
	testutil.Call(t, f.h.ListMyChannelBindings, newRequestAsUser(user, http.MethodGet, "/api/me/channel-bindings", nil)).
		Want(http.StatusOK).JSON(&out)
	return out.Bindings
}

func (f *channelBindingFixture) unlink(t *testing.T, user, binding string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, f.h.DeleteMyChannelBinding, withURLParam(
		newRequestAsUser(user, http.MethodDelete, "/api/me/channel-bindings/"+binding, nil), "bindingId", binding))
}

func (f *channelBindingFixture) mail(t *testing.T) service.OutboundEmail {
	t.Helper()
	select {
	case msg := <-f.mailbox:
		return msg
	case <-time.After(10 * time.Second):
		t.Fatal("no email was sent")
		return service.OutboundEmail{}
	}
}

// chatLinkPlatform drives one platform's own mint and redeem code.
type chatLinkPlatform struct {
	channelType, userID, userName string
	mint                          func(f *channelBindingFixture, installation string) (string, error)
	redeem                        func(h *Handler) http.HandlerFunc
}

var chatLinkPlatforms = []chatLinkPlatform{
	{"feishu", "ou_ada", "Ada L", func(f *channelBindingFixture, inst string) (string, error) {
		tok, err := f.h.LarkBindingTokens.Mint(context.Background(), parseUUID(f.workspace), parseUUID(inst), "ou_ada", "Ada L")
		return tok.Raw, err
	}, func(h *Handler) http.HandlerFunc { return h.RedeemLarkBindingToken }},
	{"slack", "UADA", "Ada L", func(f *channelBindingFixture, inst string) (string, error) {
		tok, err := f.h.SlackBindingTokens.Mint(context.Background(), parseUUID(f.workspace), parseUUID(inst), "UADA", "Ada L")
		return tok.Raw, err
	}, func(h *Handler) http.HandlerFunc { return h.RedeemSlackBindingToken }},
	{"dingtalk", "staff-ada", "Ada L", func(f *channelBindingFixture, inst string) (string, error) {
		tok, err := f.h.DingTalkBindingTokens.Mint(context.Background(), parseUUID(f.workspace), parseUUID(inst), "staff-ada", "Ada L")
		return tok.Raw, err
	}, func(h *Handler) http.HandlerFunc { return h.RedeemDingTalkBindingToken }},
	{"telegram", "1001", "Ada L", func(f *channelBindingFixture, inst string) (string, error) {
		tok, err := f.h.TelegramBindingTokens.Mint(context.Background(), parseUUID(f.workspace), parseUUID(inst), "1001", "Ada L")
		return tok.Raw, err
	}, func(h *Handler) http.HandlerFunc { return h.RedeemTelegramBindingToken }},
	// WeCom events carry no name, so its accounts show their id alone.
	{"wecom", "T-ada", "", func(f *channelBindingFixture, inst string) (string, error) {
		tok, err := f.h.WecomBindingTokens.(*wecom.BindingTokenService).Mint(context.Background(), parseUUID(f.workspace), parseUUID(inst), "T-ada")
		return tok.Raw, err
	}, func(h *Handler) http.HandlerFunc { return h.RedeemWecomBindingToken }},
}

// Looking at a link changes nothing; confirming it links the account, lists it
// under the same name and tells its new owner by email.
func TestChannelBindingPreviewThenRedeemOnEveryPlatform(t *testing.T) {
	for _, p := range chatLinkPlatforms {
		t.Run(p.channelType, func(t *testing.T) {
			f := newChannelBindingFixture(t)
			inst := f.installation(t, p.channelType)
			raw, err := p.mint(f, inst)
			if err != nil {
				t.Fatalf("mint: %v", err)
			}

			for range 2 {
				var preview ChannelBindingPreviewResponse
				f.preview(t, f.member, p.channelType, raw).Want(http.StatusOK).JSON(&preview)
				if want := (ChannelBindingPreviewResponse{
					ChannelType: p.channelType, ChannelUserID: p.userID, ChannelUserName: p.userName,
					WorkspaceName: "Acme & Co", AgentName: "Release Bot",
				}); preview != want {
					t.Fatalf("preview = %+v, want %+v", preview, want)
				}
			}
			if n := f.fx.Count(t, `SELECT count(*) FROM channel_user_binding WHERE installation_id = $1`, inst); n != 0 {
				t.Fatalf("previewing wrote %d bindings", n)
			}
			if n := f.fx.Count(t, `SELECT count(*) FROM channel_binding_token WHERE installation_id = $1 AND consumed_at IS NOT NULL`, inst); n != 0 {
				t.Fatal("previewing used the token up")
			}

			testutil.Call(t, p.redeem(f.h), newRequestAsUser(f.member, http.MethodPost, "/redeem", map[string]string{"token": raw})).Want(http.StatusOK)
			got := f.list(t, f.member)
			if len(got) != 1 || got[0].ChannelType != p.channelType || got[0].ChannelUserID != p.userID || got[0].ChannelUserName != p.userName ||
				got[0].WorkspaceName != "Acme & Co" || got[0].AgentName != "Release Bot" || got[0].BoundAt == "" {
				t.Fatalf("linked accounts = %+v", got)
			}

			msg := f.mail(t)
			if msg.To != f.memberEmail {
				t.Fatalf("notice went to %q", msg.To)
			}
			for _, want := range []string{p.userID, p.userName, "Acme &amp; Co",
				"https://app.multica.test/" + f.slug + "/settings?tab=profile&amp;section=linked-chat-accounts"} {
				if !strings.Contains(msg.HTML, want) {
					t.Errorf("notice is missing %q", want)
				}
			}

			f.preview(t, f.member, p.channelType, raw).Want(http.StatusGone)
		})
	}
}

// A refused preview answers like the redeem endpoint would and names nothing
// about the link.
func TestChannelBindingPreviewRefusals(t *testing.T) {
	f := newChannelBindingFixture(t)
	inst := f.installation(t, "telegram")
	p := chatLinkPlatforms[3]
	raw, err := p.mint(f, inst)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	refused := func(name string, res *testutil.Response, status int) {
		t.Helper()
		body := res.Want(status).Text()
		for _, secret := range []string{p.userID, p.userName, "Acme", f.slug, "Release Bot", f.workspace} {
			if strings.Contains(body, secret) {
				t.Errorf("%s: response names %q: %s", name, secret, body)
			}
		}
	}

	refused("outsider", f.preview(t, f.outsider, "telegram", raw), http.StatusForbidden)
	refused("unknown token", f.preview(t, f.member, "telegram", raw+"x"), http.StatusGone)
	refused("another platform's page", f.preview(t, f.member, "slack", raw), http.StatusGone)
	refused("empty token", f.preview(t, f.member, "telegram", ""), http.StatusBadRequest)
	refused("oversized token", f.preview(t, f.member, "telegram", strings.Repeat("x", channelBindingBodyLimit)), http.StatusBadRequest)

	binding := f.bind(t, inst, "telegram", p.userID, f.other)
	refused("linked to someone else", f.preview(t, f.member, "telegram", raw), http.StatusConflict)
	f.fx.Exec(t, `DELETE FROM channel_user_binding WHERE id = $1`, binding)

	f.fx.Exec(t, `UPDATE channel_binding_token SET created_at = now() - interval '20 minutes', expires_at = now() - interval '6 minutes' WHERE installation_id = $1`, inst)
	refused("expired token", f.preview(t, f.member, "telegram", raw), http.StatusGone)
}

func TestChannelBindingEndpointsNeedASignedInSession(t *testing.T) {
	f := newChannelBindingFixture(t)
	binding := f.bind(t, f.installation(t, "telegram"), "telegram", "1001", f.member)
	for name, h := range map[string]http.HandlerFunc{
		"preview": f.h.PreviewChannelBinding, "list": f.h.ListMyChannelBindings, "unlink": f.h.DeleteMyChannelBinding,
	} {
		for credential, mark := range map[string]func(*http.Request) *http.Request{
			"personal access token": func(r *http.Request) *http.Request {
				return r.WithContext(middleware.WithPersonalAccessToken(r.Context(), middleware.PATAuth{}))
			},
			"task token": func(r *http.Request) *http.Request {
				r.Header.Set("X-Actor-Source", "task_token")
				return r
			},
		} {
			req := withURLParam(newRequestAsUser(f.member, http.MethodPost, "/", map[string]string{"channel_type": "telegram", "token": "x"}), "bindingId", binding)
			if res := testutil.Call(t, h, mark(req)); res.Code != http.StatusForbidden {
				t.Errorf("%s with a %s: status %d, want 403", name, credential, res.Code)
			}
		}
	}
	if len(f.list(t, f.member)) != 1 {
		t.Fatal("a refused call removed the link")
	}
}

func TestUnlinkingReachesOnlyTheCallersOwnAccounts(t *testing.T) {
	f := newChannelBindingFixture(t)
	inst := f.installation(t, "telegram")
	mine := f.bind(t, inst, "telegram", "1001", f.member)
	theirs := f.bind(t, inst, "telegram", "2002", f.other)

	f.unlink(t, f.member, theirs).Want(http.StatusNotFound)
	f.unlink(t, f.member, "not-a-uuid").Want(http.StatusBadRequest)
	if got := f.list(t, f.member); len(got) != 1 || got[0].ID != mine {
		t.Fatalf("member's linked accounts = %+v", got)
	}
	f.unlink(t, f.member, mine).Want(http.StatusNoContent)
	f.unlink(t, f.member, mine).Want(http.StatusNotFound)
	if got := f.list(t, f.member); len(got) != 0 {
		t.Fatalf("member still has %+v", got)
	}
	if got := f.list(t, f.other); len(got) != 1 || got[0].ID != theirs {
		t.Fatalf("other member's linked accounts = %+v", got)
	}
}

func (f *channelBindingFixture) slackBot(t *testing.T, installation string) (engine.ResolverSet, engine.ResolvedInstallation) {
	t.Helper()
	row, err := testHandler.Queries.GetChannelInstallation(context.Background(), db.GetChannelInstallationParams{
		ID: parseUUID(installation), ChannelType: "slack",
	})
	if err != nil {
		t.Fatalf("load installation: %v", err)
	}
	return slack.NewSlackResolverSet(testHandler.Queries, testPool, nil, nil, nil), engine.ResolvedInstallation{
		ID: row.ID, WorkspaceID: row.WorkspaceID, AgentID: row.AgentID, Platform: row,
	}
}

func slackMessage(chatID string, chatType channel.ChatType) channel.InboundMessage {
	return channel.InboundMessage{MessageID: "1700000000.000100", Source: channel.Source{
		ChannelType: "slack", ChatID: chatID, ChatType: chatType, SenderID: "UADA",
	}}
}

// Bots of one workspace share a Slack link, so unlinking at one bot has to hold
// at the others too.
func TestUnlinkingSlackIsNotRestoredByAnotherBot(t *testing.T) {
	ctx := context.Background()
	f := newChannelBindingFixture(t)
	first, second := f.installation(t, "slack"), f.installation(t, "slack")
	linked := f.bind(t, first, "slack", "UADA", f.member)
	f.bind(t, first, "slack", "UBOB", f.member)
	f.bind(t, second, "slack", "UEVE", f.other)
	bots, bot := f.slackBot(t, second)
	dm := slackMessage("D1", channel.ChatTypeP2P)

	if id, err := bots.Identity.ResolveSender(ctx, bot, dm); err != nil || uuidToString(id.UserID) != f.member {
		t.Fatalf("second bot resolved %v, %v; want the shared link", id, err)
	}
	f.unlink(t, f.member, linked).Want(http.StatusNoContent)
	for _, inst := range []string{first, second} {
		_, bot := f.slackBot(t, inst)
		if id, err := bots.Identity.ResolveSender(ctx, bot, dm); !errors.Is(err, engine.ErrSenderUnbound) {
			t.Fatalf("after unlinking, a bot resolved %v, %v; want unbound", id, err)
		}
	}
	if got := f.list(t, f.member); len(got) != 1 || got[0].ChannelUserID != "UBOB" {
		t.Fatalf("the member's other Slack account: %+v", got)
	}
	if got := f.list(t, f.other); len(got) != 1 {
		t.Fatalf("another member's Slack account: %+v", got)
	}
}

// Whoever links the chat account next must not continue the former owner's
// private Chat; a group's shared Chat goes on.
func TestUnlinkingEndsTheAccountsDirectChat(t *testing.T) {
	ctx := context.Background()
	f := newChannelBindingFixture(t)
	inst := f.installation(t, "slack")
	linked := f.bind(t, inst, "slack", "UADA", f.member)
	bots, bot := f.slackBot(t, inst)
	chat := func(msg channel.InboundMessage, user string) pgtype.UUID {
		t.Helper()
		id, err := bots.Session.EnsureSession(ctx, engine.EnsureSessionParams{Installation: bot, Sender: parseUUID(user), Message: msg})
		if err != nil {
			t.Fatalf("open chat: %v", err)
		}
		f.fx.Cleanup(t, `DELETE FROM chat_session WHERE id = $1`, id)
		f.fx.Cleanup(t, `DELETE FROM channel_chat_session_binding WHERE chat_session_id = $1`, id)
		return id
	}
	dm, group, othersDM := slackMessage("D1", channel.ChatTypeP2P), slackMessage("C1", channel.ChatTypeGroup), slackMessage("D2", channel.ChatTypeP2P)
	private, shared, others := chat(dm, f.member), chat(group, f.member), chat(othersDM, f.other)

	f.unlink(t, f.member, linked).Want(http.StatusNoContent)

	if next := chat(dm, f.other); next == private {
		t.Fatal("the next user continued the former owner's private chat")
	}
	if n := f.fx.Count(t, `SELECT count(*) FROM chat_session WHERE id = $1 AND creator_id = $2`, private, f.member); n != 1 {
		t.Fatal("the former owner's chat history was not kept")
	}
	if chat(group, f.other) != shared || chat(othersDM, f.other) != others {
		t.Fatal("unlinking moved a group chat or another member's direct chat")
	}
}

func TestAFailedLinkNoticeKeepsTheLink(t *testing.T) {
	f := newChannelBindingFixture(t)
	f.mailErr = errors.New("smtp unavailable")
	p := chatLinkPlatforms[3]
	raw, err := p.mint(f, f.installation(t, p.channelType))
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	testutil.Call(t, p.redeem(f.h), newRequestAsUser(f.member, http.MethodPost, "/redeem", map[string]string{"token": raw})).Want(http.StatusOK)
	f.mail(t)
	if len(f.list(t, f.member)) != 1 {
		t.Fatal("a failed notice removed the link")
	}
}
