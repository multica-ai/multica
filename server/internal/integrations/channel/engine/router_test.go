package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ---- fakes ----

type fakeInstaller struct {
	inst ResolvedInstallation
	err  error
}

func (f *fakeInstaller) ResolveInstallation(_ context.Context, _ channel.InboundMessage) (ResolvedInstallation, error) {
	return f.inst, f.err
}

type fakeIdentity struct {
	id  ResolvedIdentity
	err error
}

func (f *fakeIdentity) ResolveSender(_ context.Context, _ ResolvedInstallation, _ channel.InboundMessage) (ResolvedIdentity, error) {
	return f.id, f.err
}

type fakeDedup struct {
	mu         sync.Mutex
	token      pgtype.UUID
	claimErr   error
	respectCtx bool
	releaseErr error
	markCalls  int
	relCalls   int
	claimCalls int
}

func (f *fakeDedup) Claim(_ context.Context, _ pgtype.UUID, _ string) (pgtype.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claimCalls++
	if f.claimErr != nil {
		return pgtype.UUID{}, f.claimErr
	}
	return f.token, nil
}
func (f *fakeDedup) Mark(_ context.Context, _ pgtype.UUID, _ string, _ pgtype.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.markCalls++
	return nil
}
func (f *fakeDedup) Release(ctx context.Context, _ pgtype.UUID, _ string, _ pgtype.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.respectCtx && ctx.Err() != nil {
		f.releaseErr = ctx.Err()
		return ctx.Err()
	}
	f.relCalls++
	return nil
}
func (f *fakeDedup) marks() int    { f.mu.Lock(); defer f.mu.Unlock(); return f.markCalls }
func (f *fakeDedup) releases() int { f.mu.Lock(); defer f.mu.Unlock(); return f.relCalls }
func (f *fakeDedup) releaseError() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.releaseErr
}

type fakeBinder struct {
	mu           sync.Mutex
	ensureID     pgtype.UUID
	ensureErr    error
	appendResult AppendResult
	parseIssue   bool
	appendErr    error
	appendDelay  time.Duration
	bindErr      error
	lastEnsure   EnsureSessionParams
	lastAppend   AppendParams
	lastBind     BindMediaParams
	pendingFresh int
	pendingErr   error
	ensureHook   func()
	ensureCalls  int
	startCalls   int
	lastStart    StartSessionParams
	startErr     error
	startErrs    []error
}

func (f *fakeBinder) EnsureSession(_ context.Context, p EnsureSessionParams) (pgtype.UUID, error) {
	f.ensureCalls++
	f.lastEnsure = p
	if f.ensureHook != nil {
		f.ensureHook()
	}
	return f.ensureID, f.ensureErr
}
func (f *fakeBinder) StartSession(ctx context.Context, p StartSessionParams) (StartSessionResult, error) {
	f.mu.Lock()
	f.startCalls++
	f.lastStart = p
	f.lastAppend = AppendParams{
		InstallationID: p.Installation.ID, SessionID: f.ensureID,
		Sender: p.Sender, Message: p.Message, ClaimToken: p.ClaimToken,
		MediaPendingSeconds: p.MediaPendingSeconds,
	}
	res, err := f.appendResult, f.startErr
	if len(f.startErrs) >= f.startCalls {
		err = f.startErrs[f.startCalls-1]
	}
	f.mu.Unlock()
	if err == nil && p.BeforeCommit != nil {
		err = p.BeforeCommit(ctx, nil, db.ChatSession{ID: f.ensureID})
	}
	return StartSessionResult{
		SessionID: f.ensureID, BindingID: uid(80), RouteRevision: 2, Append: res,
	}, err
}
func (f *fakeBinder) MarkPendingFresh(_ context.Context, _ pgtype.UUID, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pendingFresh++
	return f.pendingErr
}
func (f *fakeBinder) AppendMessage(_ context.Context, p AppendParams) (AppendResult, error) {
	f.mu.Lock()
	delay := f.appendDelay
	f.lastAppend = p
	res, err := f.appendResult, f.appendErr
	if f.parseIssue {
		commandSource := p.Message.CommandText
		if commandSource == "" {
			commandSource = p.Message.Text
		}
		res.IssueCommand, _ = ParseIssueCommand(commandSource)
	}
	f.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	return res, err
}
func (f *fakeBinder) BindMedia(_ context.Context, p BindMediaParams) (BindMediaResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastBind = p
	return BindMediaResult{}, f.bindErr
}
func (f *fakeBinder) boundMedia() BindMediaParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastBind
}
func (f *fakeBinder) appendedParams() AppendParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastAppend
}
func (f *fakeBinder) pendingFreshCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pendingFresh
}

type fakeAuditor struct {
	mu    sync.Mutex
	drops []DropReason
}

func (f *fakeAuditor) RecordDrop(_ context.Context, _ pgtype.UUID, _ channel.InboundMessage, reason DropReason) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drops = append(f.drops, reason)
	return nil
}
func (f *fakeAuditor) last() (DropReason, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.drops) == 0 {
		return "", false
	}
	return f.drops[len(f.drops)-1], true
}

type fakeReplier struct {
	mu      sync.Mutex
	results []Result
}

func (f *fakeReplier) Reply(_ context.Context, _ ResolvedInstallation, _ channel.InboundMessage, res Result) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.results = append(f.results, res)
}
func (f *fakeReplier) calls() []Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Result(nil), f.results...)
}

type fakeTyping struct {
	settledScope TypingSettlement
	sequence     []string
	messageID    pgtype.UUID
	mu           sync.Mutex
	count        int
	settled      int
}

func (f *fakeTyping) OnIngested(_ context.Context, _ ResolvedInstallation, _ channel.InboundMessage, _ pgtype.UUID, chatMessageID pgtype.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.count++
	f.messageID = chatMessageID
	f.sequence = append(f.sequence, "ingested")
}
func (f *fakeTyping) OnSettled(_ context.Context, _ pgtype.UUID, scope TypingSettlement) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settled++
	f.settledScope = scope
	f.sequence = append(f.sequence, "settled")
}
func (f *fakeTyping) calls() int        { f.mu.Lock(); defer f.mu.Unlock(); return f.count }
func (f *fakeTyping) settledCalls() int { f.mu.Lock(); defer f.mu.Unlock(); return f.settled }

type fakeMedia struct {
	mu            sync.Mutex
	count         int
	noMedia       bool
	waitForCancel bool
	started       chan struct{}
	release       <-chan struct{}
	resolve       func(context.Context, channel.InboundMessage) channel.InboundMessage
	lastMessageID pgtype.UUID
}

func (f *fakeMedia) HasMedia(_ channel.InboundMessage) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.noMedia
}

func (f *fakeMedia) ResolveMedia(ctx context.Context, _ ResolvedInstallation, _ ResolvedIdentity, _ pgtype.UUID, chatMessageID pgtype.UUID, msg channel.InboundMessage) channel.InboundMessage {
	f.mu.Lock()
	f.count++
	f.lastMessageID = chatMessageID
	waitForCancel := f.waitForCancel
	started := f.started
	release := f.release
	resolve := f.resolve
	f.mu.Unlock()
	if resolve != nil {
		return resolve(ctx, msg)
	}
	if started != nil {
		close(started)
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return msg
		}
	}
	if waitForCancel {
		<-ctx.Done()
		return msg
	}
	msg.MediaRefs = append(msg.MediaRefs, channel.MediaRef{
		Type:       channel.MsgTypeImage,
		StorageKey: "workspaces/ws/lark/image",
		StorageURL: "https://cdn.example.test/image",
		Filename:   "image.png",
		MimeType:   "image/png",
		SizeBytes:  3,
	})
	return msg
}

func (f *fakeMedia) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.count
}

type fakeIssues struct {
	called             bool
	params             service.IssueCreateParams
	opts               service.IssueCreateOpts
	result             service.IssueCreateResult
	err                error
	attachmentsChanged atomic.Int64
}

func (f *fakeIssues) Create(_ context.Context, p service.IssueCreateParams, o service.IssueCreateOpts) (service.IssueCreateResult, error) {
	f.called = true
	f.params = p
	f.opts = o
	return f.result, f.err
}

func (f *fakeIssues) PublishAttachmentsChanged(context.Context, db.Issue, pgtype.UUID) {
	f.attachmentsChanged.Add(1)
}

type fakeTasks struct {
	denyInvoke          bool
	invokeErr           error
	mu                  sync.Mutex
	called              bool
	callCount           int
	promotions          int
	issueTaskPromotions []pgtype.UUID
	forceFresh          bool
	forceFreshArgs      []bool
	initiator           pgtype.UUID
	initiators          []pgtype.UUID
	contextRevisions    []int64
	bindingIDs          []pgtype.UUID
	routeRevisions      []int64
	err                 error
	prepared            bool
	prepareErr          error
	held                bool
	runtimeOffline      bool
	runtimeErr          error
}

func (f *fakeTasks) PromoteChannelChatTasksIfMediaReady(_ context.Context, _ pgtype.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.promotions++
	return nil
}

func (f *fakeTasks) PromoteDeferredChannelIssueTask(_ context.Context, taskID pgtype.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issueTaskPromotions = append(f.issueTaskPromotions, taskID)
	return nil
}

// MemberMayInvokeAgent answers the invoke gate. Defaults to allowing, which is
// what every test written before the gate existed assumes; a test that drives
// the refusal sets denyInvoke or invokeErr.
func (f *fakeTasks) MemberMayInvokeAgent(context.Context, pgtype.UUID, pgtype.UUID) (bool, error) {
	if f.invokeErr != nil {
		return false, f.invokeErr
	}
	return !f.denyInvoke, nil
}

func (f *fakeTasks) EnqueueChannelChatTask(_ context.Context, _ db.ChatSession, initiator pgtype.UUID, forceFresh bool, contextRevision int64, bindingID pgtype.UUID, routeRevision int64) (db.AgentTaskQueue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called = true
	f.callCount++
	f.forceFresh = forceFresh
	f.forceFreshArgs = append(f.forceFreshArgs, forceFresh)
	f.initiator = initiator
	f.initiators = append(f.initiators, initiator)
	f.contextRevisions = append(f.contextRevisions, contextRevision)
	f.bindingIDs = append(f.bindingIDs, bindingID)
	f.routeRevisions = append(f.routeRevisions, routeRevision)
	return db.AgentTaskQueue{ID: uid(81)}, f.err
}
func (f *fakeTasks) PrepareChatTaskEnqueue(context.Context, pgtype.UUID, pgtype.UUID) (service.PreparedChatTaskEnqueue, error) {
	f.mu.Lock()
	f.prepared = true
	err := f.prepareErr
	f.mu.Unlock()
	return service.PreparedChatTaskEnqueue{}, err
}
func (f *fakeTasks) EnqueuePreparedChannelChatTaskInTx(ctx context.Context, _ pgx.Tx, session db.ChatSession, initiator pgtype.UUID, forceFresh bool, contextRevision int64, _ service.PreparedChatTaskEnqueue) (db.AgentTaskQueue, error) {
	return f.EnqueueChannelChatTask(ctx, session, initiator, forceFresh, contextRevision, pgtype.UUID{}, 0)
}
func (f *fakeTasks) FinalizeChatTaskEnqueue(context.Context, db.AgentTaskQueue) {}
func (f *fakeTasks) TaskAwaitsVerification(context.Context, pgtype.UUID) (bool, error) {
	return f.held, nil
}
func (f *fakeTasks) TaskAwaitsRuntime(context.Context, db.AgentTaskQueue) (bool, error) {
	return f.runtimeOffline, f.runtimeErr
}
func (f *fakeTasks) wasPrepared() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.prepared
}
func (f *fakeTasks) wasCalled() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.called }
func (f *fakeTasks) freshArg() bool  { f.mu.Lock(); defer f.mu.Unlock(); return f.forceFresh }
func (f *fakeTasks) calls() int      { f.mu.Lock(); defer f.mu.Unlock(); return f.callCount }
func (f *fakeTasks) revisions() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int64(nil), f.contextRevisions...)
}
func (f *fakeTasks) freshArgs() []bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bool(nil), f.forceFreshArgs...)
}
func (f *fakeTasks) promotionCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.promotions
}
func (f *fakeTasks) initiatorArg() pgtype.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.initiator
}
func (f *fakeTasks) initiatorArgs() []pgtype.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pgtype.UUID(nil), f.initiators...)
}

