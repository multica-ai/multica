package lark

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type fakePatcherQueries struct {
	mu                   sync.Mutex
	task                 db.AgentTaskQueue
	taskErr              error
	taskChannelIngested  bool
	binding              ChatSessionBinding
	bindingErr           error
	delivery             db.ChannelTaskDelivery
	deliveryErr          error
	installation         Installation
	installationErr      error
	agent                db.Agent
	agentErr             error
	card                 OutboundCardMessage
	cardErr              error
	issueDelivery        db.ChannelIssueDelivery
	issueDeliveryErr     error
	issueDeliveryLookups int
	commentClaims        map[string]bool
	commentSent          map[string]bool
	commentClaimCount    int
	commentMarkCount     int
	commentReleaseCount  int
	created              []CreateOutboundCardMessageParams
	createReturn         OutboundCardMessage
	statusUpdates        []UpdateOutboundCardStatusParams
	// deliveriesByTask overrides the derived delivery row per task_id, so a
	// test can give two concurrent runs different frozen trigger snapshots.
	// Empty falls back to the binding-derived row below.
	deliveriesByTask map[string]db.ChannelTaskDelivery
	// tasksByID overrides `task` per task_id; empty falls back to `task`.
	tasksByID map[string]db.AgentTaskQueue
	// attachments is what the assistant message's files resolve to, and
	// attachmentsErr forces the lookup to fail. attachmentLookups records
	// every lookup so a test can assert what the delivery path asked for
	// (and that it did not ask at all when it had nothing to do).
	attachments       []db.Attachment
	attachmentsErr    error
	attachmentLookups []db.ListAttachmentsByChatMessageParams
	mediaLedger       map[string]db.ChannelReplyDelivery
	mediaLedgerErr    error
	mediaSession      *db.ChatSession
}

// ListAttachmentsByChatMessage reads the fake's seeded rows. Unlike the
// generated query it ignores the workspace scoping — tests seed rows and
// ids together, so a workspace mismatch is not a shape any test needs to
// express.
func (f *fakePatcherQueries) ListAttachmentsByChatMessage(_ context.Context, arg db.ListAttachmentsByChatMessageParams) ([]db.Attachment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attachmentLookups = append(f.attachmentLookups, arg)
	return f.attachments, f.attachmentsErr
}

func (f *fakePatcherQueries) GetAgentTask(ctx context.Context, id pgtype.UUID) (db.AgentTaskQueue, error) {
	if task, ok := f.tasksByID[uuidString(id)]; ok {
		return task, f.taskErr
	}
	return f.task, f.taskErr
}
func (f *fakePatcherQueries) TaskHasChannelIngestedMessages(ctx context.Context, taskID pgtype.UUID) (bool, error) {
	return f.taskChannelIngested, nil
}
func (f *fakePatcherQueries) GetChannelTaskDelivery(_ context.Context, taskID pgtype.UUID) (db.ChannelTaskDelivery, error) {
	if f.bindingErr != nil {
		return db.ChannelTaskDelivery{}, f.bindingErr
	}
	if delivery, ok := f.deliveriesByTask[uuidString(taskID)]; ok {
		return delivery, f.deliveryErr
	}
	if f.delivery.ChannelType == "" && f.binding.InstallationID.Valid {
		return db.ChannelTaskDelivery{
			BindingID: f.binding.ID, InstallationID: f.binding.InstallationID,
			ChannelType: channelTypeFeishu, ChannelChatID: f.binding.ChannelChatID,
			ChatType:         f.binding.ChatType,
			ChannelMessageID: f.binding.LastMessageID, ChannelThreadID: f.binding.LastThreadID,
			ChannelSenderID: f.binding.LastSenderID,
			Config:          f.binding.Config,
		}, f.deliveryErr
	}
	return f.delivery, f.deliveryErr
}
func (f *fakePatcherQueries) GetChannelIssueDelivery(_ context.Context, issueID pgtype.UUID) (db.ChannelIssueDelivery, error) {
	f.mu.Lock()
	f.issueDeliveryLookups++
	f.mu.Unlock()
	return f.issueDelivery, f.issueDeliveryErr
}
func (f *fakePatcherQueries) ClaimChannelIssueCommentNotification(_ context.Context, arg db.ClaimChannelIssueCommentNotificationParams) (db.ChannelIssueCommentNotification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commentClaims == nil {
		f.commentClaims = make(map[string]bool)
	}
	if f.commentSent == nil {
		f.commentSent = make(map[string]bool)
	}
	key := uuidString(arg.CommentID)
	if f.commentClaims[key] || f.commentSent[key] {
		return db.ChannelIssueCommentNotification{}, pgx.ErrNoRows
	}
	f.commentClaims[key] = true
	f.commentClaimCount++
	return db.ChannelIssueCommentNotification{CommentID: arg.CommentID, IssueID: arg.IssueID}, nil
}
func (f *fakePatcherQueries) MarkChannelIssueCommentNotificationSent(_ context.Context, commentID pgtype.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commentMarkCount++
	delete(f.commentClaims, uuidString(commentID))
	if f.commentSent == nil {
		f.commentSent = make(map[string]bool)
	}
	f.commentSent[uuidString(commentID)] = true
	return nil
}
func (f *fakePatcherQueries) ReleaseChannelIssueCommentNotification(_ context.Context, commentID pgtype.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commentReleaseCount++
	delete(f.commentClaims, uuidString(commentID))
	return nil
}
func (f *fakePatcherQueries) GetChatSession(ctx context.Context, id pgtype.UUID) (db.ChatSession, error) {
	if f.mediaSession != nil {
		return *f.mediaSession, nil
	}
	return db.ChatSession{ID: id, Status: "active", WorkspaceID: f.installation.WorkspaceID}, nil
}
func (f *fakePatcherQueries) GetAgent(ctx context.Context, id pgtype.UUID) (db.Agent, error) {
	return f.agent, f.agentErr
}
func (f *fakePatcherQueries) GetWorkspace(context.Context, pgtype.UUID) (db.Workspace, error) {
	return db.Workspace{}, pgx.ErrNoRows
}
func (f *fakePatcherQueries) GetLarkInstallation(ctx context.Context, id pgtype.UUID) (Installation, error) {
	return f.installation, f.installationErr
}
func (f *fakePatcherQueries) GetLarkChatSessionBindingBySession(ctx context.Context, sessID pgtype.UUID) (ChatSessionBinding, error) {
	return f.binding, f.bindingErr
}
func (f *fakePatcherQueries) GetLarkOutboundCardByTask(ctx context.Context, taskID pgtype.UUID) (OutboundCardMessage, error) {
	return f.card, f.cardErr
}
func (f *fakePatcherQueries) CreateLarkOutboundCardMessage(ctx context.Context, arg CreateOutboundCardMessageParams) (OutboundCardMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, arg)
	return f.createReturn, nil
}
func (f *fakePatcherQueries) UpdateLarkOutboundCardStatus(ctx context.Context, arg UpdateOutboundCardStatusParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusUpdates = append(f.statusUpdates, arg)
	return nil
}

type fakeCredentials struct{ secret string }

func (f fakeCredentials) DecryptAppSecret(inst Installation) (string, error) {
	return f.secret, nil
}

type fakeAPIClient struct {
	mu             sync.Mutex
	sent           []SendCardParams
	patched        []PatchCardParams
	textSent       []SendTextParams
	mdCardSent     []SendMarkdownCardParams
	sendReturn     string
	sendErr        error
	patchErr       error
	textSendErr    error
	textSendReturn string
	mdCardErr      error
	mdCardReturn   string
	bindingSent    []BindingPromptParams
	// threadReplyErr, when non-nil, is returned by the three send
	// methods whenever the call carries a thread ReplyTarget, while the
	// attempt is still recorded. Tests inject either a classified
	// *APIError (to exercise the chat-level fallback) or an ambiguous
	// transport error (to assert no fallback happens).
	threadReplyErr error
}

// errThreadReplyClassified is a Lark business error the fallback path
// recognizes (230071 = group does not support reply in thread), so a
// thread send that returns it triggers the chat-level retry.
var errThreadReplyClassified = &APIError{Op: "send text message", Code: 230071, Msg: "group does not support reply in thread"}

