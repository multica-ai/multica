package engine

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// This file defines the pluggable seams the Router runs the inbound pipeline
// through. Everything platform-specific lives behind these interfaces; a
// platform registers a ResolverSet and the channel-agnostic Router stays
// unchanged. The Feishu implementation is the first ResolverSet.

// Outcome categorizes what the Router decided to do with an inbound message.
// Values match the legacy lark outcomes 1:1 so behavior and dashboards carry
// over unchanged.
type Outcome string

const (
	OutcomeDropped       Outcome = "dropped"
	OutcomeNeedsBinding  Outcome = "needs_binding"
	OutcomeIngested      Outcome = "ingested"
	OutcomeFreshPending  Outcome = "fresh_pending"
	OutcomeChatStarted   Outcome = "chat_started"
	OutcomeIssueUsage    Outcome = "issue_usage"
	OutcomeAgentOffline  Outcome = "agent_offline"
	OutcomeAgentArchived Outcome = "agent_archived"
	// OutcomeInvokeDenied — the sender may not run this agent. The web chat
	// refuses the same person at the same point; this is that verdict on the
	// channel side.
	OutcomeInvokeDenied Outcome = "invoke_denied"
)

// DropReason enumerates the drop-audit categories. Values match the legacy
// lark drop reasons 1:1.
type DropReason string

const (
	DropReasonUnboundUser         DropReason = "unbound_user"
	DropReasonNonWorkspaceMember  DropReason = "non_workspace_member"
	DropReasonNotAddressedInGroup DropReason = "not_addressed_in_group"
	DropReasonDuplicate           DropReason = "duplicate"
	DropReasonRevokedInstallation DropReason = "revoked_installation"
	DropReasonInvalidEvent        DropReason = "invalid_event"
	DropReasonInvokeDenied        DropReason = "invocation_not_allowed"
	DropReasonAccessNotAllowed    DropReason = "access_not_allowed"
)

// Result is the typed verdict the Router produces for one inbound message,
// consumed by the outbound side (OutboundReplier / typing). It mirrors the
// legacy lark.DispatchResult.
type Result struct {
	Outcome        Outcome
	DropReason     DropReason
	InstallationID pgtype.UUID
	ChatSessionID  pgtype.UUID
	// ChatMessageID identifies this persisted input, including before debounce creates a task.
	ChatMessageID        pgtype.UUID
	ChannelBindingID     pgtype.UUID
	ChannelRouteRevision int64
	// Sender is the platform-native sender id (e.g. Lark open_id), so the
	// replier can target a binding prompt back to the sender.
	Sender             string
	IssueID            pgtype.UUID
	IssueNumber        int32
	IssueIdentifier    string
	IssueWorkspaceSlug string
	IssueTitle         string
	// IssueDuplicate marks an /issue command that did not create a new issue
	// because the shared duplicate guard found the active IssueID above.
	// Repliers render this as a business conflict, never as an internal error.
	IssueDuplicate bool
	// IssueUsageHadMedia marks a title-less /issue whose current inbound
	// message also carried downloadable media. Repliers use it to tell the
	// sender to include that media again with the corrected command.
	IssueUsageHadMedia bool
	// runScheduled reports whether this ingest scheduled a normal chat run.
	// It is Router-internal state: repliers must continue to use Outcome.
	runScheduled bool
}

// ResolvedInstallation is the channel-agnostic installation context the Router
// needs after routing. Platform carries the adapter's own installation value
// opaquely so the set's other ports (binder, replier, typing) reuse it without
// a re-fetch; the Router never reads Platform.
type ResolvedInstallation struct {
	ID              pgtype.UUID
	WorkspaceID     pgtype.UUID
	AgentID         pgtype.UUID
	InstallerUserID pgtype.UUID
	Active          bool
	Platform        any
}

// ResolvedIdentity is the sender mapped to a Multica user.
type ResolvedIdentity struct {
	UserID pgtype.UUID
}

// EnsureSessionParams carries the inputs for SessionBinder.EnsureSession.
// Sender is the resolved session creator (the sole human for p2p, the
// installer for group chats — the Router decides which and passes it here).
type EnsureSessionParams struct {
	Installation ResolvedInstallation
	Sender       pgtype.UUID
	Message      channel.InboundMessage
}