func (f *fakeTasks) routeArgs() ([]pgtype.UUID, []int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pgtype.UUID(nil), f.bindingIDs...), append([]int64(nil), f.routeRevisions...)
}

type fakeReader struct {
	session db.ChatSession
	ws      db.Workspace
	sessErr error
}

type fakeChannelChatLifecycle struct {
	mu                   sync.Mutex
	started              []ChannelChatStartedEvent
	generatedSourceTexts []string
	initializedTitles    []string
}

func (f *fakeChannelChatLifecycle) ChannelChatStarted(event ChannelChatStartedEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, event)
}
func (f *fakeChannelChatLifecycle) ChannelChatTitleInitialized(_ pgtype.UUID, _ pgtype.UUID, _ pgtype.UUID, title string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initializedTitles = append(f.initializedTitles, title)
}
func (f *fakeChannelChatLifecycle) GenerateChannelChatTitle(_ pgtype.UUID, _ pgtype.UUID, _ pgtype.UUID, _ string, source string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.generatedSourceTexts = append(f.generatedSourceTexts, source)
}

func (f *fakeReader) GetChatSession(_ context.Context, _ pgtype.UUID) (db.ChatSession, error) {
	return f.session, f.sessErr
}
func (f *fakeReader) GetWorkspace(_ context.Context, _ pgtype.UUID) (db.Workspace, error) {
	return f.ws, nil
}

// ---- harness ----

func activeResolved(t *testing.T) ResolvedInstallation {
	return ResolvedInstallation{
		ID:              uuidFromString(t, "11111111-1111-1111-1111-111111111111"),
		WorkspaceID:     uuidFromString(t, "22222222-2222-2222-2222-222222222222"),
		AgentID:         uuidFromString(t, "33333333-3333-3333-3333-333333333333"),
		InstallerUserID: uuidFromString(t, "99999999-9999-9999-9999-999999999999"),
		Active:          true,
	}
}

func p2pMessage(t *testing.T) channel.InboundMessage {
	return channel.InboundMessage{
		EventID:   "evt-1",
		MessageID: "om-1",
		Type:      channel.MsgTypeText,
		Text:      "hello",
		Source: channel.Source{
			ChannelType: channel.TypeFeishu,
			ChatID:      "oc_chat",
			ChatType:    channel.ChatTypeP2P,
			SenderID:    "ou_user_a",
		},
	}
}

type harness struct {
	router    *Router
	inst      *fakeInstaller
	ident     *fakeIdentity
	dedup     *fakeDedup
	binder    *fakeBinder
	audit     *fakeAuditor
	replier   *fakeReplier
	typing    *fakeTyping
	media     *fakeMedia
	issues    *fakeIssues
	tasks     *fakeTasks
	reader    *fakeReader
	lifecycle *fakeChannelChatLifecycle
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		inst:  &fakeInstaller{inst: activeResolved(t)},
		ident: &fakeIdentity{id: ResolvedIdentity{UserID: uuidFromString(t, "44444444-4444-4444-4444-444444444444")}},
		dedup: &fakeDedup{token: uuidFromString(t, "55555555-5555-5555-5555-555555555555")},
		binder: &fakeBinder{
			ensureID: uuidFromString(t, "66666666-6666-6666-6666-666666666666"),
			appendResult: AppendResult{
				MessageID:     uuidFromString(t, "99999999-9999-4999-8999-999999999999"),
				BindingID:     uid(80),
				RouteRevision: 2,
				DedupMarked:   true,
			},
		},
		audit:     &fakeAuditor{},
		replier:   &fakeReplier{},
		typing:    &fakeTyping{},
		media:     &fakeMedia{},
		issues:    &fakeIssues{},
		tasks:     &fakeTasks{},
		reader:    &fakeReader{ws: db.Workspace{IssuePrefix: "MUL", Slug: "demo-web"}},
		lifecycle: &fakeChannelChatLifecycle{},
	}
	h.router = NewRouter(h.issues, h.tasks, h.reader, RouterConfig{Logger: discardLogger(), Lifecycle: h.lifecycle})
	h.router.Register(channel.TypeFeishu, ResolverSet{
		Installation: h.inst,
		Identity:     h.ident,
		Dedup:        h.dedup,
		Session:      h.binder,
		Audit:        h.audit,
		Replier:      h.replier,
		Typing:       h.typing,
		Media:        h.media,
		OriginType:   "lark_chat",
	})
	return h
}

func TestRouterLogsResolvedChannelRoute(t *testing.T) {
	h := newHarness(t)
	var logs bytes.Buffer
	h.router.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	message := p2pMessage(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := h.router.Handle(ctx, message); err != nil {
		t.Fatal(err)
	}
	if !h.router.Drain(ctx) {
		t.Fatal("router drain timed out")
	}

	decoder := json.NewDecoder(&logs)
	for decoder.More() {
		var entry map[string]any
		if err := decoder.Decode(&entry); err != nil {
			t.Fatal(err)
		}
		if entry["msg"] != "channel router: dispatch outcome" {
			continue
		}
		for field, want := range map[string]any{
			"event_id":        message.EventID,
			"installation_id": util.UUIDToString(h.inst.inst.ID),
			"chat_session_id": util.UUIDToString(h.binder.ensureID),
			"route_revision":  float64(h.binder.appendResult.RouteRevision),
		} {
			if entry[field] != want {
				t.Errorf("%s = %v, want %v", field, entry[field], want)
			}
		}
		if _, logged := entry["text"]; logged {
			t.Fatal("dispatch log includes message text")
		}
		return
	}
	t.Fatal("missing dispatch outcome log")
}

func TestRouter_NoResolverSet_ReturnsError(t *testing.T) {
	h := newHarness(t)
	msg := p2pMessage(t)
	msg.Source.ChannelType = channel.Type("slack")
	if err := h.router.Handle(context.Background(), msg); !errors.Is(err, ErrNoResolverSet) {
		t.Fatalf("expected ErrNoResolverSet, got %v", err)
	}
}

func TestRouter_InstallationNotFound_Drops(t *testing.T) {
	h := newHarness(t)
	h.inst.err = ErrInstallationNotFound
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("drop must not be an error: %v", err)
	}
	if r, _ := h.audit.last(); r != DropReasonInvalidEvent {
		t.Fatalf("expected invalid_event audit, got %q", r)
	}
	if h.dedup.claimCalls != 0 {
		t.Fatalf("must not claim dedup before installation routing")
	}
}

func TestRouter_RevokedInstallation_Drops(t *testing.T) {
	h := newHarness(t)
	h.inst.inst.Active = false
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r, _ := h.audit.last(); r != DropReasonRevokedInstallation {
		t.Fatalf("expected revoked_installation, got %q", r)
	}
	if h.media.calls() != 0 {
		t.Fatal("revoked installation must not resolve media")
	}
}

func TestRouter_Duplicate_Drops(t *testing.T) {
	h := newHarness(t)
	h.dedup.claimErr = ErrDuplicate
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r, _ := h.audit.last(); r != DropReasonDuplicate {
		t.Fatalf("expected duplicate, got %q", r)
	}
	if h.media.calls() != 0 {
		t.Fatal("duplicate message must not resolve media")
	}
}

func TestRouter_GroupNotAddressed_Drops(t *testing.T) {
	h := newHarness(t)
	msg := p2pMessage(t)
	msg.Source.ChatType = channel.ChatTypeGroup
	msg.AddressedToBot = false
	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r, _ := h.audit.last(); r != DropReasonNotAddressedInGroup {
		t.Fatalf("expected not_addressed_in_group, got %q", r)
	}
	if h.dedup.marks() != 1 {
		t.Fatalf("group-filter drop must finalize Mark (1), got %d", h.dedup.marks())
	}
	if h.media.calls() != 0 {
		t.Fatal("unaddressed group message must not resolve media")
	}
}

// A refused sender is refused BEFORE anything is stored. That ordering is the
// whole point: the web chat applies this verdict before it opens a session, and
// a channel that applied it later would still have written the member's message
// into somebody else's agent's context.
func TestRouter_SenderWhoMayNotInvoke_IsRefusedBeforeAnythingIsStored(t *testing.T) {
	h := newHarness(t)
	h.tasks.denyInvoke = true

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r, _ := h.audit.last(); r != DropReasonInvokeDenied {
		t.Fatalf("audit = %q, want invocation_not_allowed", r)
	}
	if h.dedup.marks() != 1 {
		t.Fatalf("a refusal is final for this message, so it marks: got %d", h.dedup.marks())
	}
	if h.media.calls() != 0 {
		t.Fatal("a refused turn must not resolve media — that is work done for a run that will not happen")
	}
	h.binder.mu.Lock()
	ensures := h.binder.ensureCalls
	h.binder.mu.Unlock()
	if ensures != 0 {
		t.Fatalf("ensured %d sessions for a refused sender; the refusal has to land before the Chat exists", ensures)
	}
	if !waitFor(time.Second, func() bool {
		for _, r := range h.replier.calls() {
			if r.Outcome == OutcomeInvokeDenied {
				return true
			}
		}
		return false
	}) {
		t.Fatal("the sender was never told; silence reads as a broken bot")
	}
}

// A lookup that did not answer is not a denial. It releases, so the platform's
// redelivery is still this message's chance — marking here would turn one
// database blip into permanent silence for a member who may run the agent.
func TestRouter_InvokeCheckError_Releases(t *testing.T) {
	h := newHarness(t)
	h.tasks.invokeErr = errors.New("database is down")

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err == nil {
		t.Fatal("a failed permission lookup must surface as an error")
	}
	if h.dedup.marks() != 0 {
		t.Fatalf("marked %d times; an unanswered lookup must not consume the claim", h.dedup.marks())
	}
	if h.dedup.releases() != 1 {
		t.Fatalf("releases = %d, want 1", h.dedup.releases())
	}
}