// errThreadReplyTransport is an ambiguous, non-classified failure: the
// fallback path must NOT retry it at chat level.
var errThreadReplyTransport = errors.New("fake: transport failure")

func (f *fakeAPIClient) IsConfigured() bool { return true }

func (f *fakeAPIClient) SendInteractiveCard(ctx context.Context, p SendCardParams) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, p)
	if f.threadReplyErr != nil && p.ReplyTarget.IsSet() {
		return "", f.threadReplyErr
	}
	return f.sendReturn, f.sendErr
}
func (f *fakeAPIClient) PatchInteractiveCard(ctx context.Context, p PatchCardParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.patched = append(f.patched, p)
	return f.patchErr
}
func (f *fakeAPIClient) SendTextMessage(ctx context.Context, p SendTextParams) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.textSent = append(f.textSent, p)
	if f.threadReplyErr != nil && p.ReplyTarget.IsSet() {
		return "", f.threadReplyErr
	}
	return f.textSendReturn, f.textSendErr
}
func (f *fakeAPIClient) SendMarkdownCard(ctx context.Context, p SendMarkdownCardParams) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mdCardSent = append(f.mdCardSent, p)
	if f.threadReplyErr != nil && p.ReplyTarget.IsSet() {
		return "", f.threadReplyErr
	}
	return f.mdCardReturn, f.mdCardErr
}
func (f *fakeAPIClient) SendBindingPromptCard(ctx context.Context, p BindingPromptParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bindingSent = append(f.bindingSent, p)
	return nil
}
func (f *fakeAPIClient) GetBotInfo(ctx context.Context, creds InstallationCredentials) (BotInfo, error) {
	return BotInfo{}, nil
}
func (f *fakeAPIClient) GetMessage(ctx context.Context, creds InstallationCredentials, messageID string) ([]LarkMessage, error) {
	return nil, nil
}
func (f *fakeAPIClient) ListChatMessages(ctx context.Context, creds InstallationCredentials, p ListMessagesParams) ([]LarkMessage, error) {
	return nil, nil
}
func (f *fakeAPIClient) DownloadMessageResource(ctx context.Context, creds InstallationCredentials, p DownloadResourceParams) (DownloadedResource, error) {
	return DownloadedResource{}, nil
}
func (f *fakeAPIClient) BatchGetUsers(ctx context.Context, creds InstallationCredentials, openIDs []string) (map[string]string, error) {
	return nil, nil
}
func (f *fakeAPIClient) AddMessageReaction(ctx context.Context, p AddReactionParams) (string, error) {
	return "fake-reaction-id", nil
}
func (f *fakeAPIClient) DeleteMessageReaction(ctx context.Context, p DeleteReactionParams) error {
	return nil
}

func newTestPatcher(t *testing.T) (*Patcher, *fakePatcherQueries, *fakeAPIClient) {
	t.Helper()
	q := &fakePatcherQueries{
		binding: ChatSessionBinding{
			ChatSessionID:  uuidFromString(t, "cccccccc-cccc-cccc-cccc-cccccccccccc"),
			InstallationID: uuidFromString(t, "1111aaaa-1111-1111-1111-111111111111"),
			ChannelChatID:  "oc_test_chat",
			ChatType:       "p2p",
		},
		installation: Installation{
			ID:                 uuidFromString(t, "1111aaaa-1111-1111-1111-111111111111"),
			AppID:              "cli_test_app",
			AppSecretEncrypted: []byte("ciphertext"),
			Status:             string(InstallationActive),
			AgentID:            uuidFromString(t, "aaaa1111-aaaa-aaaa-aaaa-aaaaaaaaaaaa"),
		},
		agent:   db.Agent{Name: "TestAgent"},
		cardErr: pgx.ErrNoRows,
	}
	api := &fakeAPIClient{sendReturn: "lark_card_msg_1", textSendReturn: "lark_text_msg_1"}
	p := NewPatcher(q, fakeCredentials{secret: "shh"}, api, PatcherConfig{
		Logger: newDiscardLogger(),
		Now:    time.Now,
	})
	return p, q, api
}