// StartSessionParams carries a /new route rotation. Creator owns the new Chat;
// Sender is the authenticated user who issued the command and initiated its
// first context. They differ for group chats, where the installer owns the Chat
// but the group member remains the turn initiator. PersistMessage is false only
// for the bare control command; a media-only /new is a real first turn.
type StartSessionParams struct {
	Installation           ResolvedInstallation
	Creator                pgtype.UUID
	Sender                 pgtype.UUID
	Message                channel.InboundMessage
	ClaimToken             pgtype.UUID
	MediaPendingSeconds    float64
	PersistMessage         bool
	HistoryBoundaryPending bool
	BeforeCommit           func(context.Context, pgx.Tx, db.ChatSession) error
}

type StartSessionResult struct {
	SessionID     pgtype.UUID
	BindingID     pgtype.UUID
	RouteRevision int64
	Append        AppendResult
}

// AppendParams carries the inputs for SessionBinder.AppendMessage. ClaimToken
// is the dedup owner-fence token; the binder runs the dedup Mark INSIDE its
// chat_message+session tx so the durable write and the Mark commit atomically.
// MediaPendingSeconds persists the placeholder fallback budget; the append
// transaction turns it into a DB-clock deadline (now() + budget) so every
// now()-based consumer reads the same clock that wrote it.
type AppendParams struct {
	SessionID           pgtype.UUID
	Sender              pgtype.UUID
	InstallationID      pgtype.UUID
	Message             channel.InboundMessage
	ClaimToken          pgtype.UUID
	MediaPendingSeconds float64
}

// AppendResult reports what AppendMessage decided.
type AppendResult struct {
	// MessageID is the durable chat_message row created by AppendMessage.
	// Detached media processing uses it to link attachments after the
	// connector ACK path has completed.
	MessageID pgtype.UUID
	// IssueCommand is non-nil when the message was an /issue command.
	IssueCommand *IssueCommand
	// DedupMarked is true when AppendMessage finalized the dedup claim in its
	// own tx; the Router then skips the post-pipeline finalize.
	DedupMarked bool
	// ContextRevision is the durable agent-visible context generation assigned
	// to this message. The batcher keys and task snapshot use it as a boundary.
	ContextRevision int64
	// PendingContexts includes every generation with durable unowned input and
	// its authenticated sender snapshot. It re-arms debounce windows lost on
	// process crash without borrowing the sender of a later generation.
	PendingContexts []PendingContext
	InitialTitle    string
	// BecameVisible is true only when this committed ordinary turn changed an
	// implicit channel session from hidden orchestration state into a public Chat.
	BecameVisible bool
	BindingID     pgtype.UUID
	RouteRevision int64
}

// PendingContext identifies durable unowned input that needs a run timer. The
// initiator can be absent only for legacy or corrupt data; recovery fails
// closed for such older generations rather than impersonating a new sender.
type PendingContext struct {
	Revision        int64
	InitiatorUserID pgtype.UUID
}

// ChannelChatLifecycle bridges committed channel Chat changes to the server's
// existing realtime and best-effort title services without coupling the engine
// package to HTTP handlers.
type ChannelChatLifecycle interface {
	ChannelChatStarted(event ChannelChatStartedEvent)
	ChannelChatTitleInitialized(workspaceID, creatorID, sessionID pgtype.UUID, title string)
	GenerateChannelChatTitle(workspaceID, creatorID, sessionID pgtype.UUID, currentTitle, sourceText string)
}

// ChannelChatStartedEvent contains enough committed metadata for clients to
// add or invalidate a channel-created Chat without changing their navigation.
type ChannelChatStartedEvent struct {
	WorkspaceID    pgtype.UUID
	CreatorID      pgtype.UUID
	AgentID        pgtype.UUID
	SessionID      pgtype.UUID
	InstallationID pgtype.UUID
	ChannelType    channel.Type
	RouteRevision  int64
	Title          string
}

// BindMediaParams carries stored media references to the post-append
// attachment transaction. MessageID is the durable chat_message whose pending
// marker the binder clears. IssueID selects issue ownership for an /issue turn;
// otherwise the references bind to MessageID. IssueDescriptionBase is valid
// only for an issue created by this turn and lets the binder replace inline
// placeholders iff nobody edited the description first. Media downloads must
// never run inside this transaction.
type BindMediaParams struct {
	MessageID            pgtype.UUID
	SessionID            pgtype.UUID
	WorkspaceID          pgtype.UUID
	Sender               pgtype.UUID
	IssueID              pgtype.UUID
	IssueDescriptionBase pgtype.Text
	IssueCommandText     string
	Body                 string
	MediaRefs            []channel.MediaRef
	// PersistBody is set when the resolver returned a body that differs from
	// the stored message. A SessionBinder that forwards it stores Body even
	// when no attachment was bound; one that does not keeps the default, where
	// the body is only rewritten to replace a bound attachment's marker.
	PersistBody bool
}