func TestRouter_UnboundSender_NeedsBinding(t *testing.T) {
	h := newHarness(t)
	h.ident.err = ErrSenderUnbound
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r, _ := h.audit.last(); r != DropReasonUnboundUser {
		t.Fatalf("expected unbound_user audit, got %q", r)
	}
	if h.dedup.marks() != 1 {
		t.Fatalf("unbound drop must finalize Mark, got %d", h.dedup.marks())
	}
	if h.media.calls() != 0 {
		t.Fatal("unbound sender must not resolve media")
	}
	if !waitFor(time.Second, func() bool {
		for _, r := range h.replier.calls() {
			if r.Outcome == OutcomeNeedsBinding && r.Sender == "ou_user_a" {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("expected a NeedsBinding reply targeting the sender")
	}
}

func TestRouter_NonMember_Drops(t *testing.T) {
	h := newHarness(t)
	h.ident.err = ErrSenderNotMember
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r, _ := h.audit.last(); r != DropReasonNonWorkspaceMember {
		t.Fatalf("expected non_workspace_member, got %q", r)
	}
	if h.media.calls() != 0 {
		t.Fatal("non-member sender must not resolve media")
	}
}

func TestRouter_AccessAllowlist_RefusesUnlistedSenderBeforeAnythingIsStored(t *testing.T) {
	t.Cleanup(func() { auth.SetAccessAllowlist(nil) })
	const (
		allowedID  = "44444444-4444-4444-4444-444444444444"
		outsiderID = "77777777-7777-7777-7777-777777777777"
	)
	a, err := auth.ParseAccessAllowlist("*@allowed.example", func(_ context.Context, userID string) (string, error) {
		switch userID {
		case allowedID:
			return "member@allowed.example", nil
		case outsiderID:
			return "outsider@other.example", nil
		}
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	auth.SetAccessAllowlist(a)

	for _, tc := range []struct {
		name string
		text string
	}{
		{name: "chat_message", text: "run my agent"},
		{name: "issue_command", text: "/issue Fix login"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.ident.id = ResolvedIdentity{UserID: uuidFromString(t, outsiderID)}
			h.binder.parseIssue = true
			msg := p2pMessage(t)
			msg.Text = tc.text
			msg.CommandText = tc.text

			if err := h.router.Handle(context.Background(), msg); err != nil {
				t.Fatalf("access refusal must be a product drop, got err: %v", err)
			}
			if r, _ := h.audit.last(); r != DropReasonAccessNotAllowed {
				t.Fatalf("audit = %q, want %q", r, DropReasonAccessNotAllowed)
			}
			if h.dedup.marks() != 1 || h.dedup.releases() != 0 {
				t.Fatalf("marks=%d releases=%d, want 1/0", h.dedup.marks(), h.dedup.releases())
			}
			h.binder.mu.Lock()
			ensures, starts := h.binder.ensureCalls, h.binder.startCalls
			h.binder.mu.Unlock()
			if ensures != 0 || starts != 0 {
				t.Fatalf("unlisted sender must not create or ensure a chat session (ensures=%d starts=%d)", ensures, starts)
			}
			if h.issues.called {
				t.Fatal("unlisted sender must not create an issue")
			}
			h.tasks.mu.Lock()
			taskCalled := h.tasks.called || h.tasks.callCount > 0 || h.tasks.prepared
			h.tasks.mu.Unlock()
			if taskCalled {
				t.Fatal("unlisted sender must not enqueue an agent task")
			}
			if h.media.calls() != 0 {
				t.Fatal("unlisted sender must not resolve media")
			}
		})
	}

	// Listed sender continues normally.
	h := newHarness(t)
	h.ident.id = ResolvedIdentity{UserID: uuidFromString(t, allowedID)}
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("listed sender failed: %v", err)
	}
	if _, dropped := h.audit.last(); dropped {
		t.Fatal("listed sender must not be dropped")
	}
	h.binder.mu.Lock()
	ensures := h.binder.ensureCalls
	h.binder.mu.Unlock()
	if ensures != 1 {
		t.Fatalf("listed sender should proceed to session ensure, got %d", ensures)
	}
}

func TestRouter_SuspendedSender_Drops(t *testing.T) {
	const suspended = "8a1f0c52-0000-4000-8000-000000000001"
	testutil.SetAccountState(t, suspended, auth.AccountSuspended)
	h := newHarness(t)
	h.ident.id = ResolvedIdentity{UserID: uuidFromString(t, suspended)}

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r, _ := h.audit.last(); r != DropReasonAccessNotAllowed {
		t.Fatalf("audit = %q, want %q", r, DropReasonAccessNotAllowed)
	}
	if h.dedup.marks() != 1 {
		t.Fatalf("suspended sender drop must mark dedup, got %d", h.dedup.marks())
	}
	h.binder.mu.Lock()
	ensures := h.binder.ensureCalls
	h.binder.mu.Unlock()
	if ensures != 0 || h.issues.called || h.media.calls() != 0 {
		t.Fatal("suspended sender must not create session, issue, or resolve media")
	}
}

func TestRouter_AccessCheckLookupError_Releases(t *testing.T) {
	t.Cleanup(func() { auth.SetAccessAllowlist(nil) })
	a, err := auth.ParseAccessAllowlist("*@allowed.example", func(context.Context, string) (string, error) {
		return "", errors.New("database is down")
	})
	if err != nil {
		t.Fatal(err)
	}
	auth.SetAccessAllowlist(a)

	h := newHarness(t)
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err == nil {
		t.Fatal("failed access allowlist lookup must surface as an error")
	}
	if h.dedup.marks() != 0 || h.dedup.releases() != 1 {
		t.Fatalf("marks=%d releases=%d, want 0/1", h.dedup.marks(), h.dedup.releases())
	}
	h.binder.mu.Lock()
	ensures := h.binder.ensureCalls
	h.binder.mu.Unlock()
	if ensures != 0 || h.issues.called {
		t.Fatal("failed access lookup must not create session or issue")
	}
}

func TestRouter_EnsureSessionError_Releases(t *testing.T) {
	h := newHarness(t)
	h.binder.ensureErr = errors.New("db down")
	err := h.router.Handle(context.Background(), p2pMessage(t))
	if err == nil {
		t.Fatal("ensure-session infra error must surface to the caller")
	}
	if h.dedup.releases() != 1 {
		t.Fatalf("ensure-session error must Release the claim (1), got %d", h.dedup.releases())
	}
}

func TestRouter_CancelledRequestStillReleasesClaim(t *testing.T) {
	h := newHarness(t)
	h.dedup.respectCtx = true
	ctx, cancel := context.WithCancel(context.Background())
	h.binder.ensureHook = cancel
	h.binder.ensureErr = errors.New("session lookup cancelled")

	err := h.router.Handle(ctx, p2pMessage(t))
	if err == nil {
		t.Fatal("ensure-session error must surface to the caller")
	}
	if h.dedup.releases() != 1 {
		t.Fatalf("cancelled request must still release its claim, got %d releases", h.dedup.releases())
	}
	if err := h.dedup.releaseError(); err != nil {
		t.Fatalf("dedup Release inherited the cancelled request context: %v", err)
	}
}

func TestRouter_AppendErrorReleasesClaimAndAllowsMediaRetry(t *testing.T) {
	h := newHarness(t)
	h.binder.appendErr = errors.New("db down")
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err == nil {
		t.Fatal("append error must surface to the caller")
	}
	if h.dedup.releases() != 1 || h.media.calls() != 0 {
		t.Fatalf("failed attempt: releases=%d media_calls=%d, want release=1 media_calls=0", h.dedup.releases(), h.media.calls())
	}

	h.binder.appendErr = nil
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if !waitFor(time.Second, func() bool { return h.media.calls() == 1 }) {
		t.Fatalf("retry media calls = %d, want 1 total", h.media.calls())
	}
}

func TestRouter_Ingested_InTxMark_FinalizeNone(t *testing.T) {
	h := newHarness(t)
	h.reader.session = db.ChatSession{}
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// AppendMessage marked in-tx (DedupMarked=true) -> no post-pipeline Mark.
	if h.dedup.marks() != 0 {
		t.Fatalf("in-tx Mark must skip post-pipeline finalize Mark, got %d", h.dedup.marks())
	}
	if h.dedup.releases() != 0 {
		t.Fatalf("a durable ingest must not Release, got %d", h.dedup.releases())
	}
	if !waitFor(time.Second, h.tasks.wasCalled) {
		t.Fatalf("ingest must trigger a chat run (inline, no batcher)")
	}
	if !waitFor(time.Second, func() bool { return h.typing.calls() == 1 }) {
		t.Fatalf("ingest must show the typing indicator")
	}
	h.typing.mu.Lock()
	messageID := h.typing.messageID
	h.typing.mu.Unlock()
	if messageID != h.binder.appendResult.MessageID {
		t.Fatalf("typing lost persisted input identity: %v", messageID)
	}
	// Media resolution runs on its own goroutine (r.mediaWg), and the binding
	// happens only after it returns, so both of these are downstream of work
	// that Handle does not wait for. Reading them bare raced with that
	// goroutine and made this test fail intermittently on loaded CI runners
	// with "resolved media 0 times, want 1". The waits below match what the
	// sibling media assertions in this file already do.
	if !waitFor(time.Second, func() bool { return h.media.calls() == 1 }) {
		t.Fatalf("ingested message resolved media %d times, want 1", h.media.calls())
	}
	if !waitFor(time.Second, func() bool { return len(h.binder.boundMedia().MediaRefs) == 1 }) {
		t.Fatalf("resolved media not bound after append: %+v", h.binder.boundMedia().MediaRefs)
	}
	if got := h.binder.boundMedia(); got.IssueID.Valid || got.Body != "hello" {
		t.Fatalf("plain chat media target/body = issue:%v body:%q", got.IssueID, got.Body)
	}
}

func TestRouter_NoMediaMessageSkipsMediaPipeline(t *testing.T) {
	h := newHarness(t)
	h.media.noMedia = true

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !waitFor(time.Second, h.tasks.wasCalled) {
		t.Fatal("no-media message must still trigger a chat run")
	}
	if got := h.binder.appendedParams().MediaPendingSeconds; got != 0 {
		t.Fatalf("no-media message persisted a media budget: %v", got)
	}
	if h.media.calls() != 0 {
		t.Fatalf("no-media message ran ResolveMedia %d times, want 0", h.media.calls())
	}
	if h.tasks.promotionCalls() != 0 {
		t.Fatalf("no-media message triggered %d promotions, want 0", h.tasks.promotionCalls())
	}
}

func TestRouter_MediaResolverTimeoutAppendsOriginalMessage(t *testing.T) {
	h := newHarness(t)
	h.router = NewRouter(h.issues, h.tasks, h.reader, RouterConfig{MediaTimeout: 10 * time.Millisecond, Logger: discardLogger()})
	h.media.waitForCancel = true
	h.router.Register(channel.TypeFeishu, ResolverSet{
		Installation: h.inst,
		Identity:     h.ident,
		Dedup:        h.dedup,
		Session:      h.binder,
		Audit:        h.audit,
		Replier:      h.replier,
		Typing:       h.typing,
		Media:        h.media,
		OriginType:   "lark_chat",
	})

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !waitFor(time.Second, func() bool { return h.media.calls() == 1 }) {
		t.Fatalf("media resolver calls = %d, want 1", h.media.calls())
	}
	if refs := h.binder.boundMedia().MediaRefs; len(refs) != 0 {
		t.Fatalf("timed-out media refs must not attach: %+v", refs)
	}
	if !waitFor(time.Second, h.tasks.wasCalled) {
		t.Fatalf("message should still be ingested and trigger a chat run")
	}
	if h.dedup.releases() != 0 {
		t.Fatalf("media timeout must not release a durably appended message, got %d", h.dedup.releases())
	}
}

func TestRouter_MediaBindFailureStillChecksPlaceholderPromotion(t *testing.T) {
	h := newHarness(t)
	h.binder.bindErr = errors.New("attachment write failed")

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !waitFor(time.Second, func() bool { return h.tasks.promotionCalls() == 1 }) {
		t.Fatal("binding failure did not check whether the cleared placeholder task could be promoted")
	}
	// No inline deletion on bind failure: the attachments may or may not
	// have landed (ambiguous commit), and the intent ledger — cleared inside
	// the same transaction — already reflects whichever outcome is durable.
	// The reconciler settles the objects.
}

func TestRouter_MediaDeadlineDropsRefsWithoutBinding(t *testing.T) {
	h := newHarness(t)
	h.router = NewRouter(h.issues, h.tasks, h.reader, RouterConfig{MediaTimeout: 10 * time.Millisecond, Logger: discardLogger()})
	// A rich post where an early upload succeeded before the deadline killed
	// the rest of the resolution: the resolver returns the partial refs. The
	// router must not bind them — and must not delete anything inline: the
	// intent-ledger rows written before the uploads are the reclaim path.
	h.media.resolve = func(ctx context.Context, msg channel.InboundMessage) channel.InboundMessage {
		msg.MediaRefs = append(msg.MediaRefs, channel.MediaRef{
			Type:       channel.MsgTypeImage,
			StorageKey: "workspaces/ws/lark/uploaded-before-deadline",
		})
		<-ctx.Done()
		return msg
	}
	h.router.Register(channel.TypeFeishu, ResolverSet{
		Installation: h.inst,
		Identity:     h.ident,
		Dedup:        h.dedup,
		Session:      h.binder,
		Audit:        h.audit,
		Replier:      h.replier,
		Typing:       h.typing,
		Media:        h.media,
		OriginType:   "lark_chat",
	})

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !waitFor(time.Second, func() bool { return h.tasks.promotionCalls() == 1 }) {
		t.Fatal("deadline expiry must still clear the marker and check promotion")
	}
	if refs := h.binder.boundMedia().MediaRefs; len(refs) != 0 {
		t.Fatalf("timed-out refs must not bind: %+v", refs)
	}
}

func TestRouter_MediaResolutionDoesNotBlockInboundHandle(t *testing.T) {
	h := newHarness(t)
	h.reader.session = db.ChatSession{}
	started := make(chan struct{})
	release := make(chan struct{})
	h.media.started = started
	h.media.release = release
	msg := p2pMessage(t)

	handled := make(chan error, 1)
	go func() {
		handled <- h.router.Handle(context.Background(), msg)
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("media resolver did not start")
	}
	select {
	case err := <-handled:
		if err != nil {
			t.Fatalf("Handle: %v", err)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Handle waited for media resolution on the connector ACK path")
	}
	if !h.tasks.wasCalled() {
		t.Fatal("durable run trigger was not scheduled while media resolution was pending")
	}

	close(release)
	if !waitFor(time.Second, func() bool { return h.tasks.promotionCalls() == 1 }) {
		t.Fatal("media completion did not promote the durable deferred run")
	}
}

func TestRouter_MediaQueuePreservesSessionOrderWithoutCancellingRunBoundary(t *testing.T) {
	h := newHarness(t)
	timers := &fakeTimerFactory{}
	h.router.batcher = newTestBatcher(timers)
	secondStarted := make(chan struct{})
	releaseSecond := make(chan struct{})
	h.media.resolve = func(ctx context.Context, msg channel.InboundMessage) channel.InboundMessage {
		if msg.MessageID == "m2" {
			close(secondStarted)
			select {
			case <-releaseSecond:
			case <-ctx.Done():
			}
		}
		return msg
	}

	first := p2pMessage(t)
	first.MessageID = "m1"
	if err := h.router.Handle(context.Background(), first); err != nil {
		t.Fatalf("first Handle: %v", err)
	}
	if got := h.router.batcher.pendingCount(); got != 1 {
		t.Fatalf("first message did not arm a run, pending=%d", got)
	}

	second := p2pMessage(t)
	second.MessageID = "m2"
	if err := h.router.Handle(context.Background(), second); err != nil {
		t.Fatalf("second Handle: %v", err)
	}
	select {
	case <-secondStarted:
	case <-time.After(time.Second):
		t.Fatal("second media job did not start")
	}
	if got := h.router.batcher.pendingCount(); got != 1 {
		t.Fatalf("new media must keep one fenced run boundary, pending=%d", got)
	}
	timers.fireArmed()
	if !waitFor(time.Second, func() bool { return h.tasks.calls() == 1 }) {
		t.Fatal("durable run trigger did not flush while media was pending")
	}

	close(releaseSecond)
	if !waitFor(time.Second, func() bool { return h.tasks.promotionCalls() == 2 }) {
		t.Fatalf("media completion promotions = %d, want 2", h.tasks.promotionCalls())
	}
}

func TestRouter_ContextGenerationsUseIndependentBatchWindows(t *testing.T) {
	h := newHarness(t)
	timers := &fakeTimerFactory{}
	h.router.batcher = newTestBatcher(timers)
	msg := p2pMessage(t)
	sessionID := h.binder.ensureID
	initiator := h.ident.id.UserID

	h.router.scheduleRunWithFresh(h.router.sets[channel.TypeFeishu], h.inst.inst, msg, sessionID, initiator, pgtype.UUID{}, 1, false, 1, pgtype.UUID{})
	h.router.scheduleRunWithFresh(h.router.sets[channel.TypeFeishu], h.inst.inst, msg, sessionID, initiator, pgtype.UUID{}, 1, false, 2, pgtype.UUID{})
	if got := h.router.batcher.pendingCount(); got != 2 {
		t.Fatalf("pending generation windows = %d, want 2", got)
	}
	timers.fireArmed()
	if !waitFor(time.Second, func() bool { return h.tasks.calls() == 2 }) {
		t.Fatalf("generation flushes = %d, want 2", h.tasks.calls())
	}
	revisions := h.tasks.revisions()
	if len(revisions) != 2 || revisions[0] != 1 || revisions[1] != 2 {
		t.Fatalf("enqueued context revisions = %v, want [1 2]", revisions)
	}
}

func TestRouter_RearmsUnownedContextGenerationsAfterBatcherRestart(t *testing.T) {
	h := newHarness(t)
	timers := &fakeTimerFactory{}
	h.router.batcher = newTestBatcher(timers)
	h.tasks.runtimeOffline = true
	h.binder.appendResult.ContextRevision = 2
	alice := uuidFromString(t, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	bob := h.ident.id.UserID
	h.binder.appendResult.PendingContexts = []PendingContext{
		{Revision: 1, InitiatorUserID: alice},
		{Revision: 2, InitiatorUserID: bob},
	}
	msg := p2pMessage(t)
	msg.ForceFresh = true

	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := h.router.batcher.pendingCount(); got != 2 {
		t.Fatalf("rearmed generation windows = %d, want 2", got)
	}
	timers.fireArmed()
	if !waitFor(time.Second, func() bool { return h.tasks.calls() == 2 }) {
		t.Fatalf("generation recovery flushes = %d, want 2", h.tasks.calls())
	}
	if got := h.tasks.revisions(); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("recovered context revisions = %v, want [1 2]", got)
	}
	if got := h.tasks.freshArgs(); len(got) != 2 || got[0] || !got[1] {
		t.Fatalf("recovered force-fresh flags = %v, want [false true]", got)
	}
	if got := h.tasks.initiatorArgs(); len(got) != 2 || got[0] != alice || got[1] != bob {
		t.Fatalf("recovered initiators = %v, want [%v %v]", got, alice, bob)
	}
	// Both runs wait for the offline runtime, but only this message's own run
	// may answer it.
	notices := func() (n int) {
		for _, r := range h.replier.calls() {
			if r.Outcome == OutcomeAgentWaiting {
				n++
			}
		}
		return n
	}
	if got := notices(); got != 1 {
		t.Fatalf("waiting notices = %d, want 1", got)
	}
}

// A run that waits for the sender's two-step verification answers them with
// where to verify, and nothing else: it is not being worked on.
func TestRouter_HeldRunTellsTheSenderWhereToVerify(t *testing.T) {
	h := newHarness(t)
	timers := &fakeTimerFactory{}
	h.router.batcher = newTestBatcher(timers)
	h.router.appURL = "https://app.example"
	h.tasks.held = true
	h.tasks.runtimeOffline = true
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	timers.fireArmed()
	if !waitFor(time.Second, func() bool { return len(h.replier.calls()) > 0 }) {
		t.Fatal("the sender was not told")
	}
	replies := h.replier.calls()
	if len(replies) != 1 || replies[0].Outcome != OutcomeNeedsVerification {
		t.Fatalf("replies = %+v, want one needs_verification", replies)
	}
	if !strings.Contains(replies[0].VerifyURL, "https://app.example/") || !strings.Contains(replies[0].VerifyURL, "/chat?session=") {
		t.Fatalf("verify URL = %q", replies[0].VerifyURL)
	}
}

func TestRouter_RecoveryWithoutInitiatorFailsClosed(t *testing.T) {
	h := newHarness(t)
	timers := &fakeTimerFactory{}
	h.router.batcher = newTestBatcher(timers)
	h.binder.appendResult.ContextRevision = 2
	h.binder.appendResult.PendingContexts = []PendingContext{
		{Revision: 1},
		{Revision: 2, InitiatorUserID: h.ident.id.UserID},
	}

	msg := p2pMessage(t)
	msg.ForceFresh = true
	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := h.router.batcher.pendingCount(); got != 1 {
		t.Fatalf("scheduled generation windows = %d, want 1", got)
	}
	timers.fireArmed()
	if !waitFor(time.Second, func() bool { return h.tasks.calls() == 1 }) {
		t.Fatalf("generation flushes = %d, want 1", h.tasks.calls())
	}
	if got := h.tasks.revisions(); len(got) != 1 || got[0] != 2 {
		t.Fatalf("enqueued context revisions = %v, want [2]", got)
	}
}

func TestRouter_RecoveryDoesNotDelayLiveOlderGeneration(t *testing.T) {
	h := newHarness(t)
	timers := &fakeTimerFactory{}
	h.router.batcher = newTestBatcher(timers)
	msg := p2pMessage(t)
	h.router.scheduleRunWithFresh(h.router.sets[channel.TypeFeishu], h.inst.inst, msg,
		h.binder.ensureID, h.ident.id.UserID, pgtype.UUID{}, 1, false, 1, pgtype.UUID{},
	)

	h.binder.appendResult.ContextRevision = 2
	h.binder.appendResult.PendingContexts = []PendingContext{
		{Revision: 1, InitiatorUserID: h.ident.id.UserID},
		{Revision: 2, InitiatorUserID: h.ident.id.UserID},
	}
	msg.ForceFresh = true
	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := timers.createdCount(); got != 2 {
		t.Fatalf("timers created = %d, want 2; recovery reset the live revision-1 window", got)
	}

	timers.fireArmed()
	if !waitFor(time.Second, func() bool { return h.tasks.calls() == 2 }) {
		t.Fatalf("generation flushes = %d, want 2", h.tasks.calls())
	}
}

func TestRouter_ClaimLost_Drops(t *testing.T) {
	h := newHarness(t)
	h.binder.appendErr = ErrClaimLost
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("ErrClaimLost must be a duplicate drop, not an error: %v", err)
	}
	if r, _ := h.audit.last(); r != DropReasonDuplicate {
		t.Fatalf("expected duplicate, got %q", r)
	}
	if h.dedup.releases() != 0 || h.dedup.marks() != 0 {
		t.Fatalf("ErrClaimLost must finalizeNone (no Mark/Release); marks=%d rel=%d", h.dedup.marks(), h.dedup.releases())
	}
}

func TestRouter_IssueCommand_Creates(t *testing.T) {
	h := newHarness(t)
	h.binder.appendResult = AppendResult{DedupMarked: true, IssueCommand: &IssueCommand{Title: "Fix login", Description: "details"}}
	h.issues.result = service.IssueCreateResult{Issue: db.Issue{ID: uuidFromString(t, "77777777-7777-7777-7777-777777777777"), Number: 42, Title: "Fix login"}}
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !h.issues.called {
		t.Fatal("expected issue create")
	}
	if h.issues.params.OriginType.String != "lark_chat" {
		t.Fatalf("origin_type must come from the resolver set, got %q", h.issues.params.OriginType.String)
	}
	if h.tasks.calls() != 0 {
		t.Fatalf("direct issue create must not also enqueue a chat task, calls=%d", h.tasks.calls())
	}
	if h.typing.calls() != 0 {
		t.Fatalf("terminal issue command must not start a chat processing indicator, calls=%d", h.typing.calls())
	}
	if !waitFor(time.Second, func() bool {
		for _, r := range h.replier.calls() {
			if r.IssueIdentifier == "MUL-42" && r.IssueWorkspaceSlug == "demo-web" && r.IssueTitle == "Fix login" {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("expected an issue-created reply with the workspace-qualified identifier")
	}
}

func TestRouter_IssueCommandWithMediaBindsWithoutChatRun(t *testing.T) {
	h := newHarness(t)
	issueTaskID := uuidFromString(t, "99999999-9999-4999-8999-999999999999")
	h.binder.appendResult = AppendResult{
		MessageID:   uuidFromString(t, "77777777-7777-4777-8777-777777777777"),
		DedupMarked: true,
		IssueCommand: &IssueCommand{
			Title: "Inspect image",
		},
	}
	h.issues.result = service.IssueCreateResult{
		Issue: db.Issue{
			ID: uuidFromString(t, "88888888-8888-4888-8888-888888888888"), Number: 43, Title: "Inspect image",
		},
		AssignedTaskID: issueTaskID,
	}
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !waitFor(time.Second, func() bool { return h.tasks.promotionCalls() == 1 }) {
		t.Fatal("issue command media did not finish binding")
	}
	if h.tasks.calls() != 0 {
		t.Fatalf("media completion must not enqueue a chat task, calls=%d", h.tasks.calls())
	}
	if got := h.binder.boundMedia(); len(got.MediaRefs) != 1 || got.IssueID != h.issues.result.Issue.ID || got.Body != "hello" {
		t.Fatalf("bound issue media = %+v", got)
	}
}

func TestRouter_IssueCommand_ActiveDuplicateIsTerminalProductOutcome(t *testing.T) {
	h := newHarness(t)
	h.binder.appendResult = AppendResult{
		MessageID:   uuidFromString(t, "77777777-7777-4777-8777-777777777777"),
		DedupMarked: true,
		IssueCommand: &IssueCommand{
			Title: "Existing issue",
		},
	}
	duplicate := db.Issue{
		ID:     uuidFromString(t, "88888888-8888-4888-8888-888888888888"),
		Number: 44,
		Title:  "Existing issue",
	}
	h.issues.result = service.IssueCreateResult{DuplicateIssue: &duplicate}
	h.issues.err = service.ErrActiveDuplicate

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("duplicate issue must be a product outcome, got error: %v", err)
	}
	if h.tasks.calls() != 0 {
		t.Fatalf("duplicate command must not enqueue a chat task, calls=%d", h.tasks.calls())
	}
	if h.typing.calls() != 0 {
		t.Fatalf("duplicate command must not start a processing indicator, calls=%d", h.typing.calls())
	}
	if !waitFor(time.Second, func() bool {
		for _, result := range h.replier.calls() {
			if result.IssueDuplicate && result.IssueID == duplicate.ID && result.IssueIdentifier == "MUL-44" && result.IssueWorkspaceSlug == "demo-web" && result.IssueTitle == duplicate.Title {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("duplicate result was not delivered to replier: %+v", h.replier.calls())
	}
	if !waitFor(time.Second, func() bool { return h.binder.boundMedia().MessageID.Valid }) {
		t.Fatalf("duplicate media was not finalized: %+v", h.binder.boundMedia())
	}
	if h.media.calls() != 0 {
		t.Fatalf("duplicate media unexpectedly invoked resolver, calls=%d", h.media.calls())
	}
	if got := h.binder.boundMedia().MediaRefs; len(got) != 0 {
		t.Fatalf("duplicate media unexpectedly persisted refs: %+v", got)
	}
	if got := h.binder.boundMedia().IssueID; got.Valid {
		t.Fatalf("duplicate media unexpectedly targeted existing issue %v", got)
	}
	if h.issues.attachmentsChanged.Load() != 0 {
		t.Fatalf("duplicate media published issue attachment changes = %d, want 0", h.issues.attachmentsChanged.Load())
	}
	h.tasks.mu.Lock()
	issuePromotions := len(h.tasks.issueTaskPromotions)
	h.tasks.mu.Unlock()
	if issuePromotions != 0 {
		t.Fatalf("duplicate media promoted a non-existent issue task, calls=%d", issuePromotions)
	}
}

func TestRouter_IssueCommand_ActiveDuplicateFinalizesWithoutWaitingForSessionMedia(t *testing.T) {
	h := newHarness(t)
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(releaseFirst) }) })
	h.media.resolve = func(_ context.Context, msg channel.InboundMessage) channel.InboundMessage {
		if msg.MessageID == "om-first" {
			close(firstStarted)
			<-releaseFirst
		}
		return msg
	}

	first := p2pMessage(t)
	first.MessageID = "om-first"
	if err := h.router.Handle(context.Background(), first); err != nil {
		t.Fatalf("first Handle: %v", err)
	}
	select {
	case <-firstStarted:
	case <-time.After(time.Second):
		t.Fatal("first session media job did not start")
	}

	duplicateMessageID := uuidFromString(t, "77777777-7777-4777-8777-777777777777")
	h.binder.appendResult = AppendResult{
		MessageID:   duplicateMessageID,
		DedupMarked: true,
		IssueCommand: &IssueCommand{
			Title: "Existing issue",
		},
	}
	duplicate := db.Issue{
		ID:     uuidFromString(t, "88888888-8888-4888-8888-888888888888"),
		Number: 44,
		Title:  "Existing issue",
	}
	h.issues.result = service.IssueCreateResult{DuplicateIssue: &duplicate}
	h.issues.err = service.ErrActiveDuplicate

	second := p2pMessage(t)
	second.MessageID = "om-duplicate"
	if err := h.router.Handle(context.Background(), second); err != nil {
		t.Fatalf("duplicate Handle: %v", err)
	}
	if !waitFor(time.Second, func() bool { return h.binder.boundMedia().MessageID == duplicateMessageID }) {
		t.Fatal("duplicate finalization waited behind the session's active media resolver")
	}
	if h.media.calls() != 1 {
		t.Fatalf("duplicate finalization invoked media resolver, calls=%d", h.media.calls())
	}
	if got := h.binder.boundMedia(); len(got.MediaRefs) != 0 || got.IssueID.Valid {
		t.Fatalf("duplicate finalization persisted media or targeted the issue: %+v", got)
	}

	releaseOnce.Do(func() { close(releaseFirst) })
	if !waitFor(time.Second, func() bool { return h.tasks.promotionCalls() == 2 }) {
		t.Fatalf("session media job did not finish after release, promotions=%d", h.tasks.promotionCalls())
	}
}

func TestRouter_MediaFinalizationExpiredDeadlineDoesNotLogResolutionFailure(t *testing.T) {
	h := newHarness(t)
	var logs bytes.Buffer
	h.router.logger = slog.New(slog.NewTextHandler(&logs, nil))
	messageID := uuidFromString(t, "77777777-7777-4777-8777-777777777777")

	h.router.resolveAndBindMedia(
		ResolverSet{Session: h.binder, Media: h.media},
		h.inst.inst,
		h.ident.id,
		messageID,
		p2pMessage(t),
		h.binder.ensureID,
		db.Issue{},
		pgtype.Text{},
		"",
		pgtype.UUID{},
		false,
		time.Now().Add(-time.Second),
	)

	if got := h.binder.boundMedia(); got.MessageID != messageID || len(got.MediaRefs) != 0 {
		t.Fatalf("expired finalize-only bind = %+v", got)
	}
	if h.media.calls() != 0 {
		t.Fatalf("finalize-only path invoked media resolver, calls=%d", h.media.calls())
	}
	if bytes.Contains(logs.Bytes(), []byte("media resolution incomplete")) {
		t.Fatalf("finalize-only path logged a media resolution failure: %s", logs.String())
	}
}

func TestRouter_IssueCommand_InfrastructureFailureRemainsError(t *testing.T) {
	h := newHarness(t)
	h.binder.appendResult = AppendResult{
		DedupMarked: true,
		IssueCommand: &IssueCommand{
			Title: "Unavailable issue",
		},
	}
	issueErr := errors.New("database unavailable")
	h.issues.err = issueErr

	err := h.router.Handle(context.Background(), p2pMessage(t))
	if !errors.Is(err, issueErr) {
		t.Fatalf("infrastructure failure = %v", err)
	}
	if h.tasks.calls() != 0 {
		t.Fatalf("failed issue command must not enqueue a chat task, calls=%d", h.tasks.calls())
	}
	if len(h.replier.calls()) != 0 {
		t.Fatalf("failed issue command must not emit a success outcome: %+v", h.replier.calls())
	}
}

func TestRouter_BareIssueReturnsUsageWithoutCreatingOrResolvingMedia(t *testing.T) {
	h := newHarness(t)
	h.binder.parseIssue = true
	msg := p2pMessage(t)
	msg.Text = "/issue"
	msg.CommandText = "/issue"
	msg.Type = channel.MsgTypeImage

	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("bare issue must be a product outcome, got error: %v", err)
	}
	if h.issues.called {
		t.Fatal("bare issue unexpectedly called IssueService.Create")
	}
	if h.tasks.calls() != 0 {
		t.Fatalf("bare issue unexpectedly enqueued a chat task, calls=%d", h.tasks.calls())
	}
	if h.media.calls() != 0 {
		t.Fatalf("bare issue unexpectedly resolved media, calls=%d", h.media.calls())
	}
	if !waitFor(time.Second, func() bool {
		calls := h.replier.calls()
		return len(calls) == 1 && calls[0].Outcome == OutcomeIssueUsage && calls[0].IssueUsageHadMedia
	}) {
		t.Fatalf("issue usage result was not delivered: %+v", h.replier.calls())
	}
}

func TestRouter_NULOnlyIssueTitleReturnsUsage(t *testing.T) {
	h := newHarness(t)
	h.binder.parseIssue = true
	msg := p2pMessage(t)
	msg.Text = "/issue \x00 \x00 "
	msg.CommandText = msg.Text
	msg.Type = channel.MsgTypeImage
	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("NUL-only title must return usage, got error: %v", err)
	}
	if h.issues.called || h.tasks.calls() != 0 || h.media.calls() != 0 {
		t.Fatalf("NUL-only title created issue=%v, chat tasks=%d, media resolutions=%d",
			h.issues.called, h.tasks.calls(), h.media.calls())
	}
	if !waitFor(time.Second, func() bool {
		calls := h.replier.calls()
		return len(calls) == 1 && calls[0].Outcome == OutcomeIssueUsage && calls[0].IssueUsageHadMedia
	}) {
		t.Fatalf("issue usage result was not delivered: %+v", h.replier.calls())
	}
}

func TestRouter_BareIssueWithoutMediaDoesNotRequestMediaResend(t *testing.T) {
	h := newHarness(t)
	h.binder.parseIssue = true
	h.media.noMedia = true
	msg := p2pMessage(t)
	msg.Text = "/issue"
	msg.CommandText = "/issue"

	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("bare issue must be a product outcome, got error: %v", err)
	}
	if !waitFor(time.Second, func() bool {
		calls := h.replier.calls()
		return len(calls) == 1 && calls[0].Outcome == OutcomeIssueUsage && !calls[0].IssueUsageHadMedia
	}) {
		t.Fatalf("plain issue usage result was not delivered: %+v", h.replier.calls())
	}
}

func TestRouter_IssueCommand_MediaTargetsCreatedIssue(t *testing.T) {
	for _, tc := range []struct {
		name        string
		text        string
		commandText string
		title       string
		description string
	}{
		{name: "image before command", text: "[Image]\n/issue 解读该架构图", commandText: "/issue 解读该架构图", title: "解读该架构图", description: ""},
		{name: "command before image", text: "/issue 解读这个架构图\n[Image]", commandText: "/issue 解读这个架构图", title: "解读这个架构图", description: "[Image]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			issueID := uuidFromString(t, "77777777-7777-7777-7777-777777777777")
			issueTaskID := uuidFromString(t, "88888888-8888-4888-8888-888888888888")
			h.binder.parseIssue = true
			h.binder.appendResult = AppendResult{
				MessageID:   uuidFromString(t, "99999999-9999-4999-8999-999999999999"),
				DedupMarked: true,
			}
			h.issues.result = service.IssueCreateResult{
				Issue:          db.Issue{ID: issueID, Number: 42, Title: tc.title},
				AssignedTaskID: issueTaskID,
			}
			msg := p2pMessage(t)
			msg.Type = channel.MsgTypeImage
			msg.Text = tc.text
			// DingTalk omits its adapter-generated image marker from the command
			// source, regardless of whether the image precedes or follows the text.
			msg.CommandText = tc.commandText

			if err := h.router.Handle(context.Background(), msg); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if h.issues.params.Title != tc.title {
				t.Fatalf("created issue title = %q, want %q", h.issues.params.Title, tc.title)
			}
			if h.issues.params.Description.String != tc.description || h.issues.params.Description.Valid != (tc.description != "") {
				t.Fatalf("created issue description = %#v, want %q", h.issues.params.Description, tc.description)
			}
			if !waitFor(time.Second, func() bool { return len(h.binder.boundMedia().MediaRefs) == 1 }) {
				t.Fatalf("resolved media not bound: %+v", h.binder.boundMedia())
			}
			if got := h.binder.boundMedia().IssueID; got != issueID {
				t.Fatalf("media target issue = %v, want %v", got, issueID)
			}
			if got := h.binder.boundMedia().IssueDescriptionBase; !got.Valid || got.String != tc.description {
				t.Fatalf("media description base = %#v, want valid %q", got, tc.description)
			}
			if h.issues.opts.AssignedAgentRunFireAt.IsZero() {
				t.Fatal("media-backed /issue must defer its assigned-agent task")
			}
			if !waitFor(time.Second, func() bool {
				h.tasks.mu.Lock()
				defer h.tasks.mu.Unlock()
				return len(h.tasks.issueTaskPromotions) == 1
			}) {
				t.Fatal("deferred issue task was not promoted after media binding")
			}
			h.tasks.mu.Lock()
			gotTaskID := h.tasks.issueTaskPromotions[0]
			h.tasks.mu.Unlock()
			if gotTaskID != issueTaskID {
				t.Fatalf("promoted issue task = %v, want %v", gotTaskID, issueTaskID)
			}
			if !waitFor(time.Second, func() bool { return h.issues.attachmentsChanged.Load() == 1 }) {
				t.Fatalf("attachment change events = %d, want 1", h.issues.attachmentsChanged.Load())
			}
		})
	}
}