// TestPatcherSendsPlainTextOnChatDone pins the new behaviour Bohan asked
// for: when the agent finishes replying, the Patcher posts the reply as
// a plain Lark IM text message (msg_type=text), not nested inside an
// interactive card. This is the load-bearing UX call — the prior card
// chrome made every reply look like a system notification.
// TestPatcherSendsSealedChannelTaskReply is the other half of the boundary:
// a sealed channel task owns an input batch exactly like a direct task, so
// gating outbound on owner presence alone would silently drop every channel
// reply. Channel provenance must let the reply through.
func TestPatcherSendsSealedChannelTaskReply(t *testing.T) {
	p, q, api := newTestPatcher(t)
	taskID := uuidFromString(t, "ee555555-ee55-ee55-ee55-eeeeeeeeeeee")
	q.task = db.AgentTaskQueue{ChatInputTaskID: taskID}
	q.taskChannelIngested = true

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload: protocol.ChatDonePayload{
			TaskID:        uuidString(taskID),
			ChatSessionID: uuidString(q.binding.ChatSessionID),
			Content:       "channel answer",
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 || api.textSent[0].Text != "channel answer" {
		t.Fatalf("sealed channel reply must reach Lark; textSent=%+v", api.textSent)
	}
}

func TestPatcherSendsPlainTextOnChatDone(t *testing.T) {
	p, q, api := newTestPatcher(t)
	taskID := uuidFromString(t, "ee333333-ee33-ee33-ee33-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload: protocol.ChatDonePayload{
			TaskID:        uuidString(taskID),
			ChatSessionID: uuidString(q.binding.ChatSessionID),
			Content:       "Hello! I'm cc, a coding agent…",
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected one SendTextMessage call on ChatDone; got %d", len(api.textSent))
	}
	got := api.textSent[0]
	if got.Text != "Hello! I'm cc, a coding agent…" {
		t.Errorf("text mismatch: got %q", got.Text)
	}
	if got.ChatID != ChatID(q.binding.ChannelChatID) {
		t.Errorf("chat_id mismatch: got %q want %q", got.ChatID, q.binding.ChannelChatID)
	}
	if got.InstallationID.AppID != "cli_test_app" {
		t.Errorf("expected installation app_id propagated; got %q", got.InstallationID.AppID)
	}
	if len(api.sent) != 0 || len(api.patched) != 0 {
		t.Errorf("ChatDone must NOT send / patch any card; got sent=%d patched=%d",
			len(api.sent), len(api.patched))
	}
}

func TestPatcherSendsAgentIssueCommentToFrozenTrigger(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.issueDelivery = db.ChannelIssueDelivery{
		IssueID:          uuidFromString(t, "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"),
		ChannelType:      channelTypeFeishu,
		InstallationID:   q.installation.ID,
		BindingID:        uuidFromString(t, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"),
		ChannelChatID:    "oc_frozen_chat",
		ChatType:         "group",
		ChannelMessageID: pgtype.Text{String: "om_frozen_trigger", Valid: true},
		ChannelSenderID:  pgtype.Text{String: "ou_sender", Valid: true},
		Config:           []byte(`{}`),
	}
	bus := events.New()
	p.Register(bus)

	bus.Publish(events.Event{
		Type: protocol.EventCommentCreated,
		Payload: map[string]any{
			"issue_title": "Notify Mika",
			"comment": map[string]any{
				"id":          "dddddddd-dddd-dddd-dddd-dddddddddddd",
				"issue_id":    "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee",
				"author_type": "agent",
				"author_id":   "aaaa1111-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
				"type":        "comment",
				"content":     "Task finished",
			},
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected one issue comment text send; got %d", len(api.textSent))
	}
	if got, want := api.textSent[0].Text, "【Notify Mika】\nTask finished"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	if got, want := api.textSent[0].ChatID, ChatID("oc_frozen_chat"); got != want {
		t.Errorf("chat_id = %q, want frozen route %q", got, want)
	}
	if got, want := api.textSent[0].ReplyTarget, (ReplyTarget{MessageID: "om_frozen_trigger"}); got != want {
		t.Errorf("reply target = %+v, want frozen trigger %+v", got, want)
	}
	if q.commentMarkCount != 1 || q.commentReleaseCount != 0 {
		t.Errorf("claim result mark=%d release=%d, want mark=1 release=0", q.commentMarkCount, q.commentReleaseCount)
	}
}

func TestPatcherSendsAgentIssueCommentToFrozenTopic(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.issueDelivery = db.ChannelIssueDelivery{
		IssueID:          uuidFromString(t, "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"),
		ChannelType:      channelTypeFeishu,
		InstallationID:   q.installation.ID,
		BindingID:        uuidFromString(t, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"),
		ChannelChatID:    "oc_group:omt_topic",
		ChatType:         "group",
		ChannelMessageID: pgtype.Text{String: "om_topic_trigger", Valid: true},
		ChannelThreadID:  pgtype.Text{String: "omt_topic", Valid: true},
		Config:           []byte(`{"chat_id":"oc_group"}`),
	}
	p.handleEvent(events.Event{
		Type: protocol.EventCommentCreated,
		Payload: map[string]any{
			"comment": map[string]any{
				"id":          "dddddddd-dddd-dddd-dddd-dddddddddddd",
				"issue_id":    "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee",
				"author_type": "agent",
				"author_id":   "aaaa1111-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
				"type":        "comment",
				"content":     "Topic update",
			},
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected one topic comment send; got %d", len(api.textSent))
	}
	if got, want := api.textSent[0].ChatID, ChatID("oc_group"); got != want {
		t.Errorf("chat_id = %q, want real topic chat %q", got, want)
	}
	if got, want := api.textSent[0].ReplyTarget, (ReplyTarget{MessageID: "om_topic_trigger", InThread: true}); got != want {
		t.Errorf("reply target = %+v, want topic reply %+v", got, want)
	}
}

func TestPatcherSkipsIssueCommentFromDifferentAgent(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.issueDelivery = validIssueDelivery(t, q)
	p.handleEvent(events.Event{
		Type: protocol.EventCommentCreated,
		Payload: map[string]any{
			"comment": map[string]any{
				"id":          "dddddddd-dddd-dddd-dddd-dddddddddddd",
				"issue_id":    "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee",
				"author_type": "agent",
				"author_id":   "bbbb2222-bbbb-bbbb-bbbb-bbbbbbbbbbbb",
				"type":        "comment",
				"content":     "Other agent update",
			},
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 0 || len(api.mdCardSent) != 0 {
		t.Fatalf("comment from a different agent was forwarded: text=%d markdown=%d", len(api.textSent), len(api.mdCardSent))
	}
	if q.commentClaimCount != 0 {
		t.Fatalf("comment from a different agent must not be claimed: claims=%d", q.commentClaimCount)
	}
}

func TestPatcherSkipsNonAgentAndNonCommentIssueEvents(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.issueDelivery = db.ChannelIssueDelivery{ChannelType: channelTypeFeishu}
	bus := events.New()
	p.Register(bus)

	for _, comment := range []map[string]any{
		{"author_type": "member", "type": "comment", "content": "human comment"},
		{"author_type": "agent", "type": "system", "content": "status update"},
		{"author_type": "agent", "type": "progress_update", "content": "still working"},
	} {
		comment["id"] = "dddddddd-dddd-dddd-dddd-dddddddddddd"
		comment["issue_id"] = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"
		bus.Publish(events.Event{Type: protocol.EventCommentCreated, Payload: map[string]any{"comment": comment}})
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 0 || q.issueDeliveryLookups != 0 || q.commentClaimCount != 0 {
		t.Fatalf("filtered comments caused outbound work: sends=%d delivery_lookups=%d claims=%d", len(api.textSent), q.issueDeliveryLookups, q.commentClaimCount)
	}
}

func TestPatcherIssueCommentDeliveryFiltersAndDeduplicates(t *testing.T) {
	t.Run("non Feishu issue", func(t *testing.T) {
		p, q, api := newTestPatcher(t)
		q.issueDelivery = db.ChannelIssueDelivery{ChannelType: "slack"}
		publishIssueComment(p)
		if len(api.textSent) != 0 || q.commentClaimCount != 0 {
			t.Fatalf("non Feishu issue should not claim or send: claims=%d sends=%d", q.commentClaimCount, len(api.textSent))
		}
	})

	t.Run("duplicate event", func(t *testing.T) {
		p, q, api := newTestPatcher(t)
		q.issueDelivery = validIssueDelivery(t, q)
		publishIssueComment(p)
		publishIssueComment(p)
		if len(api.textSent) != 1 || q.commentClaimCount != 1 || q.commentMarkCount != 1 {
			t.Fatalf("duplicate event was not idempotent: sends=%d claims=%d marks=%d", len(api.textSent), q.commentClaimCount, q.commentMarkCount)
		}
	})

	t.Run("failed send releases claim", func(t *testing.T) {
		p, q, api := newTestPatcher(t)
		q.issueDelivery = validIssueDelivery(t, q)
		api.textSendErr = errors.New("send failed")
		publishIssueComment(p)
		if q.commentReleaseCount != 1 || q.commentMarkCount != 0 {
			t.Fatalf("failed send claim state: releases=%d marks=%d", q.commentReleaseCount, q.commentMarkCount)
		}
		api.textSendErr = nil
		publishIssueComment(p)
		if len(api.textSent) != 2 || q.commentMarkCount != 1 {
			t.Fatalf("retry after failed send did not proceed: sends=%d marks=%d", len(api.textSent), q.commentMarkCount)
		}
	})
}

func validIssueDelivery(t *testing.T, q *fakePatcherQueries) db.ChannelIssueDelivery {
	t.Helper()
	return db.ChannelIssueDelivery{
		IssueID:          uuidFromString(t, "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"),
		ChannelType:      channelTypeFeishu,
		InstallationID:   q.installation.ID,
		BindingID:        uuidFromString(t, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"),
		ChannelChatID:    "oc_frozen_chat",
		ChatType:         "group",
		ChannelMessageID: pgtype.Text{String: "om_frozen_trigger", Valid: true},
		ChannelSenderID:  pgtype.Text{String: "ou_sender", Valid: true},
		Config:           []byte(`{}`),
	}
}

func publishIssueComment(p *Patcher) {
	p.handleEvent(events.Event{
		Type: protocol.EventCommentCreated,
		Payload: map[string]any{
			"issue_title": "Notify Mika",
			"comment": map[string]any{
				"id":          "dddddddd-dddd-dddd-dddd-dddddddddddd",
				"issue_id":    "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee",
				"author_type": "agent",
				"author_id":   "aaaa1111-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
				"type":        "comment",
				"content":     "Task finished",
			},
		},
	})
}

// TestPatcherRoutesMarkdownReplyToCard pins the two-path chat reply:
// when the agent's body contains markdown syntax, the Patcher MUST
// route to SendMarkdownCard (schema-2.0 interactive card with a
// `tag: "markdown"` body element) so Lark renders the formatting
// instead of leaving raw `**bold**` / `# heading` characters in the
// transcript. Plain prose continues to go through SendTextMessage.
func TestPatcherRoutesMarkdownReplyToCard(t *testing.T) {
	p, q, api := newTestPatcher(t)
	taskID := uuidFromString(t, "ee444444-ee44-ee44-ee44-eeeeeeeeeeee")

	body := "# Summary\n\n- bullet one\n- bullet two\n\n```go\nfunc f() {}\n```\n"
	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload: protocol.ChatDonePayload{
			TaskID:        uuidString(taskID),
			ChatSessionID: uuidString(q.binding.ChatSessionID),
			Content:       body,
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.mdCardSent) != 1 {
		t.Fatalf("expected one SendMarkdownCard call; got %d", len(api.mdCardSent))
	}
	got := api.mdCardSent[0]
	if got.Markdown != body {
		t.Errorf("markdown body must be forwarded verbatim; got %q", got.Markdown)
	}
	if got.ChatID != ChatID(q.binding.ChannelChatID) {
		t.Errorf("chat_id mismatch: got %q want %q", got.ChatID, q.binding.ChannelChatID)
	}
	if len(api.textSent) != 0 {
		t.Errorf("markdown body must NOT also fire SendTextMessage; got %d", len(api.textSent))
	}
	if len(api.sent) != 0 || len(api.patched) != 0 {
		t.Errorf("ChatDone must NOT use legacy card paths; sent=%d patched=%d", len(api.sent), len(api.patched))
	}
}

// TestPatcherRoutesPlainReplyToText is the inverse: a short prose
// reply without any markdown syntax should stay on the cheap
// msg_type=text path so the user sees a normal IM bubble.
func TestPatcherRoutesPlainReplyToText(t *testing.T) {
	p, q, api := newTestPatcher(t)
	taskID := uuidFromString(t, "ee555555-ee55-ee55-ee55-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload: protocol.ChatDonePayload{
			TaskID:        uuidString(taskID),
			ChatSessionID: uuidString(q.binding.ChatSessionID),
			Content:       "Sure, on it.",
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("plain prose must take the text path; got %d text sends", len(api.textSent))
	}
	if len(api.mdCardSent) != 0 {
		t.Errorf("plain prose must NOT wrap in a markdown card; got %d card sends", len(api.mdCardSent))
	}
}

// TestPatcherDropsEmptyChatReply guards the fallback we deliberately
// removed: the previous design rendered "Done." when content was
// empty. Now an empty Content is silently dropped (no text message
// sent at all). Showing nothing is better than showing the misleading
// "Done." fallback, which Bohan reported confused him in the live env.
func TestPatcherDropsEmptyChatReply(t *testing.T) {
	p, q, api := newTestPatcher(t)
	taskID := uuidFromString(t, "ee777777-ee77-ee77-ee77-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload: protocol.ChatDonePayload{
			TaskID:        uuidString(taskID),
			ChatSessionID: uuidString(q.binding.ChatSessionID),
			Content:       "",
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 0 {
		t.Errorf("empty content must drop, not render the Done. fallback; got %d text sends", len(api.textSent))
	}
}

func TestPatcherSkipsWhenNoChatSessionBinding(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.bindingErr = pgx.ErrNoRows

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(uuidFromString(t, "ee222222-ee22-ee22-ee22-eeeeeeeeeeee")),
		ChatSessionID: uuidString(uuidFromString(t, "cc222222-cc22-cc22-cc22-cccccccccccc")),
		Payload: protocol.ChatDonePayload{
			Content: "irrelevant — no binding",
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 0 || len(api.sent) != 0 {
		t.Fatalf("web-only chat sessions must produce no outbound; got text=%d cards=%d",
			len(api.textSent), len(api.sent))
	}
}

// TestPatcherSkipsDirectChatTaskOnBoundSession guards the channel boundary:
// opening a Lark-bound session in the web/mobile UI must not make that direct
// conversation's reply or failure leak back into the external chat. Sealed
// channel tasks own an input batch too, so the discriminator is the
// channel_ingested provenance of the owned batch, not owner presence.
func TestPatcherSkipsDirectChatTaskOnBoundSession(t *testing.T) {
	tests := []struct {
		name      string
		eventType string
		payload   any
	}{
		{
			name:      "completed reply",
			eventType: protocol.EventChatDone,
			payload:   protocol.ChatDonePayload{Content: "web-only answer"},
		},
		{
			name:      "failed run",
			eventType: protocol.EventTaskFailed,
			payload:   map[string]any{"error": "web-only failure"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, q, api := newTestPatcher(t)
			taskID := uuidFromString(t, "ee999999-ee99-ee99-ee99-eeeeeeeeeeee")
			q.task = db.AgentTaskQueue{ChatInputTaskID: taskID}

			p.handleEvent(events.Event{
				Type:          tt.eventType,
				TaskID:        uuidString(taskID),
				ChatSessionID: uuidString(q.binding.ChatSessionID),
				Payload:       tt.payload,
			})

			api.mu.Lock()
			defer api.mu.Unlock()
			if len(api.textSent) != 0 || len(api.mdCardSent) != 0 || len(api.sent) != 0 || len(api.patched) != 0 {
				t.Fatalf("direct task must produce no channel outbound; got text=%d markdown=%d cards=%d patches=%d",
					len(api.textSent), len(api.mdCardSent), len(api.sent), len(api.patched))
			}
		})
	}
}

// TestPatcherFailEventSendsErrorCard verifies the failure path still
// surfaces a card. The visual distinction between a successful reply
// (plain text bubble) and a failure (red header card) is genuinely
// useful — and failures are rare enough that the card chrome isn't
// noisy. One-shot send (no patching of any prior thinking card,
// because there isn't one anymore).
func TestPatcherFailEventSendsErrorCard(t *testing.T) {
	p, q, api := newTestPatcher(t)
	taskID := uuidFromString(t, "ee444444-ee44-ee44-ee44-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventTaskFailed,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload: map[string]any{
			"task_id":         uuidString(taskID),
			"chat_session_id": uuidString(q.binding.ChatSessionID),
			"error":           "boom",
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.sent) != 1 {
		t.Fatalf("fail event must send an error card; got %d card sends", len(api.sent))
	}
	if len(api.patched) != 0 {
		t.Errorf("fail event must NOT patch any card (no prior card lifecycle); got %d patches", len(api.patched))
	}
	if !strings.Contains(api.sent[0].CardJSON, "boom") {
		t.Errorf("error card body should embed the error message; got %s", api.sent[0].CardJSON)
	}
}

func TestPatcherOnlySendsReplyWhenRetrySucceeds(t *testing.T) {
	p, q, api := newTestPatcher(t)
	bus := events.New()
	p.Register(bus)
	session := uuidString(q.binding.ChatSessionID)
	bus.Publish(events.Event{
		Type:          protocol.EventTaskFailed,
		TaskID:        "ee444444-ee44-ee44-ee44-eeeeeeeeeeee",
		ChatSessionID: session,
		Payload:       map[string]any{"retry_pending": true},
	})
	retryID := "ee555555-ee55-ee55-ee55-eeeeeeeeeeee"
	bus.Publish(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        retryID,
		ChatSessionID: session,
		Payload:       protocol.ChatDonePayload{TaskID: retryID, ChatSessionID: session, Content: "Ready."},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.sent) != 0 {
		t.Errorf("sent %d error cards while a retry was pending", len(api.sent))
	}
	if len(api.textSent) != 1 || api.textSent[0].Text != "Ready." {
		t.Errorf("text sends = %v, want one reply from the retry", api.textSent)
	}
}

func TestPatcherSwallowsInstallationLoadErrors(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.installationErr = errors.New("db down")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(uuidFromString(t, "ee555555-ee55-ee55-ee55-eeeeeeeeeeee")),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload: protocol.ChatDonePayload{
			Content: "would-be reply",
		},
	})

	// The patcher logs but never panics; no outbound.
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 0 || len(api.sent) != 0 {
		t.Fatalf("DB failure must not produce outbound; got text=%d cards=%d",
			len(api.textSent), len(api.sent))
	}
}

// TestPatcherIgnoresEventTaskCompletedForChatTasks pins the no-extra-send
// invariant. TaskService publishes ChatDone (with content) immediately
// before TaskCompleted (without content) for every chat task. The
// Patcher must NOT react to TaskCompleted — doing so would either
// re-send the same text reply (duplicate bubble) or send the "Done."
// fallback (the original bug Bohan reported). The fix is to leave
// EventTaskCompleted unsubscribed; this test asserts exactly one
// outbound text message from the sequence.
func TestPatcherIgnoresEventTaskCompletedForChatTasks(t *testing.T) {
	p, q, api := newTestPatcher(t)
	taskID := uuidFromString(t, "ee666666-ee66-ee66-ee66-eeeeeeeeeeee")

	// Step 1: ChatDone arrives with the real agent reply. Plain text
	// is sent to Lark.
	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload: protocol.ChatDonePayload{
			TaskID:        uuidString(taskID),
			ChatSessionID: uuidString(q.binding.ChatSessionID),
			Content:       "Hello! I'm cc, a coding agent…",
		},
	})

	// Step 2: TaskCompleted fires immediately after with no content.
	// The Patcher MUST NOT send a second message — neither a
	// duplicate of the reply nor the "Done." fallback.
	p.handleEvent(events.Event{
		Type:          protocol.EventTaskCompleted,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload: map[string]any{
			"task_id":         uuidString(taskID),
			"chat_session_id": uuidString(q.binding.ChatSessionID),
			"status":          "completed",
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("exactly one text send expected (ChatDone); EventTaskCompleted must be ignored. Got %d sends", len(api.textSent))
	}
	if api.textSent[0].Text != "Hello! I'm cc, a coding agent…" {
		t.Errorf("text content mismatch; got %q", api.textSent[0].Text)
	}
	if len(api.sent) != 0 || len(api.patched) != 0 {
		t.Errorf("no card outbound expected on the success path; got sent=%d patched=%d",
			len(api.sent), len(api.patched))
	}
}

// TestDefaultRendererConfigCarriesUpdateMulti pins the streaming-card
// contract: Lark refuses PatchInteractiveCard on a card whose config
// does not declare update_multi=true. Since the Patcher's whole
// raison d'être is to send a thinking card and then patch it forward
// to streaming/final/error, ANY kind missing update_multi would make
// the patch silently no-op against Lark while the local DB row still
// flips. Hence the assertion covers every kind, not just the final
// patched kinds.
func TestDefaultRendererConfigCarriesUpdateMulti(t *testing.T) {
	r := NewDefaultRenderer()
	for _, kind := range []CardKind{CardKindThinking, CardKindRunning, CardKindFinal, CardKindError} {
		t.Run(string(kind), func(t *testing.T) {
			out, err := r.Render(RenderInput{Kind: kind, Content: "x", ErrorMessage: "y"})
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			var doc map[string]any
			if err := json.Unmarshal([]byte(out.JSON), &doc); err != nil {
				t.Fatalf("decode card json: %v", err)
			}
			cfg, ok := doc["config"].(map[string]any)
			if !ok {
				t.Fatalf("missing config block: %v", doc)
			}
			if v, _ := cfg["update_multi"].(bool); !v {
				t.Errorf("config.update_multi must be true so subsequent patches apply; got %v", cfg)
			}
			if v, _ := cfg["wide_screen_mode"].(bool); !v {
				t.Errorf("config.wide_screen_mode regression: %v", cfg)
			}
		})
	}
}

// TestPatcherRepliesInThreadWhenTriggerWasInThread pins the core
// behavior of this feature: when the chat binding's most-recent trigger
// lived inside a Lark topic (last_lark_thread_id set), the agent reply
// is routed through the reply endpoint targeting that message with
// reply_in_thread=true, so it lands inside the 话题 instead of the group.
func TestPatcherRepliesInThreadWhenTriggerWasInThread(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.binding.LastMessageID = pgtype.Text{String: "om_trigger", Valid: true}
	q.binding.LastThreadID = pgtype.Text{String: "omt_topic", Valid: true}
	taskID := uuidFromString(t, "ee666666-ee66-ee66-ee66-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "in-thread reply"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected one text send; got %d", len(api.textSent))
	}
	got := api.textSent[0].ReplyTarget
	if got.MessageID != "om_trigger" || !got.InThread {
		t.Errorf("expected thread reply target {om_trigger, InThread:true}; got %+v", got)
	}
}

// TestPatcherTopicSessionSendsToRealChatID pins the composite-key outbound
// contract: a per-topic session stores "chat:thread" as channel_chat_id (the
// isolation key), so the send target MUST come from the binding config's real
// chat id — the raw key is not a valid Lark chat id.
func TestPatcherTopicSessionSendsToRealChatID(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.binding.ChannelChatID = "oc_test_chat:omt_topic1"
	q.binding.Config = []byte(`{"chat_id":"oc_test_chat"}`)
	q.binding.ChatType = "group"
	q.binding.LastMessageID = pgtype.Text{String: "om_trigger", Valid: true}
	q.binding.LastThreadID = pgtype.Text{String: "omt_topic1", Valid: true}
	taskID := uuidFromString(t, "eeaaaaaa-eeaa-eeaa-eeaa-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "topic reply"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected one text send; got %d", len(api.textSent))
	}
	got := api.textSent[0]
	if got.ChatID != "oc_test_chat" {
		t.Errorf("chat_id = %q, want the real chat id from binding config", got.ChatID)
	}
	if got.ReplyTarget.MessageID != "om_trigger" || !got.ReplyTarget.InThread {
		t.Errorf("expected thread reply target {om_trigger, InThread:true}; got %+v", got.ReplyTarget)
	}
}

// TestPatcherLegacyBindingFallsBackToKey pins backward compatibility: rows
// created before topic isolation have the raw chat id as the key and "{}" as
// config — the send target must stay the key itself.
func TestPatcherLegacyBindingFallsBackToKey(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.binding.Config = []byte(`{}`)
	taskID := uuidFromString(t, "eebbbbbb-eebb-eebb-eebb-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "legacy reply"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected one text send; got %d", len(api.textSent))
	}
	if got := api.textSent[0].ChatID; got != "oc_test_chat" {
		t.Errorf("chat_id = %q, want the raw binding key for legacy rows", got)
	}
}

// TestPatcherRepliesNativelyInOrdinaryGroup pins the #8234 fix: an
// ordinary group trigger (last_lark_message_id present, NO
// last_lark_thread_id) now replies natively to that message instead of
// posting a standalone chat-level message — but reply_in_thread stays
// false, because there is no topic to stay inside.
func TestPatcherRepliesNativelyInOrdinaryGroup(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.binding.ChatType = string(ChatTypeGroup)
	q.binding.LastMessageID = pgtype.Text{String: "om_trigger", Valid: true}
	taskID := uuidFromString(t, "ee777777-ee77-ee77-ee77-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "plain reply"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected one text send; got %d", len(api.textSent))
	}
	got := api.textSent[0].ReplyTarget
	if got.MessageID != "om_trigger" {
		t.Errorf("ordinary group reply must target the trigger message; got %+v", got)
	}
	if got.InThread {
		t.Errorf("no thread id on the trigger, so reply_in_thread must be false; got %+v", got)
	}
}

// TestPatcherSendsToChatWithoutTriggerMessage covers the one case that
// still has nothing to reply to: a binding with no last_lark_message_id
// at all (pre-#8234 rows, or a session whose trigger was never
// recorded). ReplyTarget stays empty and the send goes to the chat by
// chat_id.
func TestPatcherSendsToChatWithoutTriggerMessage(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.binding.ChatType = string(ChatTypeGroup)
	q.binding.LastMessageID = pgtype.Text{}
	q.binding.LastThreadID = pgtype.Text{}
	taskID := uuidFromString(t, "ee779999-ee77-ee77-ee77-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "plain reply"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected one text send; got %d", len(api.textSent))
	}
	if api.textSent[0].ReplyTarget.IsSet() {
		t.Errorf("no trigger message id means chat-level send; got %+v",
			api.textSent[0].ReplyTarget)
	}
	if api.textSent[0].ChatID != "oc_test_chat" {
		t.Errorf("chat_id = %q, want the binding chat", api.textSent[0].ChatID)
	}
}

// TestPatcherThreadReplyMarkdownRoutesToThread verifies the markdown
// card path also threads when the trigger was in a topic.
func TestPatcherThreadReplyMarkdownRoutesToThread(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.binding.LastMessageID = pgtype.Text{String: "om_trigger", Valid: true}
	q.binding.LastThreadID = pgtype.Text{String: "omt_topic", Valid: true}
	taskID := uuidFromString(t, "ee888888-ee88-ee88-ee88-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "# heading\n- bullet"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.mdCardSent) != 1 {
		t.Fatalf("expected one markdown card send; got %d", len(api.mdCardSent))
	}
	got := api.mdCardSent[0].ReplyTarget
	if got.MessageID != "om_trigger" || !got.InThread {
		t.Errorf("expected markdown thread reply target {om_trigger, InThread:true}; got %+v", got)
	}
}

// TestPatcherThreadReplyFallsBackToChatLevel verifies that when a
// threaded send fails with a classified "topic cannot receive this
// reply" Lark error (e.g. the trigger message was recalled or the topic
// was aggregated), the patcher retries once at the chat level so the
// agent's reply is never silently lost.
func TestPatcherThreadReplyFallsBackToChatLevel(t *testing.T) {
	p, q, api := newTestPatcher(t)
	api.threadReplyErr = errThreadReplyClassified
	q.binding.LastMessageID = pgtype.Text{String: "om_trigger", Valid: true}
	q.binding.LastThreadID = pgtype.Text{String: "omt_topic", Valid: true}
	taskID := uuidFromString(t, "ee999999-ee99-ee99-ee99-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "reply that must survive"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 2 {
		t.Fatalf("expected two text sends (thread attempt + chat-level fallback); got %d", len(api.textSent))
	}
	if !api.textSent[0].ReplyTarget.IsSet() {
		t.Errorf("first attempt should be the thread reply; got %+v", api.textSent[0].ReplyTarget)
	}
	if api.textSent[1].ReplyTarget.IsSet() {
		t.Errorf("fallback attempt must be chat-level (empty ReplyTarget); got %+v", api.textSent[1].ReplyTarget)
	}
}

// TestPatcherThreadReplyDoesNotFallBackOnAmbiguousError verifies that a
// non-classified failure (transport error, 5xx, timeout, rate limit)
// from the threaded send is NOT retried at chat level: a blind retry
// could duplicate the reply or leak a thread-only reply into the group.
func TestPatcherThreadReplyDoesNotFallBackOnAmbiguousError(t *testing.T) {
	p, q, api := newTestPatcher(t)
	api.threadReplyErr = errThreadReplyTransport
	q.binding.LastMessageID = pgtype.Text{String: "om_trigger", Valid: true}
	q.binding.LastThreadID = pgtype.Text{String: "omt_topic", Valid: true}
	taskID := uuidFromString(t, "ee888888-ee88-ee88-ee88-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "reply that must not duplicate"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected a single thread attempt with no chat-level fallback; got %d sends", len(api.textSent))
	}
	if !api.textSent[0].ReplyTarget.IsSet() {
		t.Errorf("the single attempt should be the thread reply; got %+v", api.textSent[0].ReplyTarget)
	}
}

// A cancelled run publishes neither chat-done nor task-failed, so the Patcher's
// bus subscription is the only thing that can ever take the Typing badge off
// the user's message.
//
// Two things are pinned here, and each one alone would let the bug through.
//
// The event is published on a real bus rather than handed to handleEvent, which
// is what every sibling test in this file does. handleEvent runs identically
// whether or not the Patcher subscribed to task:cancelled, so a test written
// that way passes with Register reverted.
//
// And the cancelled task is given the shape the production report had: it owns
// an input batch (ChatInputTaskID set) that holds no channel-ingested message,
// so TaskInputIsChannelIngested answers false. That gate exists to keep a web
// run's reply out of the Lark room; a clear placed behind it is skipped on
// exactly the cancel that motivated the fix.
func TestPatcherClearsTypingOnTaskCancelled(t *testing.T) {
	p, q, api := newTestPatcher(t)
	typingAPI := &fakeTypingAPIClient{addReturn: "reaction-123"}
	typing := NewTypingIndicatorManager(typingAPI, fakeTypingCreds{secret: "shh"},
		&fakeTypingQueries{binding: q.binding, installation: q.installation}, newDiscardLogger())
	p.SetTypingIndicatorManager(typing)

	bus := events.New()
	p.Register(bus)

	typing.Add(context.Background(), q.installation, q.binding.ChatSessionID, "om_trigger", "", q.binding.ChatSessionID)
	if len(typingAPI.addCalled) != 1 {
		t.Fatalf("setup: expected the Typing reaction to be added, got %d", len(typingAPI.addCalled))
	}

	taskID := uuidFromString(t, "ee999999-ee99-ee99-ee99-eeeeeeeeeeee")
	q.task = db.AgentTaskQueue{ChatInputTaskID: taskID}
	q.taskChannelIngested = false

	// The shape a cancel is published with: ids on the envelope
	// and in the payload map, status "cancelled", and no content of any kind.
	bus.Publish(events.Event{
		Type:          protocol.EventTaskCancelled,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload: map[string]any{
			"task_id":         uuidString(taskID),
			"chat_session_id": uuidString(q.binding.ChatSessionID),
			"status":          "cancelled",
		},
	})

	if len(typingAPI.deleteCalled) != 1 {
		t.Fatalf("the run was cancelled and the Typing reaction is still on om_trigger — "+
			"the user is watching a typing indicator spin for an answer nobody is "+
			"producing (delete calls: %d)", len(typingAPI.deleteCalled))
	}
	if typingAPI.deleteCalled[0].messageID != "om_trigger" || typingAPI.deleteCalled[0].reactionID != "reaction-123" {
		t.Errorf("cleared the wrong reaction: %+v", typingAPI.deleteCalled[0])
	}

	// A cancellation has no answer to deliver: nothing may be posted into the chat.
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.sent) != 0 || len(api.textSent) != 0 || len(api.patched) != 0 {
		t.Errorf("a cancelled run must post nothing; sent=%d textSent=%d patched=%d",
			len(api.sent), len(api.textSent), len(api.patched))
	}
}

// Deleting a chat session cancels its queued turns and deletes the Lark binding
// in one transaction, then broadcasts the cancels after that transaction
// commits. By the time the Patcher sees them the binding row is gone, so every
// step that reads it — the Patcher's own lookup and the credential resolution
// inside Clear — answers "no such session" for a badge that is still on screen.
// Deleting a conversation must not leave a Typing badge behind on the message
// that started it.
func TestPatcherClearsTypingAfterSessionDeleteRemovedTheBinding(t *testing.T) {
	p, q, api := newTestPatcher(t)
	typingQueries := &fakeTypingQueries{
		installation: q.installation,
		bindingErr:   pgx.ErrNoRows,
	}
	typingAPI := &fakeTypingAPIClient{addReturn: "reaction-456"}
	typing := NewTypingIndicatorManager(typingAPI, fakeTypingCreds{secret: "shh"},
		typingQueries, newDiscardLogger())
	p.SetTypingIndicatorManager(typing)

	bus := events.New()
	p.Register(bus)

	sessionID := q.binding.ChatSessionID
	typing.Add(context.Background(), q.installation, sessionID, "om_trigger", "", sessionID)
	if len(typingAPI.addCalled) != 1 {
		t.Fatalf("setup: expected the Typing reaction to be added, got %d", len(typingAPI.addCalled))
	}

	// The session and its binding are deleted; the cancel is broadcast after.
	q.binding = ChatSessionBinding{}
	q.bindingErr = pgx.ErrNoRows

	taskID := uuidFromString(t, "ee888888-ee88-ee88-ee88-eeeeeeeeeeee")
	q.task = db.AgentTaskQueue{ChatInputTaskID: taskID}
	q.taskChannelIngested = true
	bus.Publish(events.Event{
		Type:          protocol.EventTaskCancelled,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(sessionID),
		Payload: map[string]any{
			"task_id":         uuidString(taskID),
			"chat_session_id": uuidString(sessionID),
			"status":          "cancelled",
		},
	})

	if len(typingAPI.deleteCalled) != 1 {
		t.Fatalf("the session was deleted and the Typing reaction is still on om_trigger — "+
			"deleting a conversation left a processing badge on the message that "+
			"started it (delete calls: %d)", len(typingAPI.deleteCalled))
	}
	if typingAPI.deleteCalled[0].messageID != "om_trigger" || typingAPI.deleteCalled[0].reactionID != "reaction-456" {
		t.Errorf("cleared the wrong reaction: %+v", typingAPI.deleteCalled[0])
	}

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.sent) != 0 || len(api.textSent) != 0 || len(api.patched) != 0 {
		t.Errorf("a cancelled run must post nothing; sent=%d textSent=%d patched=%d",
			len(api.sent), len(api.textSent), len(api.patched))
	}
}

// ---- the stateless sweep: restart- and replica-proof clearing ----

// The in-memory state lives and dies with the process that ran Add. A restart
// between the question and the answer — or a second replica handling the
// completion event — empties the map while the badge is still on screen, and
// the reply that follows clears nothing. The sweep closes that hole: it finds
// the Typing reaction through Lark alone, on the trigger message the delivery
// row froze, so the reply landing is enough to take the badge off.
func TestPatcherSweepsTypingOnChatDoneAfterRestartEmptiedTheState(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.binding.LastMessageID = pgtype.Text{String: "om_trigger", Valid: true}
	taskID := uuidFromString(t, "ee777777-ee77-ee77-ee77-eeeeeeeeeeee")
	q.task = db.AgentTaskQueue{ChatInputTaskID: taskID}
	q.taskChannelIngested = true

	// A fresh manager: no Add ever ran in this process, the map is empty.
	typingAPI := &fakeTypingAPIClient{
		listReturn: []MessageReaction{
			{ReactionID: "r-stale", OperatorType: "app", OperatorID: "cli_test_app", EmojiType: typingEmoji},
		},
	}
	typing := NewTypingIndicatorManager(typingAPI, fakeTypingCreds{secret: "shh"},
		&fakeTypingQueries{binding: q.binding, installation: q.installation}, newDiscardLogger())
	p.SetTypingIndicatorManager(typing)

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "the reply arrived"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("the reply itself must still go out; textSent=%d", len(api.textSent))
	}
	if len(typingAPI.listCalled) != 1 || typingAPI.listCalled[0] != "om_trigger" {
		t.Fatalf("the trigger message's reactions were not listed; lists=%v", typingAPI.listCalled)
	}
	if len(typingAPI.deleteCalled) != 1 ||
		typingAPI.deleteCalled[0].messageID != "om_trigger" ||
		typingAPI.deleteCalled[0].reactionID != "r-stale" {
		t.Fatalf("the reply arrived but the Typing badge is still on om_trigger — "+
			"the user sees a processing spinner under an answered question "+
			"(deletes=%+v)", typingAPI.deleteCalled)
	}
}

// The same hole on the cancellation path: a user pressing cancel on another
// replica (or after a restart) must still take the badge off, through the
// delivery row's frozen trigger message.
func TestPatcherSweepsTypingOnTaskCancelledThroughTheDeliveryRow(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.binding.LastMessageID = pgtype.Text{String: "om_trigger", Valid: true}
	taskID := uuidFromString(t, "ee666666-ee66-ee66-ee66-eeeeeeeeeeee")
	q.task = db.AgentTaskQueue{ChatInputTaskID: taskID}
	q.taskChannelIngested = false

	typingAPI := &fakeTypingAPIClient{
		listReturn: []MessageReaction{
			{ReactionID: "r-stale", OperatorType: "app", OperatorID: "cli_test_app", EmojiType: typingEmoji},
		},
	}
	typing := NewTypingIndicatorManager(typingAPI, fakeTypingCreds{secret: "shh"},
		&fakeTypingQueries{binding: q.binding, installation: q.installation}, newDiscardLogger())
	p.SetTypingIndicatorManager(typing)

	p.handleEvent(events.Event{
		Type:          protocol.EventTaskCancelled,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload: map[string]any{
			"task_id":         uuidString(taskID),
			"chat_session_id": uuidString(q.binding.ChatSessionID),
			"status":          "cancelled",
		},
	})

	if len(typingAPI.deleteCalled) != 1 || typingAPI.deleteCalled[0].reactionID != "r-stale" {
		t.Fatalf("the run was cancelled with no state on file and the badge stayed on "+
			"om_trigger; deletes=%+v", typingAPI.deleteCalled)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.sent) != 0 || len(api.textSent) != 0 || len(api.patched) != 0 {
		t.Errorf("a cancelled run must post nothing; sent=%d textSent=%d patched=%d",
			len(api.sent), len(api.textSent), len(api.patched))
	}
}

// A web-UI turn shares the session with Lark turns but delivers nothing to
// Lark, so its early return sits before the send path. The in-memory clear
// must run on the way out anyway: it is the only thing that can take a badge
// off in this process, and skipping it lets a stranded badge ride until some
// later Lark turn.
func TestPatcherClearsTypingStateWhenTaskIsNotChannelIngested(t *testing.T) {
	p, q, api := newTestPatcher(t)
	taskID := uuidFromString(t, "ee555555-ee55-ee55-ee55-eeeeeeeeeeee")
	q.task = db.AgentTaskQueue{ChatInputTaskID: taskID}
	q.taskChannelIngested = false

	typingAPI := &fakeTypingAPIClient{addReturn: "reaction-web-turn"}
	typing := NewTypingIndicatorManager(typingAPI, fakeTypingCreds{secret: "shh"},
		&fakeTypingQueries{binding: q.binding, installation: q.installation}, newDiscardLogger())
	p.SetTypingIndicatorManager(typing)

	typing.Add(context.Background(), q.installation, q.binding.ChatSessionID, "om_earlier_turn", "", q.binding.ChatSessionID)
	if len(typingAPI.addCalled) != 1 {
		t.Fatalf("setup: expected the Typing reaction to be added, got %d", len(typingAPI.addCalled))
	}

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "answered in Multica only"},
	})

	if len(typingAPI.deleteCalled) != 1 || typingAPI.deleteCalled[0].reactionID != "reaction-web-turn" {
		t.Fatalf("a web-UI turn on a Lark-bound session skipped the clear; deletes=%+v",
			typingAPI.deleteCalled)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.sent) != 0 || len(api.textSent) != 0 || len(api.patched) != 0 {
		t.Errorf("a non-channel-ingested turn must not deliver to Lark; sent=%d textSent=%d patched=%d",
			len(api.sent), len(api.textSent), len(api.patched))
	}
}