// BindMediaResult reports a title initialized only after the first media
// attachment committed. The Router uses it to publish realtime state and run
// the same best-effort LLM/CAS title flow as a text-first Chat.
type BindMediaResult struct {
	InitialTitle string
	TitleSource  string
}

// IssueCommand is the parsed /issue command.
type IssueCommand struct {
	Title       string
	Description string
}

// Sentinel errors the resolvers return so the Router can map them to the right
// product outcome instead of an infrastructure failure.
var (
	// ErrInstallationNotFound: no installation matches the message's routing
	// key → invalid_event drop.
	ErrInstallationNotFound = errors.New("engine: installation not found")
	// ErrSenderUnbound: the sender has no identity binding → needs_binding.
	ErrSenderUnbound = errors.New("engine: sender unbound")
	// ErrSenderNotMember: the sender is bound but not a workspace member →
	// non_workspace_member drop.
	ErrSenderNotMember = errors.New("engine: sender not a workspace member")
	// ErrRouteChanged asks the Router to resolve the platform route again and
	// retry the same claimed message before any durable write is made.
	ErrRouteChanged = errors.New("engine: route changed")
	// ErrDuplicate: Claim found the message already processed / in flight →
	// duplicate drop.
	ErrDuplicate = errors.New("engine: duplicate message")
	// ErrClaimLost: a concurrent reclaim rotated the dedup token mid-flight →
	// treated as a duplicate.
	ErrClaimLost = errors.New("engine: dedup claim lost")
)

// InstallationResolver routes an inbound message to its installation. The
// adapter reads whatever platform routing key it needs from the message
// (Source or Raw). Return ErrInstallationNotFound when none matches; return a
// ResolvedInstallation with Active=false when it exists but is revoked.
type InstallationResolver interface {
	ResolveInstallation(ctx context.Context, msg channel.InboundMessage) (ResolvedInstallation, error)
}

// IdentityResolver maps the message sender to a Multica user within the
// installation, re-checking workspace membership. Return ErrSenderUnbound or
// ErrSenderNotMember for the product cases.
type IdentityResolver interface {
	ResolveSender(ctx context.Context, inst ResolvedInstallation, msg channel.InboundMessage) (ResolvedIdentity, error)
}

// Deduper is the two-phase idempotency seam. Claim mints an owner-fence token
// (ErrDuplicate when already processed / in flight); Mark/Release are fenced on
// the token (a no-op on token mismatch is not an error).
type Deduper interface {
	Claim(ctx context.Context, installationID pgtype.UUID, messageID string) (claimToken pgtype.UUID, err error)
	Mark(ctx context.Context, installationID pgtype.UUID, messageID string, claimToken pgtype.UUID) error
	Release(ctx context.Context, installationID pgtype.UUID, messageID string, claimToken pgtype.UUID) error
}

// SessionBinder ensures the chat_session and appends the message (with the
// in-tx dedup Mark). AppendMessage returns ErrClaimLost when the token was
// rotated mid-flight.
type SessionBinder interface {
	EnsureSession(ctx context.Context, p EnsureSessionParams) (pgtype.UUID, error)
	StartSession(ctx context.Context, p StartSessionParams) (StartSessionResult, error)
	MarkPendingFresh(ctx context.Context, sessionID pgtype.UUID, messageID string) error
	AppendMessage(ctx context.Context, p AppendParams) (AppendResult, error)
	BindMedia(ctx context.Context, p BindMediaParams) (BindMediaResult, error)
}

// MediaResolver resolves platform media after the user message and dedup mark
// are durable. The Router runs it off the connector ACK path and binds any
// returned MediaRefs; the independently scheduled task remains deferred until
// binding finishes or the persisted deadline expires. Implementations are
// best-effort: failures leave the stored placeholder text intact and NEVER
// delete anything inline — every uploaded object is covered by an intent-
// ledger row written before the PUT (see MediaIntentLedger), and the
// asynchronous reconciler settles whatever binding did not claim.
type MediaResolver interface {
	// HasMedia reports whether msg references platform media that
	// ResolveMedia would fetch. The Router calls it synchronously on the
	// connector ACK path to decide whether to persist a media deadline and
	// queue a resolution job at all, so implementations must be pure
	// in-memory checks (no I/O). A false result keeps the message on the
	// plain ingest path: no marker, no deferred run, no semaphore slot.
	HasMedia(msg channel.InboundMessage) bool
	// ResolveMedia downloads the platform media and uploads it to object
	// storage. chatMessageID is the durable chat_message that owns the pending
	// intent; the Router decides whether the resulting refs belong to that
	// message or to an issue created from the same turn.
	ResolveMedia(ctx context.Context, inst ResolvedInstallation, sender ResolvedIdentity, sessionID, chatMessageID pgtype.UUID, msg channel.InboundMessage) channel.InboundMessage
}