func TestRouter_IssueCommand_WithoutMediaKeepsImmediateAssignedTask(t *testing.T) {
	h := newHarness(t)
	h.media.noMedia = true
	h.binder.appendResult = AppendResult{
		DedupMarked: true,
		IssueCommand: &IssueCommand{
			Title: "Fix broken layout",
		},
	}
	h.issues.result = service.IssueCreateResult{
		Issue: db.Issue{ID: uuidFromString(t, "77777777-7777-7777-7777-777777777777"), Number: 42, Title: "Fix broken layout"},
	}

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !h.issues.opts.AssignedAgentRunFireAt.IsZero() {
		t.Fatalf("text-only /issue unexpectedly deferred its assigned task until %v", h.issues.opts.AssignedAgentRunFireAt)
	}
	h.tasks.mu.Lock()
	promotions := len(h.tasks.issueTaskPromotions)
	h.tasks.mu.Unlock()
	if promotions != 0 {
		t.Fatalf("text-only /issue task promotions = %d, want 0", promotions)
	}
}

func TestRouter_IssueCommand_BindFailurePromotesDeferredTaskWithoutAttachmentEvent(t *testing.T) {
	h := newHarness(t)
	issueTaskID := uuidFromString(t, "88888888-8888-4888-8888-888888888888")
	h.binder.appendResult = AppendResult{
		DedupMarked: true,
		IssueCommand: &IssueCommand{
			Title: "Fix broken layout",
		},
	}
	h.binder.bindErr = errors.New("attachment write failed")
	h.issues.result = service.IssueCreateResult{
		Issue:          db.Issue{ID: uuidFromString(t, "77777777-7777-7777-7777-777777777777"), Number: 42, Title: "Fix broken layout"},
		AssignedTaskID: issueTaskID,
	}

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !waitFor(time.Second, func() bool {
		h.tasks.mu.Lock()
		defer h.tasks.mu.Unlock()
		return len(h.tasks.issueTaskPromotions) == 1
	}) {
		t.Fatal("failed attachment bind left the issue task deferred")
	}
	if h.issues.attachmentsChanged.Load() != 0 {
		t.Fatalf("attachment change events after failed bind = %d, want 0", h.issues.attachmentsChanged.Load())
	}
}