// ---- native @-mention of the triggering member (#8234) ----

// groupPatcherWithSender wires the shared setup for the mention tests: a
// group binding, a trigger message to reply to, and the channel-native
// sender frozen alongside it.
func groupPatcherWithSender(t *testing.T, senderOpenID string) (*Patcher, *fakePatcherQueries, *fakeAPIClient) {
	t.Helper()
	p, q, api := newTestPatcher(t)
	q.binding.ChatType = string(ChatTypeGroup)
	q.binding.LastMessageID = pgtype.Text{String: "om_trigger", Valid: true}
	if senderOpenID != "" {
		q.binding.LastSenderID = pgtype.Text{String: senderOpenID, Valid: true}
	}
	return p, q, api
}

// TestPatcherMentionsSenderInTextReply is the core of the mention half of
// #8234: the member who @-mentioned the bot is rendered as a native Feishu
// mention (which notifies them), built from the open_id frozen with the
// trigger — never from an "@name" in the agent's prose.
func TestPatcherMentionsSenderInTextReply(t *testing.T) {
	p, q, api := groupPatcherWithSender(t, "ou_member_1")
	taskID := uuidFromString(t, "ee991111-ee99-ee99-ee99-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "plain reply"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected one text send; got %d", len(api.textSent))
	}
	want := `<at user_id="ou_member_1"></at> plain reply`
	if got := api.textSent[0].Text; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	if api.textSent[0].ReplyTarget.MessageID != "om_trigger" {
		t.Errorf("reply target = %+v, want the trigger message", api.textSent[0].ReplyTarget)
	}
}