// MediaAbandonNotifier is an optional extra a MediaResolver may implement, for
// the one failure it cannot see for itself.
//
// ResolveMedia owns telling the sender about the attachments it tried and
// could not fetch. But the Router wraps the whole call in a media budget of
// its own, and when THAT expires the resolver either never ran or was cut off
// mid-way, and the Router then discards even the refs it did return. The
// resolver cannot see that last step, so neither the notice nor any count it
// keeps covers it. The user is left with the bot answering the line they typed
// beside the picture as if there were no picture, and nothing telling them to
// send it again.
//
// The Router calls this on that path, on a goroutine of its own and a context
// of its own with a deadline (mediaAbandonNoticeTimeout): database
// finalization does not wait for it, and the context that expired cannot carry
// a message out. Implementing it is optional, and a resolver that does not is
// left exactly as it was: the type assertion simply misses, which is what
// keeps the budget path unchanged for every channel that has not opted in.
type MediaAbandonNotifier interface {
	NotifyMediaAbandoned(ctx context.Context, inst ResolvedInstallation, msg channel.InboundMessage, a MediaAbandonment)
}

// MediaNoticeDrainer is an optional extra for a MediaResolver whose
// ResolveMedia sends its failure notice on a goroutine of its own, so that the
// Router's bind does not wait on a chat write. The Router's Drain calls it
// after every media job has finished, which is after every ResolveMedia has
// returned and so after every such notice has been started; it blocks until
// those notices are done. Each notice carries its own deadline, which is what
// bounds the wait.
type MediaNoticeDrainer interface {
	DrainMediaNotices()
}

// MediaAbandonment is what the Router knows about the attachments it gave up
// on, and the resolver does not.
type MediaAbandonment struct {
	// Cause is the media budget's own error: context.DeadlineExceeded when the
	// budget ran out, context.Canceled when the Router is draining for
	// shutdown.
	Cause error
	// Started is false when the budget was gone before ResolveMedia was
	// called, so the resolver saw none of this message's attachments. When it
	// is true, ResolveMedia ran and returned, and every attachment it failed on
	// is already its own to account for.
	Started bool
	// Dropped are the refs ResolveMedia returned that the Router is discarding
	// instead of binding: stored, but too late to reach the agent.
	Dropped []channel.MediaRef
}

// MediaIntentLedger persists upload intent BEFORE the object is written. The
// row is the only artifact any failure path leaves behind: upload error,
// resolve deadline, bind failure, ambiguous commit, or a crash all simply
// leave it for the reconciler, which settles it long after any in-flight PUT
// or COMMIT can still land. This is what makes "did my side effect happen?"
// a question nobody has to answer inline.
type MediaIntentLedger interface {
	// RecordPendingMediaObject upserts the intent row. ok=false means the
	// key has left 'pending' (the reconciler owns it) — the caller must skip
	// the upload entirely rather than resurrect the row.
	RecordPendingMediaObject(ctx context.Context, p RecordPendingMediaObjectParams) (ok bool, err error)
}

// RecordPendingMediaObjectParams identifies one intended object. StorageURL
// is the URL the attachment row will carry (pure function of the key), so
// the reconciler can check for a durable reference. InstallationID is an
// ops-diagnostic only.
type RecordPendingMediaObjectParams struct {
	StorageKey     string
	WorkspaceID    pgtype.UUID
	ChatMessageID  pgtype.UUID
	StorageURL     string
	InstallationID pgtype.UUID
}

// NewDBMediaIntentLedger adapts *db.Queries to MediaIntentLedger.
func NewDBMediaIntentLedger(q *db.Queries) MediaIntentLedger {
	return dbMediaIntentLedger{q: q}
}

type dbMediaIntentLedger struct{ q *db.Queries }