func TestRouter_GroupSessionCreatorIsInstaller(t *testing.T) {
	h := newHarness(t)
	msg := p2pMessage(t)
	msg.Source.ChatType = channel.ChatTypeGroup
	msg.AddressedToBot = true
	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if h.binder.lastEnsure.Sender != h.inst.inst.InstallerUserID {
		t.Fatalf("group session creator must be the installer")
	}
	// And the run initiator is the sender, not the installer.
	if !waitFor(time.Second, h.tasks.wasCalled) || h.tasks.initiatorArg() != h.ident.id.UserID {
		t.Fatalf("run initiator must be the message sender")
	}
}

func TestRouter_P2PSessionCreatorIsSender(t *testing.T) {
	h := newHarness(t)
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if h.binder.lastEnsure.Sender != h.ident.id.UserID {
		t.Fatalf("p2p session creator must be the sender")
	}
}

func TestRouter_FlushOffline_RepliesAgentOffline(t *testing.T) {
	h := newHarness(t)
	h.tasks.err = service.ErrChatTaskAgentNoRuntime
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !waitFor(time.Second, func() bool {
		for _, r := range h.replier.calls() {
			if r.Outcome == OutcomeAgentOffline {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("agent-no-runtime must emit an AgentOffline reply")
	}
	// Inline failed enqueue precedes the detached ingestion hook. Its persisted
	// settlement boundary must suppress that later Add without a task event.
	if !waitFor(time.Second, func() bool { return h.typing.settledCalls() == 1 }) {
		t.Fatalf("offline flush must clear the typing indicator, got %d OnSettled calls", h.typing.settledCalls())
	}
	if !waitFor(time.Second, func() bool { return h.typing.calls() == 1 }) {
		t.Fatal("detached ingestion hook did not run")
	}
	h.typing.mu.Lock()
	defer h.typing.mu.Unlock()
	if h.typing.settledScope.ThroughMessageID != h.binder.appendResult.MessageID || h.typing.settledScope.WorkspaceID != h.inst.inst.WorkspaceID || h.typing.settledScope.InstallationID != h.inst.inst.ID {
		t.Fatalf("failed flush lost its durable input boundary: %+v", h.typing.settledScope)
	}
	if len(h.typing.sequence) != 2 || h.typing.sequence[0] != "settled" || h.typing.sequence[1] != "ingested" {
		t.Fatalf("unexpected inline flush/async Add ordering: %+v", h.typing.sequence)
	}

}

// A run queued for an offline runtime answers nothing until the runtime is
// back, so the sender has to hear that, whichever path queued it.
func TestRouter_QueuedRunForOfflineRuntimeSaysSo(t *testing.T) {
	for _, tt := range []struct {
		name       string
		text       string
		offline    bool
		lookupErr  error
		wantNotice int
	}{
		{name: "message, runtime offline", text: "hello", offline: true, wantNotice: 1},
		{name: "message, runtime online", text: "hello"},
		{name: "message, lookup fails", text: "hello", offline: true, lookupErr: errors.New("db down")},
		{name: "new chat, runtime offline", text: "/new plan the launch", offline: true, wantNotice: 1},
		{name: "new chat, runtime online", text: "/new plan the launch"},
		{name: "new chat, lookup fails", text: "/new plan the launch", offline: true, lookupErr: errors.New("db down")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.media.noMedia = true
			h.tasks.runtimeOffline, h.tasks.runtimeErr = tt.offline, tt.lookupErr
			msg := p2pMessage(t)
			msg.Text = tt.text
			if err := h.router.Handle(context.Background(), msg); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if !waitFor(time.Second, func() bool { return h.tasks.calls() == 1 }) {
				t.Fatalf("task enqueue calls = %d, want 1", h.tasks.calls())
			}
			h.router.replyWg.Wait()
			notices := func() (n int) {
				for _, r := range h.replier.calls() {
					if r.Outcome == OutcomeAgentWaiting {
						n++
					}
				}
				return n
			}
			waitFor(100*time.Millisecond, func() bool { return notices() > tt.wantNotice })
			if got := notices(); got != tt.wantNotice {
				t.Fatalf("waiting notices = %d, want %d; replies = %+v", got, tt.wantNotice, h.replier.calls())
			}
			if h.typing.settledCalls() != 0 {
				t.Fatal("the run is still queued, its typing indicator must stay")
			}
		})
	}
}

func TestRouter_FlushArchived_ClearsTyping(t *testing.T) {
	h := newHarness(t)
	h.tasks.err = service.ErrChatTaskAgentArchived
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !waitFor(time.Second, func() bool { return h.typing.settledCalls() == 1 }) {
		t.Fatalf("archived flush must clear the typing indicator, got %d OnSettled calls", h.typing.settledCalls())
	}
}

// TestRouter_FlushSessionArchived_ClearsTypingAndSaysNothing pins what the
// flush does with the refusal EnqueueChatTask returns when the session was
// archived while the debounce window was still open. Two things have to be
// true, and the second is the one worth a test: the typing indicator must be
// cleared here (no task will exist, so the bus-driven clear can never fire),
// and nothing may be posted back — the archive deleted the channel binding
// before this flush ran, so a notice would be addressed to a room that is no
// longer bound to this conversation. The error is not one of the two the
// switch names, so it falls to the default log branch and says nothing, which
// is the behaviour this test holds in place.
func TestRouter_FlushSessionArchived_ClearsTypingAndSaysNothing(t *testing.T) {
	h := newHarness(t)
	h.tasks.err = service.ErrChatSessionArchived
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !waitFor(time.Second, func() bool { return h.typing.settledCalls() == 1 }) {
		t.Fatalf("an archived-session flush must clear the typing indicator, got %d OnSettled calls", h.typing.settledCalls())
	}
	// The ingest ACK is the only reply this message is entitled to; anything
	// else came from the flush. Waiting the window out is the assertion —
	// waitFor returns false only if it never happened.
	spoke := func() (Result, bool) {
		for _, r := range h.replier.calls() {
			if r.Outcome != OutcomeIngested {
				return r, true
			}
		}
		return Result{}, false
	}
	if waitFor(200*time.Millisecond, func() bool { _, ok := spoke(); return ok }) {
		reply, _ := spoke()
		t.Fatalf("archived-session flush posted %q into a room the archive had already unbound", reply.Outcome)
	}
}

func TestRouter_FlushSuccess_DoesNotClearTyping(t *testing.T) {
	h := newHarness(t)
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !waitFor(time.Second, h.tasks.wasCalled) {
		t.Fatalf("a healthy session must enqueue a task")
	}
	// A successfully enqueued task is cleared by the platform's bus-driven
	// handler on chat-done / task-failed, NOT by the flush.
	if h.typing.settledCalls() != 0 {
		t.Fatalf("successful flush must not clear the typing indicator, got %d OnSettled calls", h.typing.settledCalls())
	}
	bindingIDs, routeRevisions := h.tasks.routeArgs()
	if len(bindingIDs) != 1 || bindingIDs[0] != uid(80) || len(routeRevisions) != 1 || routeRevisions[0] != 2 {
		t.Fatalf("flush route proof = %+v/%v, want binding 80 revision 2", bindingIDs, routeRevisions)
	}
}

func TestRouter_ImplicitFirstTurnPublishesSessionCreated(t *testing.T) {
	h := newHarness(t)
	h.binder.appendResult.BecameVisible = true
	h.binder.appendResult.InitialTitle = "hello"

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	h.lifecycle.mu.Lock()
	defer h.lifecycle.mu.Unlock()
	if len(h.lifecycle.started) != 1 {
		t.Fatalf("created events = %d, want 1", len(h.lifecycle.started))
	}
	event := h.lifecycle.started[0]
	if event.SessionID != h.binder.ensureID || event.RouteRevision != h.binder.appendResult.RouteRevision || event.Title != "hello" {
		t.Fatalf("created event = %+v", event)
	}
}

func TestRouter_ForceFresh_Propagates(t *testing.T) {
	h := newHarness(t)
	msg := p2pMessage(t)
	msg.ForceFresh = true
	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !waitFor(time.Second, h.tasks.wasCalled) || !h.tasks.freshArg() {
		t.Fatalf("ForceFresh must propagate to EnqueueChatTask")
	}
}

func TestRouter_ClearCommand_ForcesFreshAndStripsDirective(t *testing.T) {
	h := newHarness(t)
	msg := p2pMessage(t)
	msg.Source.ChannelType = channel.Type("test-channel")
	msg.Text = "/clear answer with the current model"
	h.router.Register(msg.Source.ChannelType, ResolverSet{
		Installation: h.inst,
		Identity:     h.ident,
		Dedup:        h.dedup,
		Session:      h.binder,
		Audit:        h.audit,
		OriginType:   "test_chat",
	})

	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !h.tasks.freshArg() {
		t.Fatal("/clear must enqueue a fresh provider session")
	}
	if got := h.binder.lastAppend.Message.Text; got != "answer with the current model" {
		t.Fatalf("appended text=%q, want command stripped", got)
	}
	if got := h.binder.lastAppend.Message.CommandText; got != "/clear answer with the current model" {
		t.Fatalf("command text=%q, want original user text", got)
	}
}

func TestRouter_BareNewStartsExplicitSessionWithoutEmptyTurn(t *testing.T) {
	h := newHarness(t)
	h.media.noMedia = true
	msg := p2pMessage(t)
	msg.Text = "/new"
	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if h.binder.startCalls != 1 || h.binder.lastStart.PersistMessage {
		t.Fatalf("start calls=%d persist=%v", h.binder.startCalls, h.binder.lastStart.PersistMessage)
	}
	if h.tasks.wasCalled() || h.typing.calls() != 0 {
		t.Fatal("bare /new must not enqueue a task or start typing")
	}
	if len(h.lifecycle.started) != 1 || h.lifecycle.started[0].SessionID != h.binder.ensureID {
		t.Fatalf("chat-start lifecycle events=%+v", h.lifecycle.started)
	}
}

func TestRouter_NewBodyIsFirstOrdinaryTurnAndEnqueuedAtomically(t *testing.T) {
	h := newHarness(t)
	h.media.noMedia = true
	msg := p2pMessage(t)
	msg.Text = "/new /issue investigate deploy"
	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if h.binder.startCalls != 1 || !h.binder.lastStart.PersistMessage {
		t.Fatalf("start calls=%d persist=%v", h.binder.startCalls, h.binder.lastStart.PersistMessage)
	}
	if got := h.binder.lastStart.Message.Text; got != "/issue investigate deploy" {
		t.Fatalf("first turn=%q", got)
	}
	if h.issues.called {
		t.Fatal("/new body must not be reparsed as an /issue command")
	}
	if !h.tasks.wasPrepared() || !h.tasks.wasCalled() || h.tasks.calls() != 1 {
		t.Fatalf("prepared=%v calls=%d", h.tasks.wasPrepared(), h.tasks.calls())
	}
	if h.binder.lastStart.BeforeCommit == nil {
		t.Fatal("/new task enqueue was not attached to the route-creation transaction")
	}
}

func TestRouter_PreNormalizedMediaNewStartsSessionWithoutPersistingDirective(t *testing.T) {
	h := newHarness(t)
	msg := p2pMessage(t)
	msg.Type = channel.MsgTypeImage
	msg.Text = "[Image]\n点评一下"
	msg.CommandText = "/new\n点评一下"

	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if h.binder.startCalls != 1 || !h.binder.lastStart.PersistMessage {
		t.Fatalf("start calls=%d persist=%v", h.binder.startCalls, h.binder.lastStart.PersistMessage)
	}
	if got := h.binder.lastStart.Message.Text; got != "[Image]\n点评一下" {
		t.Fatalf("first turn=%q, want normalized rich-media body", got)
	}
	if got := h.binder.lastStart.Message.CommandText; got != "点评一下" {
		t.Fatalf("command source=%q, want consumed /new body", got)
	}
}

func TestRouter_PreNormalizedMediaBeforeBareNewStartsSession(t *testing.T) {
	h := newHarness(t)
	msg := p2pMessage(t)
	msg.Type = channel.MsgTypeImage
	msg.Text = "[Image]"
	msg.CommandText = "/new"

	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if h.binder.startCalls != 1 || !h.binder.lastStart.PersistMessage {
		t.Fatalf("start calls=%d persist=%v, want media turn in a new Chat", h.binder.startCalls, h.binder.lastStart.PersistMessage)
	}
	if got := h.binder.lastStart.Message.Text; got != "[Image]" {
		t.Fatalf("first turn=%q, want image without the consumed directive", got)
	}
	if got := h.binder.lastStart.Message.CommandText; got != "" {
		t.Fatalf("command source=%q, want consumed bare /new", got)
	}
}

func TestRouter_GroupChatKeepsInstallerAsCreatorAndSenderAsInitiator(t *testing.T) {
	h := newHarness(t)
	h.media.noMedia = true
	msg := p2pMessage(t)
	msg.Source.ChatType = channel.ChatTypeGroup
	msg.AddressedToBot = true
	msg.Text = "/new start a group topic"

	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if h.binder.lastStart.Creator != h.inst.inst.InstallerUserID {
		t.Fatalf("group Chat creator=%v, want installer %v", h.binder.lastStart.Creator, h.inst.inst.InstallerUserID)
	}
	if h.binder.lastStart.Sender != h.ident.id.UserID {
		t.Fatalf("group Chat initiator=%v, want sender %v", h.binder.lastStart.Sender, h.ident.id.UserID)
	}
}

func TestRouter_ChatTaskPreparationFailureDoesNotStartSession(t *testing.T) {
	h := newHarness(t)
	h.media.noMedia = true
	h.tasks.prepareErr = errors.New("database unavailable")
	msg := p2pMessage(t)
	msg.Text = "/new prepare outside transaction"
	err := h.router.Handle(context.Background(), msg)
	if !errors.Is(err, h.tasks.prepareErr) {
		t.Fatalf("Handle error=%v, want the preparation failure", err)
	}
	if !h.tasks.wasPrepared() || h.tasks.wasCalled() {
		t.Fatalf("prepared=%v enqueue=%v", h.tasks.wasPrepared(), h.tasks.wasCalled())
	}
	if h.binder.startCalls != 0 {
		t.Fatalf("StartSession calls=%d, want 0", h.binder.startCalls)
	}
}

// An agent that cannot run is a state the sender is told about. Returned as an
// error, it makes the adapter redeliver the same message over and over, and on
// Telegram nothing behind that message is handled.
func TestRouter_ChatStartWithUnavailableAgentKeepsTheMessageAndSaysSo(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want Outcome
	}{
		{service.ErrChatTaskAgentNoRuntime, OutcomeAgentOffline},
		{service.ErrChatTaskAgentArchived, OutcomeAgentArchived},
	} {
		t.Run(string(tt.want), func(t *testing.T) {
			h := newHarness(t)
			h.media.noMedia = true
			h.tasks.prepareErr, h.tasks.err = tt.err, tt.err
			msg := p2pMessage(t)
			msg.Text = "/new plan the launch"
			if err := h.router.Handle(context.Background(), msg); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if h.binder.startCalls != 1 || !h.binder.lastStart.PersistMessage || h.binder.lastStart.Message.Text != "plan the launch" {
				t.Fatalf("StartSession calls=%d params=%+v, want the message kept in one new Chat", h.binder.startCalls, h.binder.lastStart)
			}
			if !waitFor(time.Second, func() bool {
				for _, r := range h.replier.calls() {
					if r.Outcome == tt.want {
						return true
					}
				}
				return false
			}) {
				t.Fatalf("replies = %+v, want %s", h.replier.calls(), tt.want)
			}
		})
	}
}

func TestRouter_ChatStartRetriesOneRouteConflictWithoutDuplicateTask(t *testing.T) {
	h := newHarness(t)
	h.media.noMedia = true
	h.binder.startErrs = []error{ErrRouteChanged, nil}
	msg := p2pMessage(t)
	msg.Text = "/new retry this turn"

	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if h.binder.startCalls != 2 {
		t.Fatalf("StartSession calls = %d, want one retry", h.binder.startCalls)
	}
	if h.tasks.calls() != 1 {
		t.Fatalf("task enqueue calls = %d, want only the committed attempt", h.tasks.calls())
	}
	if len(h.lifecycle.started) != 1 {
		t.Fatalf("chat-start lifecycle events = %d, want one", len(h.lifecycle.started))
	}
}

func TestRouter_ChatStartCapsPersistentRouteConflictsAndReleasesClaim(t *testing.T) {
	h := newHarness(t)
	h.media.noMedia = true
	h.binder.startErr = ErrRouteChanged
	msg := p2pMessage(t)
	msg.Text = "/new cannot stabilize"

	err := h.router.Handle(context.Background(), msg)
	if !errors.Is(err, ErrRouteChanged) {
		t.Fatalf("Handle error = %v, want route conflict", err)
	}
	if h.binder.startCalls != maxRouteChangeRetries {
		t.Fatalf("StartSession calls = %d, want cap %d", h.binder.startCalls, maxRouteChangeRetries)
	}
	if h.tasks.calls() != 0 || len(h.lifecycle.started) != 0 {
		t.Fatalf("failed route wrote side effects: tasks=%d lifecycle=%d", h.tasks.calls(), len(h.lifecycle.started))
	}
	if h.dedup.releases() != 1 || h.dedup.marks() != 0 {
		t.Fatalf("dedup finalize = releases:%d marks:%d, want 1/0", h.dedup.releases(), h.dedup.marks())
	}
}

func TestRouter_ClearCommandDoesNotReparseStrippedBodyAsIssue(t *testing.T) {
	tests := []struct {
		name        string
		channelType channel.Type
		text        string
		commandText string
		forceFresh  bool
	}{
		{
			name:        "Slack same line",
			channelType: channel.Type("slack"),
			text:        "/clear /issue investigate deploy",
			commandText: "/clear /issue investigate deploy",
		},
		{
			name:        "Slack next line",
			channelType: channel.Type("slack"),
			text:        "/clear\n/issue investigate deploy",
			commandText: "/clear\n/issue investigate deploy",
		},
		{
			name:        "Feishu same line",
			channelType: channel.TypeFeishu,
			text:        "/issue investigate deploy",
			commandText: "/clear /issue investigate deploy",
			forceFresh:  true,
		},
		{
			name:        "Feishu next line",
			channelType: channel.TypeFeishu,
			text:        "/issue investigate deploy",
			commandText: "/clear\n/issue investigate deploy",
			forceFresh:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.binder.parseIssue = true
			msg := p2pMessage(t)
			msg.Source.ChannelType = tc.channelType
			msg.Text = tc.text
			msg.CommandText = tc.commandText
			msg.ForceFresh = tc.forceFresh
			if tc.channelType == channel.Type("slack") {
				h.router.Register(channel.Type("slack"), ResolverSet{
					Installation: h.inst,
					Identity:     h.ident,
					Dedup:        h.dedup,
					Session:      h.binder,
					Audit:        h.audit,
					OriginType:   "slack_chat",
				})
			}

			if err := h.router.Handle(context.Background(), msg); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if h.issues.called {
				t.Fatal("/clear must not be re-parsed as /issue after its directive is stripped")
			}
			if !h.binder.lastAppend.Message.ForceFresh {
				t.Fatal("/clear must still request a fresh provider session")
			}
		})
	}
}