// TestPatcherMentionsSenderInMarkdownCard pins the second wire shape: a
// markdown answer goes out as a schema-2.0 card, where the same mention is
// spelled `<at id=...>`. Using the text spelling here would leave raw markup
// visible in the card.
func TestPatcherMentionsSenderInMarkdownCard(t *testing.T) {
	p, q, api := groupPatcherWithSender(t, "ou_member_2")
	taskID := uuidFromString(t, "ee992222-ee99-ee99-ee99-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "# heading\n- bullet"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.mdCardSent) != 1 {
		t.Fatalf("expected one markdown card send; got %d", len(api.mdCardSent))
	}
	want := "<at id=ou_member_2></at> # heading\n- bullet"
	if got := api.mdCardSent[0].Markdown; got != want {
		t.Errorf("markdown = %q, want %q", got, want)
	}
}

// TestPatcherSendsWithoutMentionWhenSenderUnknown covers the degradation the
// issue asks for explicitly, and the pre-migration rows that carry no frozen
// sender: the answer still goes out, just unmentioned. It must never fall
// back to guessing some other member.
func TestPatcherSendsWithoutMentionWhenSenderUnknown(t *testing.T) {
	p, q, api := groupPatcherWithSender(t, "")
	taskID := uuidFromString(t, "ee993333-ee99-ee99-ee99-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "plain reply"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected one text send; got %d", len(api.textSent))
	}
	if got := api.textSent[0].Text; got != "plain reply" {
		t.Errorf("unknown sender must send the body unchanged; got %q", got)
	}
}