func (l dbMediaIntentLedger) RecordPendingMediaObject(ctx context.Context, p RecordPendingMediaObjectParams) (bool, error) {
	_, err := l.q.RecordChannelMediaPendingObject(ctx, db.RecordChannelMediaPendingObjectParams{
		StorageKey:     p.StorageKey,
		WorkspaceID:    p.WorkspaceID,
		ChatMessageID:  p.ChatMessageID,
		StorageUrl:     p.StorageURL,
		InstallationID: p.InstallationID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The state-guarded upsert matched a 'deleting' row: the reconciler
		// owns this key and it must not be resurrected.
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// Auditor records a dropped inbound event (no message body — drop-audit
// policy). instID may be the zero UUID for installation-less events.
type Auditor interface {
	RecordDrop(ctx context.Context, instID pgtype.UUID, msg channel.InboundMessage, reason DropReason) error
}

// OutboundReplier delivers the verdict-driven reply (binding prompt, offline /
// archived notice, /issue confirmation). Optional; nil disables outbound
// replies. Driven off the ACK critical path by the Router.
type OutboundReplier interface {
	Reply(ctx context.Context, inst ResolvedInstallation, msg channel.InboundMessage, res Result)
}

// TypingNotifier shows a "processing" indicator when a message is ingested and
// clears it once the message reaches a terminal outcome. Optional; nil disables
// it.
type TypingNotifier interface {
	// OnIngested shows the indicator for a successfully ingested message.
	OnIngested(ctx context.Context, inst ResolvedInstallation, msg channel.InboundMessage, sessionID pgtype.UUID, chatMessageID pgtype.UUID)
	// OnSettled clears the indicator for a session whose run trigger produced no
	// task (agent offline / archived, or an enqueue failure). In that case no
	// task lifecycle event is ever published, so the platform's own bus-driven
	// clear (on chat-done / task-failed) would never fire and the indicator would
	// stick. The Router calls this from the debounced flush. Idempotent: a
	// session with no indicator is a no-op.
	OnSettled(ctx context.Context, sessionID pgtype.UUID, scope TypingSettlement)
}

// ResolverSet is the per-platform bundle the Router runs the pipeline through.
// Installation/Identity/Dedup/Session/Audit are required; Replier/Typing are
// optional. OriginType is the issue.origin_type label written for /issue
// commands from this channel (Feishu: "lark_chat").
type ResolverSet struct {
	Installation InstallationResolver
	Identity     IdentityResolver
	Dedup        Deduper
	Session      SessionBinder
	Media        MediaResolver
	Audit        Auditor
	Replier      OutboundReplier
	Typing       TypingNotifier
	OriginType   string
}

// IssueCreator is the narrow subset of service.IssueService the Router needs
// for the /issue command. Shared across platforms.
type IssueCreator interface {
	Create(ctx context.Context, p service.IssueCreateParams, opts service.IssueCreateOpts) (service.IssueCreateResult, error)
	PublishAttachmentsChanged(ctx context.Context, issue db.Issue, actorID pgtype.UUID)
}

// TaskEnqueuer is the narrow subset of service.TaskService the Router needs to
// trigger a chat run. Shared across platforms.
type TaskEnqueuer interface {
	EnqueueChannelChatTask(ctx context.Context, session db.ChatSession, initiatorUserID pgtype.UUID, forceFreshSession bool, contextRevision int64, bindingID pgtype.UUID, routeRevision int64) (db.AgentTaskQueue, error)
	PrepareChatTaskEnqueue(ctx context.Context, agentID, initiatorUserID pgtype.UUID) (service.PreparedChatTaskEnqueue, error)
	EnqueuePreparedChannelChatTaskInTx(ctx context.Context, tx pgx.Tx, session db.ChatSession, initiatorUserID pgtype.UUID, forceFreshSession bool, contextRevision int64, prepared service.PreparedChatTaskEnqueue) (db.AgentTaskQueue, error)
	FinalizeChatTaskEnqueue(ctx context.Context, task db.AgentTaskQueue)
	PromoteChannelChatTasksIfMediaReady(ctx context.Context, sessionID pgtype.UUID) error
	PromoteDeferredChannelIssueTask(ctx context.Context, taskID pgtype.UUID) error
	// MemberMayInvokeAgent applies the invocation policy by agent id: the
	// Router has the installation's agent id, not the loaded row.
	//
	// An agent that no longer exists admits nobody, and so does a member who is
	// not a target — both are (false, nil). A query that FAILED is an error,
	// never false, because the Router reads false as "tell this person no" and
	// marks the message processed. The scheduled triggers use the fail-closed
	// wrapper instead; they can wait for the next tick, a person cannot.
	MemberMayInvokeAgent(ctx context.Context, agentID, userID pgtype.UUID) (bool, error)
}

// SessionReader reads the rows the debounced flush + /issue identifier need.
// Shared across platforms; backed by *db.Queries (the channel-backed store).
type SessionReader interface {
	GetChatSession(ctx context.Context, id pgtype.UUID) (db.ChatSession, error)
	GetWorkspace(ctx context.Context, id pgtype.UUID) (db.Workspace, error)
}

// TypingSettlement identifies the failed flush's immutable input boundary.
// It excludes later arrivals and other context generations in the same session.
type TypingSettlement struct {
	WorkspaceID, InstallationID, ThroughMessageID pgtype.UUID
	ContextRevision                               int64
}

// NewDBIdentityResolver returns the standard IdentityResolver backed by the
// shared channel_user_binding and member tables.
func NewDBIdentityResolver(q *db.Queries) IdentityResolver {
	return &dbIdentityResolver{q: q}
}

type dbIdentityResolver struct{ q *db.Queries }

func (r *dbIdentityResolver) ResolveSender(ctx context.Context, inst ResolvedInstallation, msg channel.InboundMessage) (ResolvedIdentity, error) {
	binding, err := r.q.GetChannelUserBindingByUserID(ctx, db.GetChannelUserBindingByUserIDParams{
		InstallationID: inst.ID,
		ChannelUserID:  msg.Source.SenderID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ResolvedIdentity{}, ErrSenderUnbound
		}
		return ResolvedIdentity{}, err
	}
	// Binding existence no longer proves membership (no FK); re-check.
	if _, err := r.q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID:      binding.MulticaUserID,
		WorkspaceID: inst.WorkspaceID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ResolvedIdentity{}, ErrSenderNotMember
		}
		return ResolvedIdentity{}, err
	}
	return ResolvedIdentity{UserID: binding.MulticaUserID}, nil
}

// NewDBDeduper returns the standard Deduper backed by channel_inbound_message_dedup.
func NewDBDeduper(q *db.Queries) Deduper {
	return &dbDeduper{q: q}
}

type dbDeduper struct{ q *db.Queries }

func (r *dbDeduper) Claim(ctx context.Context, installationID pgtype.UUID, messageID string) (pgtype.UUID, error) {
	claim, err := r.q.ClaimChannelInboundDedup(ctx, db.ClaimChannelInboundDedupParams{
		InstallationID: installationID,
		MessageID:      messageID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, ErrDuplicate
		}
		return pgtype.UUID{}, err
	}
	return claim.ClaimToken, nil
}

func (r *dbDeduper) Mark(ctx context.Context, installationID pgtype.UUID, messageID string, claimToken pgtype.UUID) error {
	_, err := r.q.MarkChannelInboundDedupProcessed(ctx, db.MarkChannelInboundDedupProcessedParams{
		InstallationID: installationID,
		MessageID:      messageID,
		ClaimToken:     claimToken,
	})
	return err
}

func (r *dbDeduper) Release(ctx context.Context, installationID pgtype.UUID, messageID string, claimToken pgtype.UUID) error {
	_, err := r.q.ReleaseChannelInboundDedup(ctx, db.ReleaseChannelInboundDedupParams{
		InstallationID: installationID,
		MessageID:      messageID,
		ClaimToken:     claimToken,
	})
	return err
}

// BindMediaInputFromParams copies the standard media-binding fields from
// BindMediaParams (leaving PersistBody false unless the caller opts in).
func BindMediaInputFromParams(p BindMediaParams) BindMediaInput {
	return BindMediaInput{
		MessageID:            p.MessageID,
		SessionID:            p.SessionID,
		WorkspaceID:          p.WorkspaceID,
		Sender:               p.Sender,
		IssueID:              p.IssueID,
		IssueDescriptionBase: p.IssueDescriptionBase,
		IssueCommandText:     p.IssueCommandText,
		Body:                 p.Body,
		MediaRefs:            p.MediaRefs,
	}
}

// BindSessionMedia forwards in to session.BindMediaRefsWithResult when
// supported, falling back to session.BindMediaRefs.
func BindSessionMedia(ctx context.Context, session interface {
	BindMediaRefs(context.Context, BindMediaInput) error
}, in BindMediaInput) (BindMediaResult, error) {
	if richer, ok := session.(interface {
		BindMediaRefsWithResult(context.Context, BindMediaInput) (BindMediaResult, error)
	}); ok {
		return richer.BindMediaRefsWithResult(ctx, in)
	}
	return BindMediaResult{}, session.BindMediaRefs(ctx, in)
}