func TestRouter_AdapterFreshBodyIsNotParsedAgain(t *testing.T) {
	h := newHarness(t)
	msg := p2pMessage(t)
	msg.ForceFresh = true
	msg.Text = "<recent_context>\n/clear from history\n</recent_context>\n\ncurrent prompt"
	msg.CommandText = "/clear current prompt"

	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := h.binder.lastAppend.Message.Text; got != msg.Text {
		t.Fatalf("adapter-enriched body changed: got %q want %q", got, msg.Text)
	}
}

func TestRouter_BareFreshPersistsIntentAndRepliesWithoutEmptyTurn(t *testing.T) {
	h := newHarness(t)
	h.media.noMedia = true

	reset := p2pMessage(t)
	reset.Text = "/clear"
	if err := h.router.Handle(context.Background(), reset); err != nil {
		t.Fatalf("bare fresh Handle: %v", err)
	}
	if h.binder.appendedParams().Message.MessageID != "" {
		t.Fatal("bare fresh must not append an empty user message")
	}
	if h.tasks.wasCalled() {
		t.Fatal("bare fresh must not schedule an empty agent run")
	}
	if h.typing.calls() != 0 {
		t.Fatal("bare fresh must not start a typing indicator without a run")
	}
	if h.dedup.marks() != 1 {
		t.Fatalf("bare fresh dedup marks = %d, want 1", h.dedup.marks())
	}
	if h.binder.pendingFreshCalls() != 1 {
		t.Fatalf("pending fresh writes = %d, want 1", h.binder.pendingFreshCalls())
	}
	if !waitFor(time.Second, func() bool {
		calls := h.replier.calls()
		return len(calls) == 1 && calls[0].Outcome == OutcomeFreshPending
	}) {
		t.Fatalf("fresh-pending result was not delivered: %+v", h.replier.calls())
	}
}