// TestPatcherDoesNotMentionInP2P keeps 1:1 chats quiet: the member is the
// only other participant and already gets a normal message notification, so
// a mention there is noise.
func TestPatcherDoesNotMentionInP2P(t *testing.T) {
	p, q, api := groupPatcherWithSender(t, "ou_member_5")
	q.binding.ChatType = string(ChatTypeP2P)
	taskID := uuidFromString(t, "ee995555-ee99-ee99-ee99-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "plain reply"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if got := api.textSent[0].Text; got != "plain reply" {
		t.Errorf("p2p reply must carry no mention; got %q", got)
	}
}

// deliveryWithTrigger builds the frozen per-task snapshot the Patcher reads:
// one task's own trigger message and the account that sent it.
func deliveryWithTrigger(binding ChatSessionBinding, messageID, senderOpenID string) db.ChannelTaskDelivery {
	return db.ChannelTaskDelivery{
		BindingID: binding.ID, InstallationID: binding.InstallationID,
		ChannelType: channelTypeFeishu, ChannelChatID: binding.ChannelChatID,
		ChatType:         binding.ChatType,
		ChannelMessageID: pgtype.Text{String: messageID, Valid: true},
		ChannelSenderID:  pgtype.Text{String: senderOpenID, Valid: true},
		Config:           binding.Config,
	}
}

