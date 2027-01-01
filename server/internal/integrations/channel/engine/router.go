package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Router is the channel-agnostic inbound pipeline — the generalization of the
// Feishu-only lark.Dispatcher (+ the Hub's handleEvent outbound seam). It is
// the single shared channel.InboundHandler the Supervisor injects into every
// Channel: a Channel translates its platform payload into a
// channel.InboundMessage and calls Handle, which routes by ChannelType to that
// platform's registered resolver set and runs the same ordered pipeline for
// every platform — installation route → two-phase dedup → group @bot filter →
// identity + membership → invoke permission → ensure session → append+mark → /issue → durable
// debounced run trigger + detached media binding — then drives the detached
// outbound replier + typing indicator.
//
// The core contains no platform specifics: everything platform-shaped lives
// behind the resolver interfaces (a feishu ResolverSet is the first
// implementation). Adding a platform is "register a ResolverSet", not "edit
// the Router".
type Router struct {
	mu   sync.RWMutex
	sets map[channel.Type]ResolverSet

	issues    IssueCreator
	tasks     TaskEnqueuer
	reader    SessionReader
	lifecycle ChannelChatLifecycle
	appURL    string

	batcher *pendingBatcher

	replyTimeout time.Duration
	mediaTimeout time.Duration
	mediaCtx     context.Context
	mediaCancel  context.CancelFunc
	mediaSem     chan struct{}
	replyWg      sync.WaitGroup
	mediaWg      sync.WaitGroup

	mediaQueueMu sync.Mutex
	mediaQueues  map[string]*mediaQueueEntry
	stopping     bool

	logger *slog.Logger
}

// Config tunes the Router. Zero values default.
type RouterConfig struct {
	// ReplyTimeout caps a single detached OutboundReplier.Reply / typing
	// call. It runs off the connector ACK path, so it must stay strictly
	// under the platform ACK deadline (Lark: 3s). Defaults to 2.5s.
	ReplyTimeout time.Duration
	// MediaTimeout caps detached best-effort media download, upload, and
	// attachment binding for one message. The budget starts at append time
	// (it must match the persisted fire_at fallback), so it also spans any
	// wait behind earlier media in the same session and for a global
	// concurrency slot. Defaults to 45s.
	MediaTimeout time.Duration
	// MediaConcurrency caps concurrent media resolutions across all
	// sessions, bounding burst memory (unknown-length uploads buffer up to
	// the 100 MiB resource cap each) and platform download pressure.
	// Per-session ordering is unaffected. Defaults to 8.
	MediaConcurrency int
	Logger           *slog.Logger
	Lifecycle        ChannelChatLifecycle
	// AppURL is the web app's address, for links back to it.
	AppURL string
}