func TestRouter_AdapterBareFreshUsesOriginalCommandText(t *testing.T) {
	h := newHarness(t)
	h.media.noMedia = true

	reset := p2pMessage(t)
	reset.Text = "<recent_context>old topic</recent_context>"
	reset.CommandText = "/clear"
	reset.ForceFresh = true
	if err := h.router.Handle(context.Background(), reset); err != nil {
		t.Fatalf("bare fresh Handle: %v", err)
	}
	if h.binder.appendedParams().Message.MessageID != "" {
		t.Fatal("adapter-enriched bare fresh must not append a user message")
	}
	if h.tasks.wasCalled() {
		t.Fatal("adapter-enriched bare fresh must not schedule an empty agent run")
	}
	if h.binder.pendingFreshCalls() != 1 {
		t.Fatalf("pending fresh writes = %d, want 1", h.binder.pendingFreshCalls())
	}
}

func TestRouter_BareFreshPersistenceFailureDoesNotAcknowledge(t *testing.T) {
	h := newHarness(t)
	h.media.noMedia = true
	h.binder.pendingErr = errors.New("database unavailable")

	reset := p2pMessage(t)
	reset.Text = "/clear"
	if err := h.router.Handle(context.Background(), reset); err == nil {
		t.Fatal("bare fresh must fail when its durable intent cannot be stored")
	}
	if len(h.replier.calls()) != 0 {
		t.Fatalf("failed persistence emitted a success reply: %+v", h.replier.calls())
	}
}