// TestPatcherMentionsEachTaskOwnSender is the cross-mention guard. Two
// members each trigger a run in the same group and the runs finish in the
// reverse order. Because both the reply target and the mention come from the
// snapshot frozen on each task — not from whoever spoke in the chat most
// recently — each answer quotes and mentions the member who actually asked.
func TestPatcherMentionsEachTaskOwnSender(t *testing.T) {
	p, q, api := groupPatcherWithSender(t, "ou_alice")
	aliceTask := uuidFromString(t, "ee996666-ee99-ee99-ee99-eeeeeeeeeeee")
	bobTask := uuidFromString(t, "ee997777-ee99-ee99-ee99-eeeeeeeeeeee")
	q.deliveriesByTask = map[string]db.ChannelTaskDelivery{
		uuidString(aliceTask): deliveryWithTrigger(q.binding, "om_alice_msg", "ou_alice"),
		uuidString(bobTask):   deliveryWithTrigger(q.binding, "om_bob_msg", "ou_bob"),
	}

	// Bob asked second but his run finishes first.
	for _, taskID := range []pgtype.UUID{bobTask, aliceTask} {
		p.handleEvent(events.Event{
			Type:          protocol.EventChatDone,
			TaskID:        uuidString(taskID),
			ChatSessionID: uuidString(q.binding.ChatSessionID),
			Payload:       protocol.ChatDonePayload{Content: "answer"},
		})
	}

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 2 {
		t.Fatalf("expected two text sends; got %d", len(api.textSent))
	}
	wantText := []string{`<at user_id="ou_bob"></at> answer`, `<at user_id="ou_alice"></at> answer`}
	wantReplyTo := []string{"om_bob_msg", "om_alice_msg"}
	for i := range wantText {
		if got := api.textSent[i].Text; got != wantText[i] {
			t.Errorf("send[%d] text = %q, want %q", i, got, wantText[i])
		}
		if got := api.textSent[i].ReplyTarget.MessageID; got != wantReplyTo[i] {
			t.Errorf("send[%d] reply target = %q, want %q", i, got, wantReplyTo[i])
		}
	}
}