// NewRouter builds a Router around the shared (platform-agnostic) services:
// the IssueCreator + TaskEnqueuer that /issue and chat runs go through, and a
// SessionReader for the debounced flush. Register a platform's ResolverSet
// with Register before Handle is called.
func NewRouter(issues IssueCreator, tasks TaskEnqueuer, reader SessionReader, cfg RouterConfig) *Router {
	if cfg.ReplyTimeout == 0 {
		cfg.ReplyTimeout = 2500 * time.Millisecond
	}
	if cfg.MediaTimeout == 0 {
		cfg.MediaTimeout = DefaultMediaTimeout
	}
	if cfg.MediaConcurrency == 0 {
		cfg.MediaConcurrency = 8
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	mediaCtx, mediaCancel := context.WithCancel(context.Background())
	return &Router{
		sets:         make(map[channel.Type]ResolverSet),
		issues:       issues,
		tasks:        tasks,
		reader:       reader,
		lifecycle:    cfg.Lifecycle,
		appURL:       cfg.AppURL,
		replyTimeout: cfg.ReplyTimeout,
		mediaTimeout: cfg.MediaTimeout,
		mediaCtx:     mediaCtx,
		mediaCancel:  mediaCancel,
		mediaSem:     make(chan struct{}, cfg.MediaConcurrency),
		logger:       cfg.Logger,
		mediaQueues:  make(map[string]*mediaQueueEntry),
	}
}

// DefaultMediaTimeout is the default RouterConfig.MediaTimeout. Exported so
// the channel-media settle invariant test can assert the reconciler's settle
// delay dwarfs every pipeline budget.
const DefaultMediaTimeout = 45 * time.Second

// maxRouteChangeRetries bounds an in-process retry loop when a connector keeps
// reporting a stale route. A healthy conflict converges after re-resolving the
// current route; a persistent schema or database fault must surface instead of
// keeping the webhook handler alive forever.
const maxRouteChangeRetries = 8

// Dedup finalization is a short durability step after the claimed pipeline has
// selected a terminal outcome. The request context may already be cancelled,
// so preserve its values while giving Mark/Release a bounded opportunity to
// commit instead of stranding a claim until stale reclaim.
const dedupFinalizeTimeout = time.Second

type mediaQueueEntry struct {
	tail chan struct{}
}

// Register binds a platform's ResolverSet under t. Call at boot, before Run.
// Registering an empty Type or a set missing a required resolver is ignored.
func (r *Router) Register(t channel.Type, set ResolverSet) {
	if t == "" || set.Installation == nil || set.Identity == nil || set.Dedup == nil || set.Session == nil || set.Audit == nil {
		r.logger.Warn("channel router: ignoring incomplete resolver set", "channel_type", string(t))
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sets[t] = set
}

// EnableRunBatching installs the debouncer in front of the per-session run
// trigger. Call once at boot. A non-positive window uses
// DefaultChatRunBatchWindow. Without it, runs fire inline (used by tests).
func (r *Router) EnableRunBatching(window time.Duration) {
	r.batcher = newPendingBatcher(window)
}

// Drain cancels detached media processing, flushes debounced run triggers, and
// joins media/reply goroutines, and the failure notices media resolvers sent
// off on their own (MediaNoticeDrainer), until ctx ends. It returns whether
// everything completed. Call on shutdown AFTER the Supervisor has stopped
// delivering events; timed-out media retains its durable placeholder fallback.
func (r *Router) Drain(ctx context.Context) bool {
	r.mediaQueueMu.Lock()
	r.stopping = true
	r.mediaCancel()
	r.mediaQueueMu.Unlock()

	r.mu.RLock()
	var noticeDrainers []MediaNoticeDrainer
	for _, set := range r.sets {
		if d, ok := set.Media.(MediaNoticeDrainer); ok {
			noticeDrainers = append(noticeDrainers, d)
		}
	}
	r.mu.RUnlock()

	done := make(chan struct{})
	go func() {
		if r.batcher != nil {
			r.batcher.FlushAll()
		}
		r.mediaWg.Wait()
		// Only after mediaWg: every ResolveMedia has returned by then, so
		// every notice it sent off has been started and none can start later.
		for _, d := range noticeDrainers {
			d.DrainMediaNotices()
		}
		r.replyWg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

// ErrNoResolverSet is returned by Handle when a message arrives for a channel
// type that has no registered ResolverSet — a boot/registration bug. It is an
// infrastructure error so the adapter surfaces it rather than silently
// dropping.
var ErrNoResolverSet = errors.New("channel router: no resolver set for channel type")

// Handle is the shared channel.InboundHandler. It runs the pipeline and then
// drives the detached outbound side; it returns a non-nil error only for
// infrastructure failures (the adapter reconnects). Product outcomes (dropped,
// needs-binding, …) are not errors.
func (r *Router) Handle(ctx context.Context, msg channel.InboundMessage) error {
	// Preserve the user's original normalized text before any shared command
	// rewrites. Session binders pass this source to command classifiers and to
	// first-title selection (chatTitleSource) while Text remains the
	// agent-readable body.
	//
	// INVARIANT: an adapter that enriches Text with content the member did not
	// type — a quoted reply, recent group history — MUST set CommandText itself
	// before its message reaches Router. This fallback assigns the ALREADY
	// enriched Text, so an enriching adapter that leaves CommandText empty
	// silently reinstates #8058 (the enrichment prefix becomes the Chat title)
	// while every title test stays green. lark and telegram are today's only
	// enriching adapters and both comply: lark maps the decoder's
	// pre-enrichment CommandBody, telegram the cleaned instruction captured
	// before enrichWithQuotedMessage (or the file's placeholder when it came
	// without a caption).
	if msg.CommandText == "" {
		msg.CommandText = msg.Text
	}

	// /new and /clear share one channel-wide parser. Adapters only normalize
	// transport details; the semantic fork lives here so one inbound message has
	// exactly one control-plane meaning.
	control, hasControl := ParseControlCommand(msg.CommandText)
	startChat := hasControl && control.Kind == ControlCommandNewChat
	bareFresh := false
	if startChat {
		// Rich-media adapters may already have stripped the original directive.
		// A remainder beginning with /new is literal, so consume only an
		// untouched command source here.
		if msg.Text == msg.CommandText {
			msg.Text = control.Body
		}
		// The consumed /new source must not be reinterpreted as /issue by a
		// downstream classifier.
		msg.CommandText = control.Body
	} else if hasControl && control.Kind == ControlCommandFreshSession {
		// Parse the original command source even when an adapter already set
		// ForceFresh. Only rewrite Text when the adapter has not already stripped
		// the directive; Feishu and rich-media adapters may have enriched or
		// reconstructed that visible body before it reaches Router.
		adapterAlreadyStripped := msg.ForceFresh
		msg.ForceFresh = true
		bareFresh = control.Body == ""
		if !adapterAlreadyStripped {
			msg.Text = control.Body
		}
	}

	r.mu.RLock()
	set, ok := r.sets[msg.Source.ChannelType]
	r.mu.RUnlock()
	if !ok {
		r.logger.Error("channel router: no resolver set", "channel_type", string(msg.Source.ChannelType))
		return ErrNoResolverSet
	}

	res, inst, err := r.dispatch(ctx, set, msg, bareFresh, startChat)
	if err != nil {
		outcome := "dispatch_failed"
		if startChat {
			outcome = "chat_start_failed"
		}
		r.logger.Error("channel router: dispatch error",
			"channel_type", string(msg.Source.ChannelType),
			"event_id", msg.EventID,
			"outcome", outcome,
			"error", err,
		)
		return err
	}
	r.logger.Debug("channel router: dispatch outcome",
		"channel_type", string(msg.Source.ChannelType),
		"event_id", msg.EventID,
		"outcome", string(res.Outcome),
		"drop_reason", string(res.DropReason),
		"installation_id", util.UUIDToString(res.InstallationID),
		"chat_session_id", util.UUIDToString(res.ChatSessionID),
		"route_revision", res.ChannelRouteRevision,
	)

	// Typing indicator on ingest, detached so the reaction HTTP call never
	// blocks the connector ACK path.
	if res.Outcome == OutcomeIngested && res.runScheduled && set.Typing != nil {
		go func() {
			defer channel.RecoverPanic(r.logger, "typing indicator", "event_id", msg.EventID)
			tctx, cancel := context.WithTimeout(context.Background(), r.replyTimeout)
			defer cancel()
			set.Typing.OnIngested(tctx, inst, msg, res.ChatSessionID, res.ChatMessageID)
		}()
	}
	r.scheduleReply(set, inst, msg, res)
	return nil
}

// dispatch runs the pipeline and returns the typed result plus the resolved
// installation (needed by the outbound side). Mirrors lark.Dispatcher.Handle.
func (r *Router) dispatch(ctx context.Context, set ResolverSet, msg channel.InboundMessage, bareFresh, startChat bool) (Result, ResolvedInstallation, error) {
	// 1. Route to installation. The adapter maps the platform routing key
	//    (carried on the message) to its installation row. These drop
	//    branches run BEFORE the dedup claim because they have no valid
	//    installation to attach a claim to.
	inst, err := set.Installation.ResolveInstallation(ctx, msg)
	if err != nil {
		if errors.Is(err, ErrInstallationNotFound) {
			_ = set.Audit.RecordDrop(ctx, pgtype.UUID{}, msg, DropReasonInvalidEvent)
			return Result{Outcome: OutcomeDropped, DropReason: DropReasonInvalidEvent}, ResolvedInstallation{}, nil
		}
		return Result{}, ResolvedInstallation{}, fmt.Errorf("resolve installation: %w", err)
	}
	if !inst.Active {
		return r.drop(ctx, set, msg, inst.ID, DropReasonRevokedInstallation), inst, nil
	}

	// 2. Two-phase dedup claim with owner fencing — before group filter and
	//    identity so a reconnect replay cannot re-trigger a binding prompt,
	//    re-write a drop audit, or re-touch the session. Empty MessageID
	//    means there is no key to dedup by; skip the claim.
	var claimToken pgtype.UUID
	claimed := false
	if msg.MessageID != "" {
		token, err := set.Dedup.Claim(ctx, inst.ID, msg.MessageID)
		if err != nil {
			if errors.Is(err, ErrDuplicate) {
				return r.drop(ctx, set, msg, inst.ID, DropReasonDuplicate), inst, nil
			}
			return Result{}, inst, fmt.Errorf("dedup claim: %w", err)
		}
		claimToken = token
		claimed = true
	}

	res, finalize, err := r.processClaimed(ctx, set, msg, inst, claimToken, bareFresh, startChat)

	if claimed && finalize != finalizeNone {
		finalizeCtx, finalizeCancel := context.WithTimeout(context.WithoutCancel(ctx), dedupFinalizeTimeout)
		r.applyFinalize(finalizeCtx, set, inst.ID, msg.MessageID, claimToken, finalize)
		finalizeCancel()
	}

	// ErrClaimLost: another worker holds the claim. Surface as duplicate.
	if errors.Is(err, ErrClaimLost) {
		return r.drop(ctx, set, msg, inst.ID, DropReasonDuplicate), inst, nil
	}
	return res, inst, err
}

// dedupFinalize tells dispatch how to land the claim row after processClaimed.
type dedupFinalize int

const (
	finalizeNone dedupFinalize = iota
	finalizeMark
	finalizeRelease
)

// processClaimed runs the post-dedup pipeline. Mirrors
// lark.Dispatcher.processClaimed; see its boundary contract per step.
func (r *Router) processClaimed(ctx context.Context, set ResolverSet, msg channel.InboundMessage, inst ResolvedInstallation, claimToken pgtype.UUID, bareFresh, startChat bool) (Result, dedupFinalize, error) {
	// 3. Group-mention filter (group chats only), before identity so an
	//    unbound user's idle group chatter never spams a binding card.
	var followUp pgtype.UUID
	if msg.Source.ChatType == channel.ChatTypeGroup && !msg.AddressedToBot {
		// Implicit replies are chat turns only. Commands still require an
		// explicit address, including /new, which could replace the route.
		if set.GroupFollowUp != nil && msg.Source.ThreadID != "" && !startChat && !msg.ForceFresh && !IsHelpCommand(msg.CommandText) {
			if _, command := ParseIssueCommand(msg.CommandText); !command {
				id, err := set.GroupFollowUp(ctx, inst, msg)
				if err != nil {
					return Result{}, finalizeRelease, fmt.Errorf("resolve group follow-up: %w", err)
				}
				followUp = id
			}
		}
		if !followUp.Valid {
			return r.drop(ctx, set, msg, inst.ID, DropReasonNotAddressedInGroup), finalizeMark, nil
		}
	}

	// 4. Identity check: map the platform sender to a Multica user and
	//    re-verify workspace membership (no binding->member FK; MUL-3515 §4).
	identity, err := set.Identity.ResolveSender(ctx, inst, msg)
	if err != nil {
		switch {
		case errors.Is(err, ErrSenderUnbound):
			if followUp.Valid {
				return r.drop(ctx, set, msg, inst.ID, DropReasonUnboundUser), finalizeMark, nil
			}
			_ = set.Audit.RecordDrop(ctx, inst.ID, msg, DropReasonUnboundUser)
			return Result{
				Outcome:        OutcomeNeedsBinding,
				DropReason:     DropReasonUnboundUser,
				InstallationID: inst.ID,
				Sender:         msg.Source.SenderID,
			}, finalizeMark, nil
		case errors.Is(err, ErrSenderNotMember):
			return r.drop(ctx, set, msg, inst.ID, DropReasonNonWorkspaceMember), finalizeMark, nil
		default:
			return Result{}, finalizeRelease, fmt.Errorf("resolve sender: %w", err)
		}
	}

	// 4a. Instance access gate: enforce account suspension and deletion and
	//     ACCESS_ALLOWED_EMAILS before invoke permission, /help, /issue,
	//     session creation, media resolution, or task enqueue.
	if err := auth.CheckAccountAccess(ctx, util.UUIDToString(identity.UserID), ""); err != nil {
		if errors.Is(err, auth.ErrAccessNotAllowed) || errors.Is(err, auth.ErrAccountSuspended) || errors.Is(err, auth.ErrAccountDeleted) {
			return r.drop(ctx, set, msg, inst.ID, DropReasonAccessNotAllowed), finalizeMark, nil
		}
		return Result{}, finalizeRelease, fmt.Errorf("check user access: %w", err)
	}

	// 4b. Invoke permission (MUL-3963): the same verdict the web chat applies
	//     before it opens a session. It judges the SENDER, never the installer
	//     who owns a group's route, and it runs before anything is stored — so
	//     a refused turn reaches no Chat, no /issue, and no later run's context.
	allowed, err := r.tasks.MemberMayInvokeAgent(ctx, inst.AgentID, identity.UserID)
	if err != nil {
		// Release rather than mark: a lookup that did not answer is not a
		// denial, and the redelivery is this message's remaining chance.
		return Result{}, finalizeRelease, fmt.Errorf("check invoke permission: %w", err)
	}
	if !allowed {
		if followUp.Valid {
			return r.drop(ctx, set, msg, inst.ID, DropReasonInvokeDenied), finalizeMark, nil
		}
		_ = set.Audit.RecordDrop(ctx, inst.ID, msg, DropReasonInvokeDenied)
		return Result{
			Outcome:        OutcomeInvokeDenied,
			DropReason:     DropReasonInvokeDenied,
			InstallationID: inst.ID,
			Sender:         msg.Source.SenderID,
		}, finalizeMark, nil
	}

	// Help is answered before resolving a Chat so it cannot alter its route,
	// history, or pending context boundary. A consumed /new or /clear body is
	// literal agent input, even when it starts with /help.
	if !startChat && !msg.ForceFresh && IsHelpCommand(msg.CommandText) {
		return Result{
			Outcome:        OutcomeHelp,
			InstallationID: inst.ID,
			Sender:         msg.Source.SenderID,
		}, finalizeMark, nil
	}

	// 5-6. Resolve the current Chat route, then either append normally or
	// atomically create the next Chat route with its optional first turn.
	sessionCreator := identity.UserID
	if msg.Source.ChatType == channel.ChatTypeGroup {
		sessionCreator = inst.InstallerUserID
	}

	mediaPendingSeconds := 0.0
	var parsedCommand *IssueCommand
	if !startChat {
		parsedCommand, _ = ParseIssueCommand(msg.CommandText)
	}
	issueNeedsUsage := parsedCommand != nil && parsedCommand.Title == ""
	hasMedia := set.Media != nil && set.Media.HasMedia(msg)
	// Only sender-selected context counts as input for an otherwise bare
	// control command. Automatic recent history must not create an agent turn.
	hasSelectedContext := msg.HasSelectedContext && strings.TrimSpace(msg.Text) != ""
	persistStartedMessage := msg.CommandText != "" || hasSelectedContext || hasMedia
	bareFresh = bareFresh && !hasSelectedContext && !hasMedia
	resolveMedia := !issueNeedsUsage && hasMedia
	localMediaDeadline := time.Now().Add(r.mediaTimeout)
	if resolveMedia {
		mediaPendingSeconds = r.mediaTimeout.Seconds()
	}

	var sessionID pgtype.UUID
	var appendRes AppendResult
	var started StartSessionResult
	var startedTask db.AgentTaskQueue
	startTaskCommitted := false
	routeChangeRetries := 0
	for {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Result{}, finalizeRelease, ctxErr
		}

		if followUp.Valid {
			sessionID = followUp
		} else if startChat {
			startedTask = db.AgentTaskQueue{}
			var beforeCommit func(context.Context, pgx.Tx, db.ChatSession) error
			if persistStartedMessage && !msg.SkipAgentRun {
				prepared, prepareErr := r.tasks.PrepareChatTaskEnqueue(ctx, inst.AgentID, identity.UserID)
				switch {
				case errors.Is(prepareErr, service.ErrChatTaskAgentNoRuntime), errors.Is(prepareErr, service.ErrChatTaskAgentArchived):
					// Not a failure: redelivering the message cannot help. Start the
					// Chat without a task and let the debounced trigger below tell the
					// sender, as for any other message to an unavailable agent.
				case prepareErr != nil:
					return Result{}, finalizeRelease, fmt.Errorf("prepare started chat task: %w", prepareErr)
				default:
					beforeCommit = func(ctx context.Context, tx pgx.Tx, session db.ChatSession) error {
						var enqueueErr error
						startedTask, enqueueErr = r.tasks.EnqueuePreparedChannelChatTaskInTx(
							ctx, tx, session, identity.UserID, false, 1, prepared,
						)
						return enqueueErr
					}
				}
			}
			started, err = set.Session.StartSession(ctx, StartSessionParams{
				Installation: inst, Creator: sessionCreator, Sender: identity.UserID, Message: msg,
				ClaimToken: claimToken, MediaPendingSeconds: mediaPendingSeconds,
				PersistMessage: persistStartedMessage, BeforeCommit: beforeCommit,
			})
			sessionID, appendRes = started.SessionID, started.Append
		} else {
			sessionID, err = set.Session.EnsureSession(ctx, EnsureSessionParams{
				Installation: inst,
				Sender:       sessionCreator,
				Message:      msg,
			})
		}

		if errors.Is(err, ErrRouteChanged) {
			routeChangeRetries++
			r.logger.Info("channel route changed; retrying inbound",
				"outcome", "chat_route_retry", "channel_type", string(msg.Source.ChannelType),
				"event_id", msg.EventID, "attempt", routeChangeRetries,
			)
			if routeChangeRetries >= maxRouteChangeRetries {
				return Result{}, finalizeRelease, fmt.Errorf(
					"channel route did not stabilize after %d retries: %w",
					maxRouteChangeRetries, ErrRouteChanged,
				)
			}
			continue
		}
		if err != nil {
			if errors.Is(err, ErrClaimLost) {
				return Result{}, finalizeNone, err
			}
			return Result{}, finalizeRelease, fmt.Errorf("persist channel chat message: %w", err)
		}

		if startChat {
			if startedTask.ID.Valid {
				r.tasks.FinalizeChatTaskEnqueue(ctx, startedTask)
				startTaskCommitted = true
				// This run skips the debounced trigger, which is where every
				// other message learns that the runtime is offline. Detached:
				// the notice must not hold up the ACK.
				r.replyWg.Add(1)
				go func(task db.AgentTaskQueue, sessionID, bindingID pgtype.UUID, routeRevision int64) {
					defer r.replyWg.Done()
					defer channel.RecoverPanic(r.logger, "waiting notice", "event_id", msg.EventID)
					ctx, cancel := context.WithTimeout(context.Background(), r.replyTimeout)
					defer cancel()
					r.emitIfAgentWaiting(ctx, set, inst, msg, task, sessionID, bindingID, routeRevision)
				}(startedTask, sessionID, started.BindingID, started.RouteRevision)
			}
			r.notifyChatStarted(inst, sessionCreator, msg.Source.ChannelType, started)
			if !persistStartedMessage {
				finalize := finalizeMark
				if appendRes.DedupMarked {
					finalize = finalizeNone
				}
				return Result{
					Outcome: OutcomeChatStarted, InstallationID: inst.ID,
					ChatSessionID: sessionID, ChannelBindingID: started.BindingID,
					ChannelRouteRevision: started.RouteRevision, Sender: msg.Source.SenderID,
				}, finalize, nil
			}
			break
		}

		if bareFresh {
			err = set.Session.MarkPendingFresh(ctx, sessionID, msg.MessageID)
			if errors.Is(err, ErrRouteChanged) {
				routeChangeRetries++
				if routeChangeRetries >= maxRouteChangeRetries {
					return Result{}, finalizeRelease, fmt.Errorf(
						"channel route did not stabilize after %d retries: %w",
						maxRouteChangeRetries, ErrRouteChanged,
					)
				}
				continue
			}
			if err != nil {
				return Result{}, finalizeRelease, fmt.Errorf("persist fresh command: %w", err)
			}
			return Result{
				Outcome:        OutcomeFreshPending,
				InstallationID: inst.ID,
				ChatSessionID:  sessionID,
				Sender:         msg.Source.SenderID,
			}, finalizeMark, nil
		}

		appendRes, err = set.Session.AppendMessage(ctx, AppendParams{
			SessionID:           sessionID,
			Sender:              identity.UserID,
			InstallationID:      inst.ID,
			Message:             msg,
			ClaimToken:          claimToken,
			MediaPendingSeconds: mediaPendingSeconds,
		})
		if errors.Is(err, ErrRouteChanged) {
			// A reply must never follow a retry into a different Chat.
			if followUp.Valid {
				return r.drop(ctx, set, msg, inst.ID, DropReasonNotAddressedInGroup), finalizeMark, nil
			}
			routeChangeRetries++
			r.logger.Info("channel route changed; retrying inbound",
				"outcome", "chat_route_retry", "channel_type", string(msg.Source.ChannelType),
				"event_id", msg.EventID, "attempt", routeChangeRetries,
			)
			if routeChangeRetries >= maxRouteChangeRetries {
				return Result{}, finalizeRelease, fmt.Errorf(
					"channel route did not stabilize after %d retries: %w",
					maxRouteChangeRetries, ErrRouteChanged,
				)
			}
			continue
		}
		if err != nil {
			if errors.Is(err, ErrClaimLost) {
				return Result{}, finalizeNone, err
			}
			return Result{}, finalizeRelease, fmt.Errorf("append user message: %w", err)
		}
		break
	}

	// Post-append paths must NOT Release (chat_message + Mark already
	// committed). Mark-again is a no-op, so finalizeNone — unless the binder
	// did not Mark in-tx (defensive), then fall back to a post-pipeline Mark.
	postAppendFinalize := finalizeNone
	if !appendRes.DedupMarked {
		postAppendFinalize = finalizeMark
	}

	res := Result{
		Outcome:              OutcomeIngested,
		InstallationID:       inst.ID,
		ChatSessionID:        sessionID,
		ChatMessageID:        appendRes.MessageID,
		ChannelBindingID:     appendRes.BindingID,
		ChannelRouteRevision: appendRes.RouteRevision,
		Sender:               msg.Source.SenderID,
	}
	if startChat {
		res.ChannelBindingID = started.BindingID
		res.ChannelRouteRevision = started.RouteRevision
	}
	var mediaIssue db.Issue
	var deferredIssueTaskID pgtype.UUID

	// 7. /issue command, if present. chat_message is already durable; all
	//    error returns from here signal finalizeNone (or the defensive Mark).
	if appendRes.IssueCommand != nil {
		if appendRes.IssueCommand.Title == "" {
			res.Outcome = OutcomeIssueUsage
			res.IssueUsageHadMedia = hasMedia
			return res, postAppendFinalize, nil
		}
		if resolveMedia {
			// CommandText intentionally omits adapter-generated media placeholders so
			// image-before-command layouts still classify as /issue. Restore the
			// description from the full normalized body after classification so the
			// created issue retains the inline positions that detached media binding
			// will materialize. Text-only commands retain their existing parser output.
			appendRes.IssueCommand.Description = issueDescriptionFromCommandBody(
				msg.Text,
				msg.CommandText,
				appendRes.IssueCommand.Description,
			)
		}
		// One lookup feeds both the broadcast payload's identifier and the
		// chat reply's deep link.
		prefix, workspaceSlug := r.issueWorkspaceIdentity(ctx, inst.WorkspaceID)
		var assignedRunFireAt time.Time
		if resolveMedia {
			// The generic deferred-task sweeper is the crash fallback. Leave room
			// after the media deadline for the bounded attachment finalizer so it
			// cannot race an issue agent reading the newly-created issue.
			assignedRunFireAt = localMediaDeadline.Add(mediaFinalizeTimeout)
		}
		issueRes, err := r.createIssue(ctx, inst, set.OriginType, identity.UserID, sessionID, *appendRes.IssueCommand, prefix, assignedRunFireAt)
		if errors.Is(err, service.ErrActiveDuplicate) && issueRes.DuplicateIssue != nil {
			duplicate := *issueRes.DuplicateIssue
			res.IssueID = duplicate.ID
			res.IssueNumber = duplicate.Number
			res.IssueTitle = duplicate.Title
			res.IssueIdentifier = service.IssueIdentifier(prefix, duplicate.Number)
			res.IssueWorkspaceSlug = workspaceSlug
			res.IssueDuplicate = true
			// A duplicate is a terminal product outcome, not an infrastructure
			// failure and not a chat prompt. Finalize the durable chat message's
			// media state without resolving it. There is no new issue to consume
			// the media, so downloading and persisting attachments would only
			// create unused resources.
			if resolveMedia {
				r.enqueueMediaFinalization(set, inst, identity, appendRes.MessageID, msg, sessionID, localMediaDeadline)
			}
			return res, postAppendFinalize, nil
		}
		if err != nil {
			return Result{}, postAppendFinalize, fmt.Errorf("create issue from command: %w", err)
		}
		res.IssueID = issueRes.Issue.ID
		mediaIssue = issueRes.Issue
		deferredIssueTaskID = issueRes.AssignedTaskID
		res.IssueNumber = issueRes.Issue.Number
		res.IssueTitle = issueRes.Issue.Title
		// Same renderer the broadcast payload uses, so a degraded prefix can't
		// show the chat "#42" while the realtime list shows "-42".
		res.IssueIdentifier = service.IssueIdentifier(prefix, issueRes.Issue.Number)
		res.IssueWorkspaceSlug = workspaceSlug
		// IssueService.Create already enqueues the assigned agent's issue task.
		// Scheduling the command as a chat run too makes the agent execute the
		// same /issue input again. A synchronous issue command is terminal.
		if resolveMedia {
			r.enqueueMedia(set, inst, identity, appendRes.MessageID, msg, sessionID, mediaIssue, pgtype.Text{
				String: appendRes.IssueCommand.Description,
				Valid:  true,
			}, msg.CommandText, deferredIssueTaskID, localMediaDeadline)
		}
		return res, postAppendFinalize, nil
	}

	// 8. Debounce the run trigger. The synchronous outcome is OutcomeIngested
	//    with no TaskID — the task row is created at flush. identity.UserID is
	//    THIS message's sender (the task initiator), deliberately not the
	//    session creator (group sessions are creator=installer). Latest sender
	//    in a window wins (MUL-2645).
	//
	//    SkipAgentRun lets an adapter opt this message out of the agent turn —
	//    used by wecom for standalone /issue commands where the engine has
	//    already done the meaningful work (created the issue, sent the
	//    "✅ Created #N" reply via OutboundReplier) and an agent reply would
	//    just quote the slash command back. The chat_message is still durable
	//    and the OutboundReplier still fires — only the debounced run trigger
	//    (and therefore the typing indicator) is suppressed.
	if !msg.SkipAgentRun && !startTaskCommitted {
		pendingContexts := appendRes.PendingContexts
		if len(pendingContexts) == 0 {
			pendingContexts = []PendingContext{{
				Revision: appendRes.ContextRevision, InitiatorUserID: identity.UserID,
			}}
		}
		for _, pending := range pendingContexts {
			revision := pending.Revision
			forceFresh := revision == appendRes.ContextRevision && msg.ForceFresh
			if revision == appendRes.ContextRevision {
				r.scheduleRunWithFresh(
					set, inst, msg, sessionID, identity.UserID,
					res.ChannelBindingID, res.ChannelRouteRevision, forceFresh, revision, appendRes.MessageID,
				)
			} else if pending.InitiatorUserID.Valid {
				r.scheduleRecoveredRun(
					set, inst, msg, sessionID, pending.InitiatorUserID,
					res.ChannelBindingID, res.ChannelRouteRevision, revision, appendRes.MessageID,
				)
			} else {
				slog.Warn("skipping recovered channel context without initiator snapshot",
					"chat_session_id", util.UUIDToString(sessionID),
					"context_revision", revision,
				)
			}
		}
	}
	res.runScheduled = !msg.SkipAgentRun && (startTaskCommitted || !startChat)
	if resolveMedia {
		r.enqueueMedia(set, inst, identity, appendRes.MessageID, msg, sessionID, mediaIssue, pgtype.Text{}, "", deferredIssueTaskID, localMediaDeadline)
	}
	if appendRes.BecameVisible && !startChat {
		r.notifyChatCreated(
			inst, sessionCreator, msg.Source.ChannelType, sessionID,
			appendRes.RouteRevision, appendRes.InitialTitle,
		)
	}
	if appendRes.InitialTitle != "" && r.lifecycle != nil {
		if !startChat && !appendRes.BecameVisible {
			r.lifecycle.ChannelChatTitleInitialized(inst.WorkspaceID, sessionCreator, sessionID, appendRes.InitialTitle)
		}
		r.lifecycle.GenerateChannelChatTitle(inst.WorkspaceID, sessionCreator, sessionID, appendRes.InitialTitle, chatTitleSource(msg.Text, msg.CommandText, !startChat && msg.ForceFresh))
	}
	return res, postAppendFinalize, nil
}

func (r *Router) notifyChatStarted(inst ResolvedInstallation, creatorID pgtype.UUID, channelType channel.Type, started StartSessionResult) {
	r.notifyChatCreated(
		inst, creatorID, channelType, started.SessionID,
		started.RouteRevision, started.Append.InitialTitle,
	)
}

func (r *Router) notifyChatCreated(inst ResolvedInstallation, creatorID pgtype.UUID, channelType channel.Type, sessionID pgtype.UUID, routeRevision int64, title string) {
	if r.lifecycle != nil {
		r.lifecycle.ChannelChatStarted(ChannelChatStartedEvent{
			WorkspaceID: inst.WorkspaceID, CreatorID: creatorID, AgentID: inst.AgentID,
			SessionID: sessionID, InstallationID: inst.ID,
			ChannelType: channelType, RouteRevision: routeRevision, Title: title,
		})
	}
}

// enqueueMedia detaches remote media I/O from Handle while preserving message
// order within a chat session. Run scheduling is independent and durable: the
// task service defers a task to the persisted media deadline, then media
// completion promotes it early.
func (r *Router) enqueueMedia(set ResolverSet, inst ResolvedInstallation, identity ResolvedIdentity, chatMessageID pgtype.UUID, msg channel.InboundMessage, sessionID pgtype.UUID, issue db.Issue, issueDescriptionBase pgtype.Text, issueCommandText string, issueTaskID pgtype.UUID, deadline time.Time) {
	r.enqueueMediaJob(set, inst, identity, chatMessageID, msg, sessionID, issue, issueDescriptionBase, issueCommandText, issueTaskID, true, deadline)
}

// enqueueMediaFinalization clears the durable media-pending marker without
// invoking the platform resolver. Duplicate /issue commands use this because
// neither the existing issue nor the hidden command message should gain a new
// copy of media that no newly-created issue will consume.
func (r *Router) enqueueMediaFinalization(set ResolverSet, inst ResolvedInstallation, identity ResolvedIdentity, chatMessageID pgtype.UUID, msg channel.InboundMessage, sessionID pgtype.UUID, deadline time.Time) {
	r.mediaQueueMu.Lock()
	if r.stopping {
		r.mediaQueueMu.Unlock()
		return
	}
	r.mediaWg.Add(1)
	r.mediaQueueMu.Unlock()

	go func() {
		defer r.mediaWg.Done()
		defer channel.RecoverPanic(r.logger, "media finalization", "event_id", msg.EventID)
		// A channel_command message cannot join or gate a chat task's input
		// batch, so clearing its own pending marker need not wait behind the
		// session's ordered remote-media queue.
		r.resolveAndBindMedia(set, inst, identity, chatMessageID, msg, sessionID, db.Issue{}, pgtype.Text{}, "", pgtype.UUID{}, false, deadline)
	}()
}

func (r *Router) enqueueMediaJob(set ResolverSet, inst ResolvedInstallation, identity ResolvedIdentity, chatMessageID pgtype.UUID, msg channel.InboundMessage, sessionID pgtype.UUID, issue db.Issue, issueDescriptionBase pgtype.Text, issueCommandText string, issueTaskID pgtype.UUID, resolveRemote bool, deadline time.Time) {
	key := keyForSession(sessionID)
	done := make(chan struct{})

	r.mediaQueueMu.Lock()
	if r.stopping {
		r.mediaQueueMu.Unlock()
		return
	}
	entry, ok := r.mediaQueues[key]
	var previous <-chan struct{}
	if !ok {
		entry = &mediaQueueEntry{}
		r.mediaQueues[key] = entry
	} else {
		previous = entry.tail
	}
	entry.tail = done
	r.mediaWg.Add(1)
	r.mediaQueueMu.Unlock()

	go func() {
		defer r.mediaWg.Done()
		defer close(done)
		defer r.finishMediaQueue(key, done)
		defer channel.RecoverPanic(r.logger, "media resolution", "event_id", msg.EventID)
		// Both queue waits are bounded by the message's own deadline, not
		// just global shutdown: in a media burst an already-expired job must
		// not keep holding its goroutine and payload until it reaches the
		// front — it skips straight to the empty finalize (marker clear +
		// promotion), which also unblocks the session's later messages.
		expiry := time.NewTimer(time.Until(deadline))
		defer expiry.Stop()
		expired := false
		if previous != nil {
			select {
			case <-previous:
			case <-r.mediaCtx.Done():
			case <-expiry.C:
				expired = true
			}
		}
		if !expired && resolveRemote {
			select {
			case r.mediaSem <- struct{}{}:
				defer func() { <-r.mediaSem }()
			case <-r.mediaCtx.Done():
				// Cancelled while queued for a slot: proceed without one.
				// ResolveMedia is skipped on the dead context and only the
				// bounded DB finalize runs, preserving prompt marker
				// clearing on shutdown.
			case <-expiry.C:
				// Expired while queued: no slot needed — resolveAndBindMedia
				// sees the dead deadline and runs only the empty finalize.
			}
		}
		r.resolveAndBindMedia(set, inst, identity, chatMessageID, msg, sessionID, issue, issueDescriptionBase, issueCommandText, issueTaskID, resolveRemote, deadline)
	}()
}

const mediaFinalizeTimeout = 5 * time.Second

// mediaAbandonNoticeTimeout bounds a resolver's NotifyMediaAbandoned. It runs
// beside database finalization rather than inside mediaFinalizeTimeout, so it
// is sized for a chat write rather than for a query: a profile lookup, a wait
// for the chat's turn behind an answer already streaming, and one server
// acknowledgement.
const mediaAbandonNoticeTimeout = 15 * time.Second

func (r *Router) resolveAndBindMedia(set ResolverSet, inst ResolvedInstallation, identity ResolvedIdentity, chatMessageID pgtype.UUID, msg channel.InboundMessage, sessionID pgtype.UUID, issue db.Issue, issueDescriptionBase pgtype.Text, issueCommandText string, issueTaskID pgtype.UUID, resolveRemote bool, deadline time.Time) {
	ctx, cancel := context.WithDeadline(r.mediaCtx, deadline)
	defer cancel()

	resolved := msg
	started := false
	if !resolveRemote {
		resolved.MediaRefs = nil
	} else if ctx.Err() == nil {
		// Skipped entirely when the budget expired while queued (or on
		// shutdown): resolving on a dead context would only churn through
		// intent writes that immediately fail.
		resolved = set.Media.ResolveMedia(ctx, inst, identity, sessionID, chatMessageID, msg)
		started = true
	}
	finalizeCtx, finalizeCancel := context.WithTimeout(context.Background(), mediaFinalizeTimeout)
	defer finalizeCancel()
	if err := ctx.Err(); resolveRemote && err != nil {
		// Refs resolved before the deadline already sit in object storage but
		// will not gain an attachment row. Nothing is deleted here — their
		// intent-ledger rows were written before the uploads, and the
		// reconciler reclaims unreferenced objects after the settle delay.
		dropped := resolved.MediaRefs
		resolved.MediaRefs = nil
		r.logger.Warn("channel router: media resolution incomplete; using placeholder",
			"channel_type", string(msg.Source.ChannelType),
			"event_id", msg.EventID,
			"message_id", msg.MessageID,
			"error", err)
		// The log above is the only record of this, and the person who sent
		// the attachment cannot read it. The resolver was cut off or never
		// started, and cannot see the refs dropped just above, so the notice
		// it owns does not cover them either.
		//
		// A resolver that does not implement the interface is left untouched:
		// the assertion misses and nothing else on this path changes.
		if notifier, ok := set.Media.(MediaAbandonNotifier); ok {
			r.notifyMediaAbandoned(notifier, inst, msg, MediaAbandonment{Cause: err, Started: started, Dropped: dropped})
		}
	}
	bindRes, bindErr := set.Session.BindMedia(finalizeCtx, BindMediaParams{
		MessageID:            chatMessageID,
		SessionID:            sessionID,
		WorkspaceID:          inst.WorkspaceID,
		Sender:               identity.UserID,
		IssueID:              issue.ID,
		IssueDescriptionBase: issueDescriptionBase,
		IssueCommandText:     issueCommandText,
		Body:                 resolved.Text,
		MediaRefs:            resolved.MediaRefs,
		PersistBody:          resolveRemote && resolved.Text != msg.Text,
	})
	if bindErr == nil && bindRes.InitialTitle != "" && r.lifecycle != nil {
		creatorID := identity.UserID
		if msg.Source.ChatType == channel.ChatTypeGroup {
			creatorID = inst.InstallerUserID
		}
		r.lifecycle.ChannelChatTitleInitialized(inst.WorkspaceID, creatorID, sessionID, bindRes.InitialTitle)
		r.lifecycle.GenerateChannelChatTitle(inst.WorkspaceID, creatorID, sessionID, bindRes.InitialTitle, bindRes.TitleSource)
	}
	if bindErr != nil {
		// Never delete inline: the attachments may or may not have landed
		// (an ambiguous commit), but the intent rows are deleted in the SAME
		// transaction, so the ledger already reflects whichever outcome is
		// durable and the reconciler settles the objects.
		r.logger.Warn("channel router: media attachment binding failed",
			"channel_type", string(msg.Source.ChannelType),
			"event_id", msg.EventID,
			"message_id", msg.MessageID,
			"err", bindErr)
	}
	if bindErr == nil && issue.ID.Valid && len(resolved.MediaRefs) > 0 {
		r.issues.PublishAttachmentsChanged(finalizeCtx, issue, identity.UserID)
	}
	if issueTaskID.Valid {
		if err := r.tasks.PromoteDeferredChannelIssueTask(finalizeCtx, issueTaskID); err != nil {
			r.logger.Warn("channel router: media-ready issue task promotion failed",
				"channel_type", string(msg.Source.ChannelType),
				"event_id", msg.EventID,
				"message_id", msg.MessageID,
				"task_id", util.UUIDToString(issueTaskID),
				"err", err)
		}
	}
	if err := r.tasks.PromoteChannelChatTasksIfMediaReady(finalizeCtx, sessionID); err != nil {
		r.logger.Warn("channel router: media-ready task promotion failed",
			"channel_type", string(msg.Source.ChannelType),
			"event_id", msg.EventID,
			"message_id", msg.MessageID,
			"err", err)
	}
}

// notifyMediaAbandoned hands the abandonment to the resolver without making
// finalization wait for it. The notice is a chat write: it can wait on a
// profile lookup, on the chat's turn behind an answer already streaming, and
// on the server's acknowledgement, and none of that may spend the budget that
// binds the message, clears its pending-media marker and promotes its task.
//
// It starts before finalization rather than after, because nothing in the
// notice depends on how finalization goes. The refs are already dropped, so
// the message is bound with the placeholder either way and the agent reads
// "[Image]" with no file behind it: "the attachment did not arrive" is true
// whatever the bind returns. Starting first gives the notice its best chance
// of reaching the chat ahead of the agent's answer, which cannot begin until
// the promotion below.
//
// It is counted in mediaWg, so Drain waits for it like any other media work;
// its own deadline is what keeps that wait bounded.
func (r *Router) notifyMediaAbandoned(n MediaAbandonNotifier, inst ResolvedInstallation, msg channel.InboundMessage, a MediaAbandonment) {
	r.mediaWg.Add(1)
	go func() {
		defer r.mediaWg.Done()
		defer channel.RecoverPanic(r.logger, "media abandoned notice", "event_id", msg.EventID)
		ctx, cancel := context.WithTimeout(context.Background(), mediaAbandonNoticeTimeout)
		defer cancel()
		n.NotifyMediaAbandoned(ctx, inst, msg, a)
	}()
}

func (r *Router) finishMediaQueue(key string, done chan struct{}) {
	r.mediaQueueMu.Lock()
	defer r.mediaQueueMu.Unlock()
	entry, ok := r.mediaQueues[key]
	if !ok || entry.tail != done {
		return
	}
	delete(r.mediaQueues, key)
}

// scheduleRunWithFresh hands the per-session/context run trigger to the
// debouncer (or fires it inline when batching is disabled).
func (r *Router) scheduleRunWithFresh(
	set ResolverSet,
	inst ResolvedInstallation,
	msg channel.InboundMessage,
	sessionID, initiatorUserID, bindingID pgtype.UUID,
	routeRevision int64,
	fresh bool,
	contextRevision int64,
	throughMessageID pgtype.UUID,
) {
	r.scheduleRunMode(
		set, inst, msg, sessionID, initiatorUserID, bindingID,
		routeRevision, fresh, contextRevision, true, throughMessageID,
	)
}

func (r *Router) scheduleRecoveredRun(
	set ResolverSet,
	inst ResolvedInstallation,
	msg channel.InboundMessage,
	sessionID, initiatorUserID, bindingID pgtype.UUID,
	routeRevision, contextRevision int64,
	throughMessageID pgtype.UUID,
) {
	r.scheduleRunMode(
		set, inst, msg, sessionID, initiatorUserID, bindingID,
		routeRevision, false, contextRevision, false, throughMessageID,
	)
}

func (r *Router) scheduleRunMode(
	set ResolverSet,
	inst ResolvedInstallation,
	msg channel.InboundMessage,
	sessionID, initiatorUserID, bindingID pgtype.UUID,
	routeRevision int64,
	fresh bool,
	contextRevision int64,
	replace bool,
	throughMessageID pgtype.UUID,
) {
	if r.batcher == nil {
		r.flushChatRun(
			set, inst, msg, sessionID, initiatorUserID, bindingID,
			routeRevision, fresh, contextRevision, !replace, throughMessageID,
		)
		return
	}
	key := keyForSessionContext(sessionID, contextRevision)
	flush := func() {
		// A later message in this same durable context generation may replace
		// the closure. /clear advances the generation and therefore uses a distinct
		// batch key; the pre-boundary flush remains armed independently.
		r.flushChatRun(
			set, inst, msg, sessionID, initiatorUserID, bindingID,
			routeRevision, fresh, contextRevision, !replace, throughMessageID,
		)
	}
	if replace {
		r.batcher.Schedule(key, flush)
	} else {
		r.batcher.ScheduleIfAbsent(key, flush)
	}
}

// chatRunFlushTimeout bounds the detached flush (session reload + enqueue +
// notice), which runs on its own fresh context.
const chatRunFlushTimeout = 10 * time.Second

// flushChatRun is the debounced run-trigger: reload session, enqueue exactly
// one chat task for the window, and emit the offline/archived notice (only
// known here now) via the replier. Errors are logged, not returned.
func (r *Router) flushChatRun(
	set ResolverSet,
	inst ResolvedInstallation,
	msg channel.InboundMessage,
	sessionID, initiatorUserID, bindingID pgtype.UUID,
	routeRevision int64,
	forceFresh bool,
	contextRevision int64,
	recovered bool,
	throughMessageID pgtype.UUID,
) {
	defer channel.RecoverPanic(r.logger, "chat run trigger", "event_id", msg.EventID, "chat_session_id", uuidString(sessionID))
	ctx, cancel := context.WithTimeout(context.Background(), chatRunFlushTimeout)
	defer cancel()

	session, err := r.reader.GetChatSession(ctx, sessionID)
	if err != nil {
		r.logger.Error("channel router: flush reload chat session failed",
			"chat_session_id", uuidString(sessionID), "err", err.Error())
		r.clearTyping(ctx, set, sessionID, TypingSettlement{WorkspaceID: inst.WorkspaceID, InstallationID: inst.ID, ThroughMessageID: throughMessageID, ContextRevision: contextRevision})
		return
	}
	task, err := r.tasks.EnqueueChannelChatTask(
		ctx, session, initiatorUserID, forceFresh, contextRevision, bindingID, routeRevision,
	)
	if err != nil {
		// No task was enqueued, so no task lifecycle event will ever publish and
		// the platform's bus-driven typing clear can never fire. Clear the
		// indicator here (before any notice) so the "processing" reaction does
		// not stick on the user's message.
		r.clearTyping(ctx, set, sessionID, TypingSettlement{WorkspaceID: inst.WorkspaceID, InstallationID: inst.ID, ThroughMessageID: throughMessageID, ContextRevision: contextRevision})
		switch {
		case errors.Is(err, service.ErrChatTaskAgentNoRuntime):
			r.emitFlushReply(ctx, set, inst, msg, sessionID, bindingID, routeRevision, OutcomeAgentOffline)
		case errors.Is(err, service.ErrChatTaskAgentArchived):
			r.emitFlushReply(ctx, set, inst, msg, sessionID, bindingID, routeRevision, OutcomeAgentArchived)
		default:
			r.logger.Error("channel router: flush enqueue chat task failed",
				"chat_session_id", uuidString(sessionID), "err", err.Error())
		}
		return
	}
	// A recovered run belongs to earlier messages; msg is only the one that
	// re-armed it, and its own run already sends the notice.
	if !recovered {
		r.emitIfAgentWaiting(ctx, set, inst, msg, task, sessionID, bindingID, routeRevision)
	}
}

// emitIfAgentWaiting tells the sender when the run just queued cannot start
// because it needs their two-step verification or because the agent's runtime is
// offline. The run is safe either way, so a failed lookup only costs the notice.
func (r *Router) emitIfAgentWaiting(ctx context.Context, set ResolverSet, inst ResolvedInstallation, msg channel.InboundMessage, task db.AgentTaskQueue, sessionID, bindingID pgtype.UUID, routeRevision int64) {
	held, err := r.tasks.TaskAwaitsVerification(ctx, task.ID)
	if err != nil {
		r.logger.Warn("channel router: verification lookup for a queued chat task failed",
			"chat_session_id", uuidString(sessionID), "task_id", uuidString(task.ID), "err", err.Error())
	}
	if held {
		// Nothing is being worked on until they verify.
		r.clearTyping(ctx, set, sessionID, TypingSettlement{WorkspaceID: inst.WorkspaceID, InstallationID: inst.ID})
		r.emitFlushReply(ctx, set, inst, msg, sessionID, bindingID, routeRevision, OutcomeNeedsVerification)
		return
	}
	waiting, err := r.tasks.TaskAwaitsRuntime(ctx, task)
	if err != nil {
		r.logger.Warn("channel router: runtime lookup for a queued chat task failed",
			"chat_session_id", uuidString(sessionID), "task_id", uuidString(task.ID), "err", err.Error())
		return
	}
	if waiting {
		r.emitFlushReply(ctx, set, inst, msg, sessionID, bindingID, routeRevision, OutcomeAgentWaiting)
	}
}

// clearTyping asks the platform to drop the "processing" indicator for a session
// whose flush produced no task run. A nil TypingNotifier (platform without the
// feature) is a no-op.
func (r *Router) clearTyping(ctx context.Context, set ResolverSet, sessionID pgtype.UUID, scope TypingSettlement) {
	if set.Typing != nil {
		set.Typing.OnSettled(ctx, sessionID, scope)
	}
}

// emitFlushReply delivers a status notice for a flushed run.
func (r *Router) emitFlushReply(ctx context.Context, set ResolverSet, inst ResolvedInstallation, msg channel.InboundMessage, sessionID, bindingID pgtype.UUID, routeRevision int64, outcome Outcome) {
	if set.Replier == nil {
		return
	}
	res := Result{
		Outcome:              outcome,
		InstallationID:       inst.ID,
		ChatSessionID:        sessionID,
		ChannelBindingID:     bindingID,
		ChannelRouteRevision: routeRevision,
		Sender:               msg.Source.SenderID,
	}
	if outcome == OutcomeNeedsVerification {
		_, slug := r.issueWorkspaceIdentity(ctx, inst.WorkspaceID)
		res.VerifyURL = channel.ChatWebLink(r.appURL, slug, uuidString(sessionID))
	}
	set.Replier.Reply(ctx, inst, msg, res)
}

// scheduleReply detaches the OutboundReplier from the ACK critical path. The
// reply goroutine uses a fresh context with a ReplyTimeout deadline so it is
// independent of the inbound emit ctx (which the adapter cancels when its
// receive loop exits). A nil replier short-circuits — no goroutine.
func (r *Router) scheduleReply(set ResolverSet, inst ResolvedInstallation, msg channel.InboundMessage, res Result) {
	if set.Replier == nil {
		return
	}
	r.replyWg.Add(1)
	go func() {
		defer r.replyWg.Done()
		defer channel.RecoverPanic(r.logger, "outbound reply", "event_id", msg.EventID)
		ctx, cancel := context.WithTimeout(context.Background(), r.replyTimeout)
		defer cancel()
		set.Replier.Reply(ctx, inst, msg, res)
		if ctx.Err() == context.DeadlineExceeded {
			r.logger.Warn("channel router: outbound reply timed out",
				"event_id", msg.EventID, "outcome", string(res.Outcome),
				"timeout", r.replyTimeout.String())
		}
	}()
}

// keyForSession is the batcher key. chat_session_id is globally unique.
func keyForSession(sessionID pgtype.UUID) string {
	return string(sessionID.Bytes[:])
}

func keyForSessionContext(sessionID pgtype.UUID, contextRevision int64) string {
	return fmt.Sprintf("%s:%d", keyForSession(sessionID), contextRevision)
}

// applyFinalize flips the in-flight claim row to its terminal state,
// token-fenced. Best-effort: a transport failure cannot abort the outcome.
func (r *Router) applyFinalize(ctx context.Context, set ResolverSet, instID pgtype.UUID, messageID string, claimToken pgtype.UUID, action dedupFinalize) {
	switch action {
	case finalizeMark:
		_ = set.Dedup.Mark(ctx, instID, messageID, claimToken)
	case finalizeRelease:
		_ = set.Dedup.Release(ctx, instID, messageID, claimToken)
	case finalizeNone:
	}
}

func (r *Router) drop(ctx context.Context, set ResolverSet, msg channel.InboundMessage, instID pgtype.UUID, reason DropReason) Result {
	_ = set.Audit.RecordDrop(ctx, instID, msg, reason)
	return Result{Outcome: OutcomeDropped, DropReason: reason, InstallationID: instID}
}

func (r *Router) createIssue(ctx context.Context, inst ResolvedInstallation, originType string, creatorUserID, sessionID pgtype.UUID, cmd IssueCommand, issuePrefix string, assignedRunFireAt time.Time) (service.IssueCreateResult, error) {
	cmd.Title = strings.TrimSpace(util.SanitizeTextForPostgres(cmd.Title))
	if cmd.Title == "" {
		return service.IssueCreateResult{}, ErrEmptyIssueTitle
	}
	params := service.IssueCreateParams{
		WorkspaceID:  inst.WorkspaceID,
		Title:        cmd.Title,
		Description:  pgtype.Text{String: cmd.Description, Valid: cmd.Description != ""},
		Status:       "todo",
		Priority:     "none",
		AssigneeType: pgtype.Text{String: "agent", Valid: true},
		AssigneeID:   inst.AgentID,
		CreatorType:  "member",
		CreatorID:    creatorUserID,
		OriginType:   pgtype.Text{String: originType, Valid: originType != ""},
		OriginID:     sessionID,
	}
	// Without a BroadcastPayload the service emits its minimal
	// {"issue_id": ...} stub, and every issue:created consumer that reads the
	// "issue" key drops the event — most visibly the subscriber listener, which
	// needs id + creator_id and so never subscribed the person who typed
	// /issue to their own issue. IssueToMap is the shared renderer for events
	// published outside the HTTP handler; it stays key-compatible with the
	// IssueResponse that handler path broadcasts, so clients see one issue
	// shape regardless of which entry point created the issue.
	opts := service.IssueCreateOpts{
		AssignedAgentRunFireAt: assignedRunFireAt,
		BroadcastPayload: func(issue db.Issue, _ []db.Attachment, _ []db.IssueLabel) map[string]any {
			// Plain IssueToMap is authoritative here: this path always creates
			// with the built-in "todo" above, and a built-in status IS its own
			// category, so no catalog read is possible or needed. (MUL-6243)
			return map[string]any{"issue": service.IssueToMap(issue, issuePrefix)}
		},
	}
	return r.issues.Create(ctx, params, opts)
}

// issueWorkspaceIdentity reads the workspace slug and issue key prefix. A read
// failure is not worth failing issue creation over, so it degrades to empty and
// only the rendered identifier/link suffers.
func (r *Router) issueWorkspaceIdentity(ctx context.Context, workspaceID pgtype.UUID) (prefix, slug string) {
	ws, err := r.reader.GetWorkspace(ctx, workspaceID)
	if err != nil {
		r.logger.Warn("channel engine: workspace lookup for issue identity failed",
			"workspace_id", util.UUIDToString(workspaceID), "error", err)
		return "", ""
	}
	return ws.IssuePrefix, ws.Slug
}

// ErrEmptyIssueTitle is a defensive invariant error. Router handles a
// user-authored empty title as OutcomeIssueUsage before calling createIssue.
var ErrEmptyIssueTitle = errors.New("issue title is empty")

var _ channel.InboundHandler = (*Router)(nil).Handle