func TestRouter_DrainJoinsReplies(t *testing.T) {
	h := newHarness(t)
	h.ident.err = ErrSenderUnbound // triggers a NeedsBinding reply goroutine
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	done := make(chan struct{})
	go func() { h.router.Drain(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Drain did not join the reply goroutine")
	}
	if len(h.replier.calls()) != 1 {
		t.Fatalf("expected exactly one reply after drain, got %d", len(h.replier.calls()))
	}
}

func TestRouter_MediaConcurrencyCapAppliesAcrossSessions(t *testing.T) {
	h := newHarness(t)
	h.router = NewRouter(h.issues, h.tasks, h.reader, RouterConfig{MediaConcurrency: 1, Logger: discardLogger()})
	release := make(chan struct{})
	h.media.resolve = func(ctx context.Context, msg channel.InboundMessage) channel.InboundMessage {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return msg
	}
	h.router.Register(channel.TypeFeishu, ResolverSet{
		Installation: h.inst,
		Identity:     h.ident,
		Dedup:        h.dedup,
		Session:      h.binder,
		Audit:        h.audit,
		Replier:      h.replier,
		Typing:       h.typing,
		Media:        h.media,
		OriginType:   "lark_chat",
	})

	first := p2pMessage(t)
	first.MessageID = "m1"
	if err := h.router.Handle(context.Background(), first); err != nil {
		t.Fatalf("first Handle: %v", err)
	}
	if !waitFor(time.Second, func() bool { return h.media.calls() == 1 }) {
		t.Fatalf("first media job did not start, calls=%d", h.media.calls())
	}

	// A different session gets its own queue; only the global cap gates it.
	h.binder.ensureID = uuidFromString(t, "77777777-7777-4777-8777-777777777777")
	second := p2pMessage(t)
	second.MessageID = "m2"
	second.Source.ChatID = "oc_chat_b"
	if err := h.router.Handle(context.Background(), second); err != nil {
		t.Fatalf("second Handle: %v", err)
	}
	if waitFor(150*time.Millisecond, func() bool { return h.media.calls() == 2 }) {
		t.Fatal("second media job ran while the only concurrency slot was held")
	}

	close(release)
	if !waitFor(time.Second, func() bool { return h.media.calls() == 2 }) {
		t.Fatalf("second media job never ran after the slot freed, calls=%d", h.media.calls())
	}
}

func TestRouter_DrainHonorsDeadlineWhenMediaResolverIgnoresCancellation(t *testing.T) {
	h := newHarness(t)
	release := make(chan struct{})
	started := make(chan struct{})
	h.media.resolve = func(_ context.Context, msg channel.InboundMessage) channel.InboundMessage {
		close(started)
		<-release
		return msg
	}

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("media resolver did not start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if h.router.Drain(ctx) {
		t.Fatal("Drain reported completion for a wedged media resolver")
	}
	close(release)
}

func TestRouter_EmptyMessageID_SkipsDedup(t *testing.T) {
	h := newHarness(t)
	msg := p2pMessage(t)
	msg.MessageID = ""
	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if h.dedup.claimCalls != 0 {
		t.Fatalf("empty message id must skip the dedup claim, got %d", h.dedup.claimCalls)
	}
	if !waitFor(time.Second, h.tasks.wasCalled) {
		t.Fatalf("message must still ingest without a dedup key")
	}
}

// A media job whose budget expires while it is still QUEUED (waiting for the
// global slot) must not wait for the front of the line: it finalizes the
// placeholder (marker clear + promotion) immediately, without ever invoking
// the resolver, while the slot holder keeps running.
func TestRouter_MediaQueueWaitExpiryFinalizesWithoutResolving(t *testing.T) {
	h := newHarness(t)
	h.router = NewRouter(h.issues, h.tasks, h.reader, RouterConfig{MediaConcurrency: 1, MediaTimeout: 150 * time.Millisecond, Logger: discardLogger()})
	release := make(chan struct{})
	firstStarted := make(chan struct{})
	h.media.resolve = func(_ context.Context, msg channel.InboundMessage) channel.InboundMessage {
		if msg.MessageID == "m1" {
			close(firstStarted)
			// Deliberately ignores ctx: the slot must stay held past m2's
			// expiry so m2 deterministically expires while QUEUED.
			<-release
		}
		return msg
	}
	h.router.Register(channel.TypeFeishu, ResolverSet{
		Installation: h.inst,
		Identity:     h.ident,
		Dedup:        h.dedup,
		Session:      h.binder,
		Audit:        h.audit,
		Replier:      h.replier,
		Typing:       h.typing,
		Media:        h.media,
		OriginType:   "lark_chat",
	})

	first := p2pMessage(t)
	first.MessageID = "m1"
	if err := h.router.Handle(context.Background(), first); err != nil {
		t.Fatalf("first Handle: %v", err)
	}
	select {
	case <-firstStarted:
	case <-time.After(time.Second):
		t.Fatal("first media job did not start")
	}

	// Second job (another session) queues behind the only slot and expires
	// there; it must finalize while the slot is still held.
	h.binder.ensureID = uuidFromString(t, "77777777-7777-4777-8777-777777777777")
	second := p2pMessage(t)
	second.MessageID = "m2"
	second.Source.ChatID = "oc_chat_b"
	if err := h.router.Handle(context.Background(), second); err != nil {
		t.Fatalf("second Handle: %v", err)
	}
	if !waitFor(2*time.Second, func() bool { return h.tasks.promotionCalls() >= 1 }) {
		t.Fatal("expired queued job did not finalize while the slot was held")
	}
	if h.media.calls() != 1 {
		t.Fatalf("expired job must not invoke the resolver, calls=%d", h.media.calls())
	}
	close(release)
	if !waitFor(2*time.Second, func() bool { return h.tasks.promotionCalls() == 2 }) {
		t.Fatalf("slot holder promotion missing, promotions=%d", h.tasks.promotionCalls())
	}
}

// The local resolve budget must start BEFORE the append transaction: the DB
// anchors the durable fallback at insert-time now(), so a budget started
// post-commit would outlive the fallback by the append latency and let the
// task fire while the resolver still runs. With a slow append, the resolver's
// context deadline must still be measured from the pre-append instant.
func TestRouter_MediaDeadlineStartsBeforeAppend(t *testing.T) {
	h := newHarness(t)
	const timeout = 300 * time.Millisecond
	const appendLatency = 150 * time.Millisecond
	h.router = NewRouter(h.issues, h.tasks, h.reader, RouterConfig{MediaTimeout: timeout, Logger: discardLogger()})
	h.binder.appendDelay = appendLatency
	deadlines := make(chan time.Time, 1)
	h.media.resolve = func(ctx context.Context, msg channel.InboundMessage) channel.InboundMessage {
		if d, ok := ctx.Deadline(); ok {
			deadlines <- d
		}
		return msg
	}
	h.router.Register(channel.TypeFeishu, ResolverSet{
		Installation: h.inst,
		Identity:     h.ident,
		Dedup:        h.dedup,
		Session:      h.binder,
		Audit:        h.audit,
		Replier:      h.replier,
		Typing:       h.typing,
		Media:        h.media,
		OriginType:   "lark_chat",
	})

	start := time.Now()
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	select {
	case d := <-deadlines:
		// Started pre-append: deadline ≈ start+timeout. Started post-append it
		// would be ≥ start+appendLatency+timeout; the midpoint separates them.
		if limit := start.Add(timeout + appendLatency/2); d.After(limit) {
			t.Fatalf("resolve deadline %v exceeds %v — local budget started after the append", d.Sub(start), timeout+appendLatency/2)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resolver did not run")
	}
}

func TestRouter_MediaBindPersistBodyOnlyWhenResolverChangedText(t *testing.T) {
	for _, tc := range []struct {
		name    string
		resolve func(context.Context, channel.InboundMessage) channel.InboundMessage
		body    string
		want    bool
	}{
		{
			name: "changed text without refs",
			resolve: func(_ context.Context, msg channel.InboundMessage) channel.InboundMessage {
				msg.Text += " (not attached)"
				return msg
			},
			body: "hello (not attached)",
			want: true,
		},
		{
			name: "unchanged text",
			resolve: func(_ context.Context, msg channel.InboundMessage) channel.InboundMessage {
				return msg
			},
			body: "hello",
			want: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.media.resolve = tc.resolve
			if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !waitFor(time.Second, func() bool { return h.binder.boundMedia().Body == tc.body }) {
				t.Fatalf("bound body = %q, want %q", h.binder.boundMedia().Body, tc.body)
			}
			if got := h.binder.boundMedia().PersistBody; got != tc.want {
				t.Fatalf("PersistBody = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGroupFollowUpPinsRouteAndReleasesOnLookupFailure(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		lookupErr, appendErr error
		denied               bool
		drop                 DropReason
	}{
		{name: "lookup failure", lookupErr: errors.New("unavailable")},
		{name: "route replaced before append", appendErr: ErrRouteChanged, drop: DropReasonNotAddressedInGroup},
		{name: "invoke denied", denied: true, drop: DropReasonInvokeDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			msg := p2pMessage(t)
			msg.Source.ChatType = channel.ChatTypeGroup
			msg.AddressedToBot = false
			msg.Source.ThreadID = "root"
			h.tasks.denyInvoke = tc.denied
			h.binder.appendErr = tc.appendErr
			set := h.router.sets[msg.Source.ChannelType]
			set.GroupFollowUp = func(context.Context, ResolvedInstallation, channel.InboundMessage) (pgtype.UUID, error) {
				return uid(55), tc.lookupErr
			}
			res, _, err := h.router.dispatch(t.Context(), set, msg, false, false)
			if h.binder.ensureCalls != 0 || h.binder.startCalls != 0 || h.tasks.wasCalled() {
				t.Fatal("follow-up created a route or scheduled a task")
			}
			if tc.lookupErr != nil {
				if !errors.Is(err, tc.lookupErr) || h.dedup.releases() != 1 || h.dedup.marks() != 0 {
					t.Fatalf("lookup failure must release the claim, got %v", err)
				}
				return
			}
			if err != nil || res.Outcome != OutcomeDropped || res.DropReason != tc.drop || h.dedup.marks() != 1 {
				t.Fatalf("expected silent drop %s, got %+v, %v", tc.drop, res, err)
			}
			if tc.appendErr != nil && h.binder.appendedParams().SessionID != uid(55) {
				t.Fatal("did not use the pinned session")
			}
		})
	}
}