// TestPatcherMentionsTriggeringAccountNotSiblingIdentity is the regression
// for the identity bug the first cut of #8234 shipped with. That version
// resolved the mention by looking the sender back up from the task's Multica
// member, which is unsound: channel_user_binding is unique on
// (installation_id, channel_user_id) but NOT on (installation_id,
// multica_user_id), so one member can legitimately hold two open_ids on one
// installation — the redeem path plain-INSERTs the second — and a
// member-keyed lookup is then free to return either.
//
// Here both accounts belong to the same Multica member and the SECOND one
// triggers the run. The reply must mention the account that sent the
// message, not its sibling identity. Reading the frozen sender is what makes
// the member's other open_id unreachable from this path.
func TestPatcherMentionsTriggeringAccountNotSiblingIdentity(t *testing.T) {
	member := uuidFromString(t, "dddd8888-dddd-dddd-dddd-dddddddddddd")
	p, q, api := groupPatcherWithSender(t, "ou_personal_account")
	taskID := uuidFromString(t, "ee998888-ee99-ee99-ee99-eeeeeeeeeeee")

	// One member, two bound Feishu accounts on this installation. The task
	// records only the shared Multica user, so the member alone cannot say
	// which account spoke.
	q.task = db.AgentTaskQueue{InitiatorUserID: member}
	q.deliveriesByTask = map[string]db.ChannelTaskDelivery{
		uuidString(taskID): deliveryWithTrigger(q.binding, "om_trigger", "ou_work_account"),
	}

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "answer"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected one text send; got %d", len(api.textSent))
	}
	want := `<at user_id="ou_work_account"></at> answer`
	if got := api.textSent[0].Text; got != want {
		t.Errorf("text = %q, want %q — the mention must name the account that sent the trigger", got, want)
	}
}

// TestPatcherSkipsTopicReplyWithoutTrigger is the leak guard. A
// topic-isolated session whose task carries no trigger message has no way
// into the topic — Lark can only reply into one — and outboundChatID would
// resolve the composite key to the PARENT group. Posting there is not a
// degraded reply, it is the member's topic conversation appearing in front
// of the whole group, so the Patcher must send nothing at all.
func TestPatcherSkipsTopicReplyWithoutTrigger(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.binding.ChatType = string(ChatTypeGroup)
	q.binding.ChannelChatID = "oc_test_chat:omt_topic1"
	q.binding.Config = []byte(`{"chat_id":"oc_test_chat"}`)
	// Pre-migration generation: the trigger snapshot is empty, so there is no
	// message to reply into the topic with.
	q.binding.LastMessageID = pgtype.Text{}
	q.binding.LastThreadID = pgtype.Text{}
	taskID := uuidFromString(t, "eeccdddd-eecc-eecc-eecc-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "answer for the topic"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 0 || len(api.mdCardSent) != 0 || len(api.sent) != 0 {
		t.Errorf("a topic reply with no trigger must not reach the parent group; text=%d md=%d card=%d",
			len(api.textSent), len(api.mdCardSent), len(api.sent))
	}
}

// TestPatcherSkipsTopicErrorCardWithoutTrigger covers the same leak on the
// failure path: an error card names the run and its agent, so it must not
// surface in the parent group either.
func TestPatcherSkipsTopicErrorCardWithoutTrigger(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.binding.ChatType = string(ChatTypeGroup)
	q.binding.ChannelChatID = "oc_test_chat:omt_topic1"
	q.binding.Config = []byte(`{"chat_id":"oc_test_chat"}`)
	q.binding.LastMessageID = pgtype.Text{}
	q.binding.LastThreadID = pgtype.Text{}
	taskID := uuidFromString(t, "eecceeee-eecc-eecc-eecc-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventTaskFailed,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       map[string]any{"error": "boom"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.sent) != 0 || len(api.textSent) != 0 {
		t.Errorf("a topic error card with no trigger must not reach the parent group; card=%d text=%d",
			len(api.sent), len(api.textSent))
	}
}

// TestPatcherStillRepliesInOrdinaryGroupWithoutTrigger is the boundary: the
// guard is about topics only. An ordinary group has no isolation to breach —
// the chat-level send lands in the very chat the session belongs to — so a
// missing trigger degrades to an unquoted, unmentioned reply, not silence.
func TestPatcherStillRepliesInOrdinaryGroupWithoutTrigger(t *testing.T) {
	p, q, api := newTestPatcher(t)
	q.binding.ChatType = string(ChatTypeGroup)
	q.binding.LastMessageID = pgtype.Text{}
	q.binding.LastThreadID = pgtype.Text{}
	taskID := uuidFromString(t, "eeccffff-eecc-eecc-eecc-eeeeeeeeeeee")

	p.handleEvent(events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        uuidString(taskID),
		ChatSessionID: uuidString(q.binding.ChatSessionID),
		Payload:       protocol.ChatDonePayload{Content: "plain reply"},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.textSent) != 1 {
		t.Fatalf("expected one text send; got %d", len(api.textSent))
	}
	if api.textSent[0].ChatID != "oc_test_chat" {
		t.Errorf("chat_id = %q, want the session's own chat", api.textSent[0].ChatID)
	}
	if got := api.textSent[0].Text; got != "plain reply" {
		t.Errorf("text = %q, want the body unchanged", got)
	}
}
