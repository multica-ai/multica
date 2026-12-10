package wecom

// Send WeCom completions and inbox events through the lease-holding WebSocket.
// Seal the task's existing stream bubble when available, including for empty
// completions; otherwise send an addressed plain message from the delivery row.
//
// Off-lease events require Redis relay. Without it, deployments need one backend
// replica; no live connection can still lose a delivery. Relayed replies carry
// task IDs so the receiver seals the original bubble instead of duplicating it.
// Ignore sessions without a WeCom binding.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// outboundQueries is the slice of generated queries the WeCom outbound
// subscriber needs. *db.Queries satisfies it.
type outboundQueries interface {
	// GetChannelTaskDelivery is the route this turn was admitted on, stamped
	// when the question was ingested. Read by task rather than by session
	// because /new and /clear re-point a session at a different binding: an
	// answer still in flight across one of those belongs to the room that
	// asked, not to whatever the session points at by the time it lands.
	GetChannelTaskDelivery(ctx context.Context, taskID pgtype.UUID) (db.ChannelTaskDelivery, error)
	// GetTaskChannelOrigin is the origin gate's whole question — does the task
	// row exist, and did its input arrive over a channel — in one round trip.
	// It answers what GetAgentTask followed by TaskHasChannelIngestedMessages
	// answers, and the query is a transcription of
	// engine.TaskInputIsChannelIngested rather than a second opinion on it.
	GetTaskChannelOrigin(ctx context.Context, id pgtype.UUID) (db.GetTaskChannelOriginRow, error)
	// GetAgentTask is the round matcher's, not the gate's: it resolves an
	// auto-retry clone back to the turn that owns its input batch, which is the
	// id the round was bound under. NewOutbound passes this same value as the
	// roundTaker's taskLookup.
	GetAgentTask(ctx context.Context, id pgtype.UUID) (db.AgentTaskQueue, error)
	GetChannelInstallation(ctx context.Context, arg db.GetChannelInstallationParams) (db.ChannelInstallation, error)
	// The two member lookups the inbox push picks its bot with, in the order it
	// tries them: the acting agent's own bot first, then the recipient-wide one
	// as the fallback. See memberBindingFor.
	FindChannelBindingForMemberOnAgentInstallation(ctx context.Context, arg db.FindChannelBindingForMemberOnAgentInstallationParams) (db.ChannelUserBinding, error)
	FindChannelBindingForMember(ctx context.Context, arg db.FindChannelBindingForMemberParams) (db.ChannelUserBinding, error)
	GetWorkspace(ctx context.Context, id pgtype.UUID) (db.Workspace, error)
	ListAttachmentsByChatMessage(ctx context.Context, arg db.ListAttachmentsByChatMessageParams) ([]db.Attachment, error)
	// Which language this round's bubble is closed in: a 1:1 reads the asker's
	// own Multica profile, a room the deployment's (language.go).
	languageLookup
}

const defaultChannelInstallationIDsSetting = "default_channel_installation_ids"

// deliveryLookup is the pair of reads that turn a task id into the WeCom chat
// its words go to: the delivery row the engine wrote when the question was
// ingested, and the installation whose socket carries them. Shared with the
// typing indicator's failure notice, which addresses a bubble-less round the
// same way the answer does (taskAddress). *db.Queries satisfies it.
type deliveryLookup interface {
	GetChannelTaskDelivery(ctx context.Context, taskID pgtype.UUID) (db.ChannelTaskDelivery, error)
	GetChannelInstallation(ctx context.Context, arg db.GetChannelInstallationParams) (db.ChannelInstallation, error)
}

// Outbound delivers an agent's chat reply back to WeCom over the same aibot
// WebSocket the inbound loop owns, sealing the round's bubble with it where
// there still is one. Registered against the shared event bus; sessions with no
// wecom binding are silently ignored.
type Outbound struct {
	q outboundQueries
	// tasks is the retry-clone lookup behind rounds(): the same *db.Queries
	// as q, narrowed to the one row the round matcher reads.
	tasks   taskLookup
	senders *sendersRegistry
	streams *streamStore
	logger  *slog.Logger

	// objects is the deployment's object storage, or nil when there is none.
	// Non-nil is what turns file delivery on (outbound_media.go).
	objects mediaObjectStore

	// spawn runs an attachment delivery. A field rather than a bare `go` so a
	// test can run it inline and observe the result deterministically.
	spawn func(func())

	// metrics counts what happened to each reply. Nil discards; see
	// outbound_outcome.go for why the drop breakdown exists at all.
	metrics Metrics

	// relay routes a reply to the replica holding the bot's socket when this
	// one does not. Nil on a deployment with no Redis, where it is also
	// unnecessary: one replica publishes and holds the socket both.
	// noticeRouter rather than *RelayOutbound: publish is the only method used
	// here, it is the seam typing_indicator.go already routes through, and a
	// concrete type makes "was this ending routed at all" untestable — which is
	// exactly the question three gaps hid behind.
	relay noticeRouter

	// Two counters bound attachment delivery, and they are two because one
	// cannot be in both places at once.
	//
	// admittedAttachments counts goroutines this subscriber has started and
	// not yet seen return. It is claimed before the spawn, so it bounds the
	// attachment lookup each goroutine runs as well as the goroutine itself.
	// Nothing is known about the turn at that point, so exceeding it can only
	// be logged.
	//
	// pendingAttachments counts deliveries that have looked the turn up and
	// found a file. It is claimed after the lookup, which is what lets a
	// delivery refused for want of capacity be reported to the user without
	// ever warning about a file that never existed.
	//
	// The admitted cap is deliberately the larger of the two, so that a
	// backlog of turns that DO carry a file fills the pending cap first and is
	// shed on the path that can say what was dropped. Reaching the admitted cap
	// does not imply the pending cap is full: admission is held for a
	// goroutine's whole life, including its lookup and including turns that
	// turn out to carry no file, and those never claim a pending slot at all.
	pendingMu           sync.Mutex
	pendingAttachments  int
	admittedAttachments int
}

// NewOutbound builds the WeCom outbound subscriber. senders is the same
// process-wide registry the wecom.ChannelDeps and OutboundReplier were
// built with — reply delivery goes through the live wsSender for the
// binding's installation, so a session whose Supervisor lost the lease
// mid-flight is routed over the relay or dropped, never given a second
// connection.
//
// streams is the same store the typing indicator writes to; nil disables the
// in-place reply and leaves every answer going out as a new message.
//
// WithAttachments is the one option that changes what can be delivered: pass
// the deployment's object storage and the files an agent produced are
// delivered into the chat behind the answer.
func NewOutbound(q outboundQueries, senders *sendersRegistry, streams *streamStore, logger *slog.Logger, opts ...OutboundOption) *Outbound {
	if logger == nil {
		logger = slog.Default()
	}
	o := &Outbound{
		q:       q,
		tasks:   q,
		senders: senders,
		streams: streams,
		logger:  logger,
		spawn:   func(f func()) { go f() },
	}
	for _, opt := range opts {
		opt(o)
	}
	return o
}

// Register subscribes to the chat-done and inbox events on the bus.
func (o *Outbound) Register(bus *events.Bus) {
	bus.Subscribe(protocol.EventChatDone, o.handleEvent)
	// task:failed and task:cancelled are NOT subscribed here, and that is the
	// one place this adapter deliberately departs from #7952 as merged.
	//
	// A run that ends has a bubble waiting on it, and only the typing
	// indicator can seal that bubble — sending the notice from here would
	// leave the bubble spinning beside it, and subscribing in both places
	// would put two messages in the chat for one failure. So the indicator
	// owns every ending (typing_indicator.go), and it carries the same words
	// #7952 established: the platform's own redacted reason when there is
	// one, through taskFailedContent below.
	// Inbox notifications delivered through the smart bot: when the
	// recipient member has a WeCom binding with a live connection, their
	// inbox:new items are pushed to the aibot as a markdown card.
	bus.Subscribe(protocol.EventInboxNew, o.handleInboxNew)
}

func (o *Outbound) handleEvent(e events.Event) {
	// Bus delivery is synchronous — a stuck WS write must not wedge the
	// publish call site. Fresh ctx with a tight timeout, same as Slack.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// One place records an undelivered reply, so a drop is counted exactly
	// once and always carries a reason. The branches inside processEvent that
	// end a turn without an error of their own record themselves and return
	// nil; everything that surfaces here is classified from the error.
	if err := o.processEvent(ctx, e); err != nil {
		if reason := unconfirmedReason(err); reason != "" {
			o.unconfirmed(ctx, e, reason, err)
		} else {
			o.dropped(ctx, e, classifyDrop(err), err)
		}
	}
}

// answerOutcome is what deliverAnswer reports back about a turn's words, for
// the two decisions its caller still has to make once they are gone.
type answerOutcome struct {
	// addr is where the words went, or the zero value when none did. It is the
	// address the files that follow are sent to.
	addr roundAddress

	// spoke says words reached the user from THIS process. It is what the
	// attachment path needs to know whether the files are the whole answer:
	// a sealed bubble already put text on the screen, so files failing behind
	// it are a file problem, not a reply this adapter owed and lost.
	spoke bool

	// routed says the turn was handed to the replica holding the socket. That
	// replica sends the files too (relayFrame.CarriesFiles), so this one must
	// not, or the user gets each attachment twice.
	routed bool
}

func (o *Outbound) processEvent(ctx context.Context, e events.Event) error {
	sessionID, err := util.ParseUUID(e.ChatSessionID)
	if err != nil || !sessionID.Valid {
		// Issue / autopilot tasks carry no chat_session.
		return nil
	}
	// chat:done is the only event this subscriber takes — the typing indicator
	// owns task:failed, because only it can seal the bubble that turn opened,
	// and two subscribers would answer the same failure twice. So the reply
	// text comes straight off the chat:done payload rather than through
	// deliverableContent, which exists to serve both.
	content := chatDoneContent(e.Payload)

	// An empty completion does NOT end the turn here, and that is the one
	// place this path has to differ from main. A bubble is already on the
	// asker's screen, and returning now would leave it turning until the
	// server's window runs out. deliverAnswer seals it with words instead —
	// merged, no reply, or no reply but files — and files still go out
	// underneath. The nothing_to_say exit lives there, where it can tell the
	// two cases apart.
	// Only bound, non-empty completions reach here, so classify the task
	// origin before loading credentials or sending. A question asked in the
	// Multica web UI can reuse a session that originated in WeCom — and its
	// answer belongs only in Multica. Without this gate that answer is pushed
	// into the WeCom chat, which in a group means in front of everyone in the
	// room. slack/outbound.go:118 and the lark and dingtalk equivalents all
	// gate here; WeCom was the one that did not.
	//
	// Fails closed: an origin we cannot establish is not delivered.
	//
	// Asked BEFORE the take, which is the line that consumes the round. Every
	// way a web run could touch this room is on the far side of it: the take
	// removes the bubble the room's own question opened, and deliverAnswer seals
	// it — with the answer, or with the copy pack's StreamNoReply when the
	// completion is empty. Sealing is not sending, so a gate placed inside
	// deliverAnswer would still cost the asker in the room the bubble they were
	// waiting on, and they would read a web run's ending in it. An answer that
	// must not reach the room must not take over the room's message either. The
	// failure notice orders its own gate the same way, and for the same reason
	// — see originOf in typing_indicator.go.
	//
	// Everything up to here is a read. Keep it that way.
	//
	// The empty completion is deliberately NOT short-circuited ahead of this.
	// An agent that finished with nothing to add still owes the room's bubble
	// an ending, and returning early would leave it spinning forever; the turn
	// that genuinely had nothing to say names itself as skipNothingToSay inside
	// deliverAnswer, where it is known that no bubble was waiting on it.
	taskID, ok := chatDoneTaskID(e)
	if !ok {
		o.dropped(ctx, e, dropTaskMissing, nil)
		return nil
	}
	// One keyed read, not two: GetTaskChannelOrigin answers what GetAgentTask
	// followed by engine.TaskInputIsChannelIngested answers, and answers it the
	// same way — including for a task whose input batch has no owner, which is
	// channel-ingested. This read is synchronous on the completion response
	// (see the query's comment), so the round trip it saves is one the daemon
	// waits for.
	origin, err := o.q.GetTaskChannelOrigin(ctx, taskID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Cancelled and deleted while its completion was in flight. NOT
			// folded into "asked in the web UI": that exit is the ordinary one
			// and this row was owed an answer.
			o.dropped(ctx, e, dropTaskMissing, nil)
			return nil
		}
		// Recorded rather than returned. The caller would file a context error
		// as an unconfirmed delivery — unconfirmedReason maps it to
		// "interrupted", which tells an operator the user may ALREADY HAVE this
		// reply and a resend would duplicate it. Nothing was written to a
		// socket here and nothing was going to be: this gate is upstream of
		// every send. The honest record is the one dropTransport describes.
		o.dropped(ctx, e, dropTransport, err)
		return nil
	}
	if !origin.ChannelIngested {
		// Give the bubble back. A run typed in Multica can hold the room's
		// round — it is bound off task:queued, and a chat task's event carries
		// nothing that tells the two apart — so returning here without
		// releasing leaves the round bound to a run that will never close it:
		// the asker watches the bubble turn until the platform ends it, and
		// their own answer finds no round and degrades to a plain message.
		// The same release the failure and cancellation gates perform.
		if o.streams != nil {
			o.streams.releaseRound(sessionID, taskIDFromEvent(e))
		}
		o.skipped(ctx, e, skipOriginNotChannel)
		return nil
	}

	// Whether the agent produced files for this turn, decided before the seal
	// because what the seal has to do depends on it. Everything it reads is
	// already in hand, so a deployment with no storage costs no query.
	carriesFiles := o.mayCarryAttachments(e)

	// The take removes the round under the store's lock, which is what makes
	// two closers racing for one run produce one closing frame. Whether it
	// found a bubble is all deliverAnswer needs to know: the bubble is a cache,
	// and a round with none goes down the plain path.
	t, _ := o.rounds().take(ctx, sessionID, byTask(taskIDFromEvent(e)))
	said, err := o.deliverAnswer(ctx, e, taskID, t, content, carriesFiles, origin.BatchOwnerUnknown)
	if errors.Is(err, errOutcomeRecorded) {
		// The branch that tried to speak has already filed its own outcome
		// through recordSend. Counting it here as well is the double count
		// this sentinel exists to make impossible.
		return nil
	}
	if errors.Is(err, errNothingToSay) {
		// Counted by whichever branch declined to speak — each one names its
		// own reason, and a blanket count here would file a revoked
		// installation and a silent agent under the same label.
		return nil
	}
	if err != nil {
		return err
	}
	if said.routed {
		// The replica holding the socket owns the rest of this turn, files
		// included — relayFrame.CarriesFiles is how it knows. Sending them from
		// here as well would put every attachment in the chat twice. A
		// published frame is owed an outcome by the relay, which records the
		// drop itself if nobody takes it (RelayOutbound.watchOutcomes).
		return nil
	}
	// Then whatever the agent produced alongside the words, as its own message —
	// a WeCom reply cannot carry a file inline. It goes wherever the answer just
	// went, bubble or plain message, which is the one address this turn has
	// established belongs to the room that asked. An address the round never
	// learned is a no-op inside deliverAttachments.
	//
	// carriesTheReply is true only when nothing has been shown to the user yet,
	// which makes the files the whole answer and their outcome the reply's. A
	// sealed bubble or a sent message has already settled that, so this is read
	// off what deliverAnswer did rather than off the completion being empty:
	// an empty completion under a bubble was answered in words all the same.
	o.deliverAttachments(e, attachmentTarget{
		InstallationID: said.addr.InstallationID,
		ChatID:         said.addr.ChatID,
		ChatType:       said.addr.ChatType,
		SessionID:      e.ChatSessionID,
		// Resolved here rather than at the failure, which happens on a detached
		// goroutine with no context left to read a profile with. In a 1:1 the
		// bound chatid IS the reader's userid, which is what localeFor wants; a
		// room ignores it and reads the deployment's language (language.go).
		Locale: localeFor(ctx, o.q, said.addr.InstallationID, said.addr.ChatType, said.addr.ChatID),
	}, !said.spoke)
	return nil
}

// deliverAnswer writes an agent's answer wherever this round can still be
// reached, in the order the user would rather have it.
//
// The bubble comes first: the round opened one when the question arrived and
// the whole point of the feature is that the answer replaces it in place.
// Everything else is an ordinary message to the chat the task's delivery row
// names.
//
// Nothing here re-asks where the question came from. processEvent has already
// refused every run that is not this room's, which is what makes it safe for
// this function to write without asking.
// ownerUnknown is the origin gate's second fact, carried rather than re-read:
// it decides the LOG LEVEL on a turn that turns out to have no delivery row,
// and nothing else. See sendAsMessage.
func (o *Outbound) deliverAnswer(ctx context.Context, e events.Event, taskID pgtype.UUID, t roundTurn, content string, carriesFiles, ownerUnknown bool) (answerOutcome, error) {
	if t.HasBubble {
		// A bubble on screen has to end in words. An empty completion is a
		// legitimate outcome — the agent had nothing to add — but an endless
		// spinner is not, so the copy stands in for the silence. The round's own
		// language, captured when its bubble was opened. And when the agent said
		// nothing but produced files, the silence is not the end of the turn at
		// all: those files arrive as their own messages right underneath, so a
		// bubble reading "nothing to reply this round" would contradict the next
		// thing on screen.
		//
		// A ROUND THAT WAITED IN LINE SAYS THE SAME THING AS ONE THAT DID NOT.
		// Another round being open when this one was painted is not evidence
		// that the reply ahead covered this message, so there is no "merged
		// with the previous reply" notice: that would need a real merge signal.
		text := content
		if !hasVisibleChar(text) {
			c := copyFor(t.Handle.Locale)
			switch {
			case carriesFiles:
				text = c.StreamNoReplyWithFiles
			default:
				text = c.StreamNoReply
			}
		}
		// A closing frame is capped at the same 20480 bytes as any other body
		// and is CLIPPED to fit: the answer ends in an ellipsis and the rest of
		// it is nowhere the reader can get to. So the bubble carries what one
		// frame holds and the remainder follows as ordinary messages, split and
		// numbered the way sendTextCtx splits an answer with no bubble.
		head, rest := splitForBubble(text)
		sealErr := o.finishStream(ctx, t.Handle, head)
		switch classifySeal(sealErr) {
		case sealOnScreen:
			o.sendRest(ctx, t.Handle, rest)
			o.delivered()
			return answerOutcome{addr: t.Handle.address(), spoke: true}, nil
		case sealUnknown:
			o.sendRest(ctx, t.Handle, rest)
			o.unconfirmed(ctx, e, unconfirmedSealReason(sealErr), sealErr)
			return answerOutcome{addr: t.Handle.address(), spoke: true}, nil
		}
		// Proof the words are not on screen: say them as a message, on a budget
		// the seal cannot have already spent. On main the answer always had the
		// full budget for its own message; falling back must not cost it that.
		content = text
		var cancel context.CancelFunc
		ctx, cancel = fallbackBudget(ctx)
		defer cancel()
	}
	if !hasVisibleChar(content) {
		// No bubble to close and nothing to say. That is the end of it: a
		// completion with no words and no file was never a message, and no
		// bubble is waiting on one.
		if !carriesFiles {
			// NOTHING TO SAY IS STILL AN ENDING, and it still has to reach the
			// bubble. Reaching here means no round was found ON THIS REPLICA;
			// off-lease the round is on a sibling, and returning silently left
			// it turning for the rest of the protocol's window over a turn that
			// had already finished.
			o.relaySeal(e, taskID, sealReasonNoReply, false)
			o.skipped(ctx, e, skipNothingToSay)
			return answerOutcome{}, errNothingToSay
		}
		// The agent said nothing but produced files, and those still have to
		// reach the room. sendAsMessage is where the delivery row names it; with
		// no words to carry it sends none, and returns the address the files go
		// to.
	}
	return o.sendAsMessage(ctx, e, taskID, content, carriesFiles, ownerUnknown)
}

// taskAddress resolves the chat a turn's words go to, off the task's own
// delivery row.
//
// Three outcomes, read off the two results together. An address that is
// known() is where to write. A zero address with no skip reason is a turn this
// adapter was never going to answer — no delivery row, or another platform's
// row — which is the silent, ordinary case on a bus every channel publishes
// to. A zero address WITH a reason is a turn that was ours until the
// installation was revoked, and that one is worth counting.
//
// The address comes off channel_task_delivery rather than off the session's
// current binding: /new and /clear re-point a session, and an answer produced
// across one of those belongs to the room that asked. The bubble path is
// already routed that way — its handle carries the address the question came in
// on — so both paths of this adapter answer where they were asked.
func taskAddress(ctx context.Context, q deliveryLookup, taskID pgtype.UUID) (roundAddress, skipReason, bool, error) {
	delivery, err := q.GetChannelTaskDelivery(ctx, taskID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// NO ROW AT ALL IS NOT THE SAME ANSWER as a row naming another
			// platform, and the third return is what keeps them apart. A run
			// typed in Multica has no row by design — EnqueueChatTask writes no
			// external delivery snapshot — so "no row" is the one answer that
			// leaves the origin still open, and the only one a caller should
			// spend further reads on.
			return roundAddress{}, "", false, nil
		}
		return roundAddress{}, "", false, fmt.Errorf("wecom: lookup task delivery: %w", err)
	}
	if delivery.ChannelType != channelTypeWecom {
		return roundAddress{}, "", true, nil
	}
	binding := wecomBindingFromTaskDelivery(delivery)
	inst, err := q.GetChannelInstallation(ctx, db.GetChannelInstallationParams{
		ID:          binding.InstallationID,
		ChannelType: channelTypeWecom,
	})
	if err != nil {
		return roundAddress{}, "", true, fmt.Errorf("wecom: load installation: %w", err)
	}
	if inst.Status != string(InstallationActive) {
		// Revoked between trigger and reply.
		return roundAddress{}, skipInstallationInactive, true, nil
	}
	return roundAddress{
		InstallationID: inst.ID,
		ChatID:         binding.ChannelChatID,
		ChatType:       aibotChatTypeFromChannel(channel.ChatType(binding.ChatType)),
	}, "", true, nil
}

// routeFrame hands a frame to the relay and answers what that produced. A
// caller with no second route reads it through relayPublish.routed; the inbox
// push reads all four states, because only it can fall back to another bot.
//
// THE NIL CHECK IS HERE BECAUSE THE FIELD IS AN INTERFACE. It used to be a
// *RelayOutbound, whose publish begins with `if r == nil`, so a call through a
// nil pointer was safe and the call sites relied on that without saying so.
// A nil interface has no receiver to run that guard, so widening the field
// silently removed the safety three call sites were standing on. One place to
// check it, so the next call site cannot forget.
func (o *Outbound) routeFrame(f relayFrame, eventID string) relayPublish {
	if o.relay == nil {
		return relayNotWired
	}
	return o.relay.publish(f, eventID)
}

// routeFrameAwaiting is routeFrame plus the acceptance wait: it asks the relay
// whether a replica actually took the frame, bounded by ctx. Only the inbox
// push asks, and only for the attempt that has a second route behind it -- see
// RelayOutbound.publishAwaitingHolder for why that distinction is worth a
// second entry point.
func (o *Outbound) routeFrameAwaiting(ctx context.Context, f relayFrame, eventID string) relayPublish {
	if o.relay == nil {
		return relayNotWired
	}
	return o.relay.publishAwaitingHolder(ctx, f, eventID)
}

// relaySeal asks whichever replica holds this round to close it. Routed by
// round ownership, so it needs no address — see relayKindSeal.
func (o *Outbound) relaySeal(e events.Event, taskID pgtype.UUID, reason string, carriesFiles bool) {
	id := util.UUIDToString(taskID)
	if id == "" {
		return
	}
	o.routeFrame(relayFrame{
		Kind:         relayKindSeal,
		SealReason:   reason,
		TaskID:       id,
		SessionID:    e.ChatSessionID,
		CarriesFiles: carriesFiles,
	}, id)
}

// sendAsMessage pushes an answer to the chat this turn was admitted on, for a
// round with no bubble left to put it in — a restart mid-run, a stream past its
// window, a frame the server refused. It returns where it spoke, which is where
// the files that follow go.
func (o *Outbound) sendAsMessage(ctx context.Context, e events.Event, taskID pgtype.UUID, content string, carriesFiles, ownerUnknown bool) (answerOutcome, error) {
	addr, skip, hadRow, err := taskAddress(ctx, o.q, taskID)
	if err != nil {
		return answerOutcome{}, err
	}
	if skip != "" {
		o.skippedFor(ctx, e.ChatSessionID, skip)
		return answerOutcome{}, errNothingToSay
	}
	if !addr.known() {
		// The two reasons to have no address are one quiet return from the
		// outside, and only one of them means somebody is waiting. Every turn
		// that reaches here is past the origin gate, so its question DID come
		// in over a channel — which is what makes a missing row worth a word
		// rather than the ordinary traffic of a shared bus. Ahead of the gate
		// this same branch also caught every question ever typed in the Multica
		// web UI, and an exit shared with those could only be silent.
		//
		// Behind the gate, a missing row means a turn the channel ingested and
		// nobody can now address. In a steady-state deployment there is no such
		// turn: the row is written inside the same transaction that enqueues a
		// channel task. What produces one is an upgrade, and the answer it
		// belongs to is going nowhere — so it is counted and warned about
		// rather than left as a quiet return. See skipNoDeliveryRow.
		switch {
		case hadRow:
			o.skippedFor(ctx, e.ChatSessionID, skipNotWecomTurn)
		case ownerUnknown:
			// The gate delivered this turn on the open side of an unanswerable
			// verdict: its input batch has no owner, so nothing here ever
			// established it was a channel's. Warning would put the loudest
			// line this adapter has on a pre-158 web turn that auto-retried.
			o.skippedFor(ctx, e.ChatSessionID, skipRouteUnattributable)
		default:
			o.skippedFor(ctx, e.ChatSessionID, skipNoDeliveryRow)
		}
		return answerOutcome{}, errNothingToSay
	}
	if o.senders == nil {
		return answerOutcome{}, errors.New("wecom: sender registry not configured")
	}
	sender := o.senders.get(addr.InstallationID)
	if sender == nil {
		// Before giving up: this reply may simply have been produced on the
		// wrong replica. Hand it to the one holding the socket.
		//
		// Counted by the replica that delivers it, not here — so a reply that
		// is routed and then delivered appears once, on the sender's side.
		// A reply routed while EVERY replica is mid-reconnect is read by
		// nobody and counted by nobody; that window is the durability problem
		// this deliberately does not solve (relay_outbound.go).
		if o.routeFrame(relayFrame{
			Kind:           relayKindReply,
			InstallationID: util.UUIDToString(addr.InstallationID),
			ChatID:         addr.ChatID,
			ChatType:       addr.ChatType,
			Content:        content,
			TaskID:         util.UUIDToString(taskID),
			MessageID:      chatDoneMessageID(e.Payload),
			WorkspaceID:    e.WorkspaceID,
			SessionID:      e.ChatSessionID,
			CarriesFiles:   carriesFiles,
		}, relayEventID(e, taskID)).routed() {
			o.logger.DebugContext(ctx, "wecom outbound: routed to the replica holding the socket",
				"installation_id", util.UUIDToString(addr.InstallationID), "chat_session_id", e.ChatSessionID)
			return answerOutcome{addr: addr, routed: true}, nil
		}
		// No live WS for this installation on this replica. Two causes:
		// (1) the Supervisor lost the lease or is mid-reconnect — transient,
		// and the user's next inbound message reaches the reconnected loop;
		// (2) on a multi-replica deployment the lease is held by a DIFFERENT
		// replica than the one that published this event, so it can never be
		// delivered from here (see the single-replica constraint in this
		// file's header). Either way, buffering is wrong — the reply is stale
		// by the time a socket returns — so we surface it to the caller's WARN
		// rather than drop it silently.
		return answerOutcome{}, errNoLiveConnection
	}
	// Words first — and only when there are any. An empty completion reaches
	// here only because a file is bound to the turn, and an empty markdown
	// message ahead of that file would be noise the user has to scroll past.
	//
	// Empty is hasVisibleChar's sense of it, not `!= ""`. A completion of "\n"
	// is a bubble with nothing in it on the reader's screen, and counting it as
	// the words that answered the turn also tells the file below it that the
	// reply has already been accounted for.
	if !hasVisibleChar(content) {
		return answerOutcome{addr: addr}, nil
	}
	err = sender.sendTextCtx(guardReply(ctx, o.q, addr.InstallationID), addr.ChatID, addr.ChatType, content)
	if errors.Is(err, errInstallationGone) && !errors.Is(err, errPartiallySent) {
		// Revoked while this answer waited for its turn on the socket. Not a
		// failed delivery: the same skip taskAddress files when the revocation
		// came before the address was read. The files go nowhere either.
		o.skippedFor(ctx, e.ChatSessionID, skipInstallationInactive)
		return answerOutcome{addr: addr}, errNothingToSay
	}
	// Recorded here rather than returned, so this send and the relay's go
	// through the one mapping in recordSend (#8344).
	o.recordSend(ctx, e.ChatSessionID, e.Type, err)
	if err != nil && !errors.Is(err, errPartiallySent) {
		// Nothing of the answer landed. The files are not an answer on their
		// own, so the turn ends here.
		//
		// errOutcomeRecorded, NOT err: recordSend above already filed this
		// send, and handleEvent counts every error processEvent returns. The
		// same refusal would land on the counters twice — measured, once, as
		// platform_refused = 2.
		return answerOutcome{addr: addr}, errOutcomeRecorded
	}
	// errPartiallySent still spoke: part of the answer is on the reader's
	// screen, and the files below it are not the reply.
	return answerOutcome{addr: addr, spoke: true}, nil
}

func wecomBindingFromTaskDelivery(delivery db.ChannelTaskDelivery) db.ChannelChatSessionBinding {
	return db.ChannelChatSessionBinding{
		ID: delivery.BindingID, InstallationID: delivery.InstallationID,
		ChannelType: delivery.ChannelType, ChannelChatID: delivery.ChannelChatID,
		ChatType:      delivery.ChatType,
		LastMessageID: delivery.ChannelMessageID, LastThreadID: delivery.ChannelThreadID,
		RouteRevision: delivery.RouteRevision, Config: delivery.Config,
	}
}

// taskFailedPrefix marks a failure notice apart from a reply in the chat, the
// way DingTalk's and Lark's do.
const taskFailedPrefix = "⚠️ "

// taskFailedContent is the platform's own redacted reason for a failed run —
// the same text the web transcript shows — and nothing while an auto-retry is
// pending: the retry attempt reports its own outcome, and announcing a failure
// the next attempt may undo would be noise. Empty means the failure arrived
// without a reason, and the copy pack's generic line stands in for it.
//
// The reader is the typing indicator, which owns every ending this adapter
// announces (see Register above for why the subscription is not here).
func taskFailedContent(payload any) string {
	p, ok := payload.(map[string]any)
	if !ok {
		return ""
	}
	if pending, _ := p["retry_pending"].(bool); pending {
		return ""
	}
	msg, _ := p["error"].(string)
	if strings.TrimSpace(msg) == "" {
		return ""
	}
	return taskFailedPrefix + msg
}

// rounds builds the matcher that turns a task id on an event into the round it
// belongs to — the same one the typing indicator's endings go through.
func (o *Outbound) rounds() roundTaker {
	return roundTaker{streams: o.streams, tasks: o.tasks, log: o.logger}
}

// chatDoneTaskID recovers the task id an EventChatDone belongs to, as the row
// key the origin gate needs.
//
// It reads through taskIDFromEvent rather than repeating the extraction,
// because the gate and the bubble take have to be talking about the same run:
// two rules that disagree would let the gate clear task A while the take
// consumes the round bound to task B, which is the ordering bug with an extra
// step in it. taskIDFromEvent is where that rule lives — the envelope's TaskID
// first, then the payload, since service.broadcastChatDone sets
// ChatDonePayload.TaskID and leaves the envelope's empty.
func chatDoneTaskID(e events.Event) (pgtype.UUID, bool) {
	id, err := util.ParseUUID(taskIDFromEvent(e))
	return id, err == nil && id.Valid
}

// finishStream writes the answer into the bubble and seals it, through the
// store's seal — the one place the closing frame's retry policy lives. A
// failure here is not fatal to the reply — it means the caller falls back to a
// new message — so it is logged with the one detail that explains it: whether
// the stream is beyond saving (past its window, bad req_id) or the socket
// simply blinked.
//
// Both endings are counted inside sendersRegistry.recordEnding, which every
// bubble closer goes through — this one and the typing indicator's. Counted at
// all because from outside the two are indistinguishable: the user gets the
// answer either way, and nobody reports "the bubble I was watching turned into
// a separate message". A bubble that has stopped working at all — a WeCom-side
// change to the stream frame, a req_id convention that drifted — shows up as
// stream_fell_back climbing to meet stream_finished, and nowhere else.
//
// senders and streams are non-nil here: a turn has a bubble only through them.
func (o *Outbound) finishStream(ctx context.Context, h streamHandle, text string) error {
	err := o.streams.seal(guardReply(ctx, o.q, h.InstallationID), o.senders, h, text)
	if err == nil {
		return nil
	}
	if errors.Is(err, errInstallationGone) {
		// Not a failed seal: nobody may write here any more. The caller's
		// fallback reaches the same verdict on its own.
		o.logger.InfoContext(ctx, "wecom outbound: bubble left open, installation revoked",
			"installation_id", uuidStringPub(h.InstallationID))
		return err
	}
	o.logger.WarnContext(ctx, "wecom outbound: in-place reply failed, sending a new message instead",
		"installation_id", uuidStringPub(h.InstallationID),
		"stream_unusable", streamUnusable(err), "error", err)
	return err
}

// splitForBubble divides an answer into the part one stream frame holds and
// the part that has to follow it as messages.
//
// It is splitForWire, so a bubble and a plain message break an answer at the
// same places and number the pieces the same way. Think tags are defused
// first: defusing inserts bytes, so splitting first could hand the frame a head
// that fits and is then pushed back over the cap (defusing is idempotent, so
// the frame's own pass changes nothing).
func splitForBubble(text string) (head string, rest []string) {
	pieces := splitForWire(defuseThinkTags(text))
	if len(pieces) <= 1 {
		return text, nil
	}
	return pieces[0], pieces[1:]
}

// sendRest delivers the pieces of an answer that did not fit in its sealed
// bubble, as messages directly underneath it, in order.
//
// All of them go out under one hold of the chat's lock (sendPiecesCtx), the
// way sendTextCtx sends a split answer: taken piece by piece, a second long
// answer, an inbox card or a file pushed to the same chat can land between
// them, and the reader can no longer tell whose (2/3) is whose.
//
// They are reply frames like any other, so each one re-reads the installation
// first (guardReply): a revocation that lands while they wait for the lock
// stops them.
//
// It runs when the seal is on screen and also when its outcome is unknown. The
// rest has never been sent, so sending it cannot print anything twice; if the
// head did land, the reader gets the whole answer, and if it did not, (2/n)
// onwards at least shows that the start is missing. Holding it back would leave
// a bubble that ends at (1/n) with nothing after it.
//
// The pieces get the budget the bubble cannot spend (fallbackBudget): a seal
// whose verdict never came back has usually used the turn's deadline up, and
// the rest is still the answer.
//
// A piece that fails cannot un-send anything before it; it stops the rest,
// because what follows only reads after it. The reply is counted by what the
// seal says, which is how sendTextCtx's own split reports a later piece
// failing (errPartiallySent), so a long answer is counted one way with or
// without a bubble.
func (o *Outbound) sendRest(ctx context.Context, h streamHandle, rest []string) {
	if len(rest) == 0 {
		return
	}
	ctx, cancel := fallbackBudget(ctx)
	defer cancel()
	if err := o.senders.sendPiecesCtx(guardReply(ctx, o.q, h.InstallationID), h.InstallationID, h.ChatID, h.ChatType, rest); err != nil {
		o.logger.WarnContext(ctx, "wecom outbound: only part of a long answer reached the chat",
			"installation_id", uuidStringPub(h.InstallationID),
			"pieces", len(rest)+1, "error", err)
	}
}

// chatDoneContent extracts the reply text from an EventChatDone payload
// (the typed payload, or its map form after a serialization round trip).
func chatDoneContent(payload any) string {
	switch p := payload.(type) {
	case protocol.ChatDonePayload:
		return p.Content
	case map[string]any:
		if s, ok := p["content"].(string); ok {
			return s
		}
	}
	return ""
}

// handleInboxNew is the inbox:new subscriber that delivers a member
// notification via the smart bot. When the recipient member has a WeCom
// binding with a live connection, the notification is pushed to the aibot.
// On any miss — non-member recipient, no wecom binding, no live sender,
// send failure — the handler is a no-op and the member simply receives the
// notification through the in-app inbox as usual.
func (o *Outbound) handleInboxNew(e events.Event) {
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	item, ok := payload["item"].(map[string]any)
	if !ok {
		return
	}
	// Only member recipients — agents receive nothing via chat channels.
	if rt, _ := item["recipient_type"].(string); rt != "member" {
		return
	}
	recipientIDStr, _ := item["recipient_id"].(string)
	workspaceIDStr, _ := item["workspace_id"].(string)
	if recipientIDStr == "" || workspaceIDStr == "" {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	o.tryDeliverInbox(ctx, item, recipientIDStr, workspaceIDStr)
}

// tryDeliverInbox is the delivery core. Returns true iff the bot pushed
// the notification.
//
// The bot is chosen by memberBindingFor, which prefers the acting agent's own
// bot. Preferring it must not make the notification LESS deliverable than the
// recipient-wide route was, so when the preferred bot provably put nothing on
// the wire — no live socket for it anywhere in the fleet, or a write that
// failed before a byte could leave — the recipient-wide binding is tried too.
// That is the route this notification took before the agent's own bot was
// preferred, and keeping it is what preserves the guarantee PR #7136 named:
// nothing a member used to receive stops arriving. An uncertain or partial send
// is deliberately NOT retried, because the card may already be in the member's
// chat and a second copy is worse than a late one.
func (o *Outbound) tryDeliverInbox(ctx context.Context, item map[string]any, recipientIDStr, workspaceIDStr string) bool {
	recipientID, err := util.ParseUUID(recipientIDStr)
	if err != nil || !recipientID.Valid {
		return false
	}
	workspaceID, err := util.ParseUUID(workspaceIDStr)
	if err != nil || !workspaceID.Valid {
		return false
	}
	binding, actingAgentBot, err := o.memberBindingFor(ctx, item, workspaceID, recipientID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			o.logger.WarnContext(ctx, "wecom outbound: lookup member binding failed",
				"error", err, "workspace_id", workspaceIDStr, "recipient_id", recipientIDStr)
		}
		return false // no binding → nothing to deliver via bot
	}
	if o.senders == nil {
		return false
	}

	// Resolve slug for the link. Best-effort — a missing slug just falls
	// back to the workspace UUID in the URL.
	// The card is a 1:1 push to a known Multica member, so their own profile
	// language decides what it says — the one surface where the reader is
	// always resolvable by construction.
	cp := copyFor(localeForUser(ctx, o.q, recipientID))

	slug := ""
	if ws, err := o.q.GetWorkspace(ctx, workspaceID); err == nil {
		slug = ws.Slug
	}
	content := buildInboxMarkdown(item, workspaceIDStr, slug, cp)
	if content == "" {
		return false
	}

	// awaitHolder is actingAgentBot and nothing else: only the agent-attributed
	// attempt has a second route behind it, so only that one may wait to hear
	// whether nobody took the frame. A member-authored notification has no
	// fallback at all, and the fallback below has nothing behind it, so both
	// keep the relay's non-blocking publish -- the wait happens on the request's
	// own goroutine, and a verdict nobody can act on is not worth holding it for.
	delivered, provenMiss := o.pushInbox(ctx, item, binding, recipientIDStr, content, actingAgentBot)
	if delivered {
		return true
	}
	// Only the preferred-and-agent-attributed bot needs a second route: a
	// recipient-wide binding answering false has nowhere else to go, and a
	// retry is owed only when the agent's bot provably delivered nothing.
	if !provenMiss || !actingAgentBot {
		return false
	}

	// The acting agent's bot could not have delivered, so fall back to the
	// binding the recipient-wide lookup names — the route this notification
	// took before the agent's own bot was preferred. A miss here is reported the
	// way the old path reported it: no bot push, and the in-app inbox still
	// carries the notification.
	fallback, err := o.q.FindChannelBindingForMember(ctx, db.FindChannelBindingForMemberParams{
		WorkspaceID:   workspaceID,
		MulticaUserID: recipientID,
		ChannelType:   channelTypeWecom,
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			o.logger.WarnContext(ctx, "wecom outbound: fallback member binding lookup failed",
				"error", err, "workspace_id", workspaceIDStr, "recipient_id", recipientIDStr)
		}
		return false
	}
	if fallback.InstallationID == binding.InstallationID {
		// The recipient-wide answer names the same bot; sending again would only
		// repeat the miss, not route around it.
		return false
	}
	o.logger.DebugContext(ctx, "wecom outbound: inbox push falls back to the recipient-wide bot",
		"agent_installation_id", uuidStringPub(binding.InstallationID),
		"installation_id", uuidStringPub(fallback.InstallationID))
	delivered, _ = o.pushInbox(ctx, item, fallback, recipientIDStr, content, false)
	return delivered
}

// pushInbox attempts one delivery of an already-rendered inbox card through one
// binding. provenMiss is true only when the attempt PROVES the card did not
// reach WeCom at all — no live socket for the binding anywhere in the fleet, or
// a send that failed before a byte could leave — which is the one case another
// binding may be tried. A partial or uncertain send answers false, because the
// card may already be in the member's chat and a retry would duplicate it.
// awaitHolder asks the relay to report relayNoHolder, which costs the
// acceptance window and is only worth paying where the caller has a second
// route to try (see tryDeliverInbox). Everything else about the attempt is the
// same either way.
func (o *Outbound) pushInbox(ctx context.Context, item map[string]any, binding db.ChannelUserBinding, recipientIDStr, content string, awaitHolder bool) (delivered, provenMiss bool) {
	sender := o.senders.get(binding.InstallationID)
	if sender == nil {
		// No socket here. Same shape as the reply path: hand it to the replica
		// that holds one. An inbox push is as user-visible as an answer, and
		// leaving it local was the reason the single-replica constraint had to
		// stay even with replies routed.
		frame := relayFrame{
			Kind:           relayKindInbox,
			InstallationID: util.UUIDToString(binding.InstallationID),
			ChatID:         binding.ChannelUserID,
			ChatType:       chatTypeSingleInt,
			Content:        content,
		}
		eventID := relayInboxEventID(itemIDOf(item), recipientIDStr, util.UUIDToString(binding.InstallationID))
		var verdict relayPublish
		if awaitHolder {
			verdict = o.routeFrameAwaiting(ctx, frame, eventID)
		} else {
			verdict = o.routeFrame(frame, eventID)
		}
		switch verdict {
		case relayAccepted:
			o.logger.DebugContext(ctx, "wecom outbound: routed an inbox push to the replica holding the socket",
				"installation_id", uuidStringPub(binding.InstallationID))
			return true, false
		case relayUncertain:
			// The bus call failed, or the claim store could not answer. A
			// frame that may have been accepted and may already be on its way
			// to the member's chat must NOT be re-routed: a duplicate card is
			// worse than a late one.
			o.logger.WarnContext(ctx, "wecom outbound: inbox push routed but its acceptance is unknown; not re-routing",
				"installation_id", uuidStringPub(binding.InstallationID),
				"recipient_id", recipientIDStr)
			return false, false
		case relayNotWired, relayNoHolder:
			// Proven not delivered; the shared warn and the proven-miss
			// return below carry it out.
		}
		// relayNotWired (no relay attached) and relayNoHolder (the frame was
		// published, but across the acceptance window no replica took the
		// delivery claim, so nobody holds this bot's socket) both prove the
		// push did not reach WeCom; the caller may offer it to the
		// recipient-wide binding.
		// Logged, not counted on the reply counters. Their documented unit is
		// AGENT REPLIES, and an inbox notification recorded there would show up
		// as a reply this adapter owed somebody and failed to deliver — the
		// same unit error the relayed-inbox path in deliverRelayed already
		// avoids, and the reason the delivered/dropped ratio can be read as an
		// outcome at all. The member still receives this in the in-app inbox,
		// which is what makes a missed bot push a degradation rather than a
		// loss.
		o.logger.WarnContext(ctx, "wecom outbound: inbox push not delivered and not routable",
			"installation_id", uuidStringPub(binding.InstallationID),
			"recipient_id", recipientIDStr)
		// No replica holds a socket for this bot, so the push provably did not
		// reach WeCom and the caller may offer it to the recipient-wide binding.
		return false, true
	}
	if err := sender.sendTextCtx(guardReply(ctx, o.q, binding.InstallationID), binding.ChannelUserID, chatTypeSingleInt, content); err != nil {
		o.logger.WarnContext(ctx, "wecom outbound: inbox push failed",
			"error", err, "installation_id", uuidStringPub(binding.InstallationID),
			"recipient_id", recipientIDStr)
		// Only a failure that proves nothing left the process may be tried on
		// another bot; anything past the write may already be in the chat.
		return false, provablyNotSent(err)
	}
	o.logger.DebugContext(ctx, "wecom outbound: inbox delivered via bot",
		"installation_id", uuidStringPub(binding.InstallationID),
		"recipient_id", recipientIDStr,
		"inbox_type", item["type"])
	return true, false
}

// memberBindingFor resolves which of the recipient's WeCom bots carries this
// notification, and reports whether that bot is the acting agent's own.
//
// The recipient-wide lookup is deliberately no longer the only answer.
// FindChannelBindingForMember keys on the RECIPIENT and on nothing else, so in
// a multi-bot org — one bot per agent, one person bound to several of them —
// the member reads every agent's activity through whichever bot they bound
// most recently, and the bot↔agent mapping they set up disappears.
// When the notification names an AGENT as its actor, the bot that agent owns
// is the one the recipient talks to about that agent's work, so the agent's
// bot is tried first, through the recipient's binding ON it.
//
// The recipient-wide lookup answers when the agent's bot has no binding for
// this member (and always for a member-authored notification, which names no
// agent). tryDeliverInbox additionally re-tries the recipient-wide binding when
// the agent's bot provably delivered nothing, so preferring the agent's bot
// narrows WHERE a push is carried rather than WHETHER it is carried.
func (o *Outbound) memberBindingFor(ctx context.Context, item map[string]any, workspaceID, recipientID pgtype.UUID) (db.ChannelUserBinding, bool, error) {
	if agentID, ok := inboxActorAgent(item); ok {
		binding, err := o.q.FindChannelBindingForMemberOnAgentInstallation(ctx, db.FindChannelBindingForMemberOnAgentInstallationParams{
			WorkspaceID:   workspaceID,
			MulticaUserID: recipientID,
			ChannelType:   channelTypeWecom,
			AgentID:       agentID,
		})
		switch {
		case err == nil:
			o.logger.DebugContext(ctx, "wecom outbound: inbox push follows the acting agent's bot",
				"agent_id", uuidStringPub(agentID),
				"installation_id", uuidStringPub(binding.InstallationID))
			return binding, true, nil
		case !errors.Is(err, pgx.ErrNoRows):
			// A read failure must not silence a notification the fallback can
			// still deliver: the fallback's own error is the one the caller
			// reports and counts, and it is the same query the old path made.
			o.logger.WarnContext(ctx, "wecom outbound: agent-bot binding lookup failed",
				"error", err, "agent_id", uuidStringPub(agentID))
		}
	} else if binding, ok := o.defaultChannelBinding(ctx, workspaceID, recipientID); ok {
		// A workspace default is used only for notifications without an
		// acting agent. Agent-attributed notifications stay on the agent's bot.
		return binding, false, nil
	}
	binding, err := o.q.FindChannelBindingForMember(ctx, db.FindChannelBindingForMemberParams{
		WorkspaceID:   workspaceID,
		MulticaUserID: recipientID,
		ChannelType:   channelTypeWecom,
	})
	return binding, false, err
}

// defaultChannelBinding resolves the workspace's selected WeCom installation
// and checks whether this member has linked that bot. A missing setting,
// stale installation, or missing member binding deliberately falls through to
// FindChannelBindingForMember, which preserves the most-recently-bound route.
func (o *Outbound) defaultChannelBinding(ctx context.Context, workspaceID, recipientID pgtype.UUID) (db.ChannelUserBinding, bool) {
	workspace, err := o.q.GetWorkspace(ctx, workspaceID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			o.logger.WarnContext(ctx, "wecom outbound: default bot workspace lookup failed",
				"error", err, "workspace_id", uuidStringPub(workspaceID))
		}
		return db.ChannelUserBinding{}, false
	}
	installationID, ok := defaultChannelInstallationID(workspace.Settings, channelTypeWecom)
	if !ok {
		return db.ChannelUserBinding{}, false
	}
	installation, err := o.q.GetChannelInstallation(ctx, db.GetChannelInstallationParams{
		ID:          installationID,
		ChannelType: channelTypeWecom,
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			o.logger.WarnContext(ctx, "wecom outbound: default bot installation lookup failed",
				"error", err, "workspace_id", uuidStringPub(workspaceID),
				"installation_id", uuidStringPub(installationID))
		}
		return db.ChannelUserBinding{}, false
	}
	if installation.Status != string(InstallationActive) || installation.WorkspaceID != workspaceID {
		return db.ChannelUserBinding{}, false
	}
	binding, err := o.q.FindChannelBindingForMemberOnAgentInstallation(ctx, db.FindChannelBindingForMemberOnAgentInstallationParams{
		WorkspaceID:   workspaceID,
		MulticaUserID: recipientID,
		ChannelType:   channelTypeWecom,
		AgentID:       installation.AgentID,
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			o.logger.WarnContext(ctx, "wecom outbound: default bot member binding lookup failed",
				"error", err, "workspace_id", uuidStringPub(workspaceID),
				"installation_id", uuidStringPub(installationID))
		}
		return db.ChannelUserBinding{}, false
	}
	return binding, true
}

func defaultChannelInstallationID(settings []byte, channelType string) (pgtype.UUID, bool) {
	var stored map[string]json.RawMessage
	if len(settings) == 0 || json.Unmarshal(settings, &stored) != nil {
		return pgtype.UUID{}, false
	}
	var installations map[string]string
	if json.Unmarshal(stored[defaultChannelInstallationIDsSetting], &installations) != nil {
		return pgtype.UUID{}, false
	}
	raw := strings.TrimSpace(installations[channelType])
	if raw == "" {
		return pgtype.UUID{}, false
	}
	id, err := util.ParseUUID(raw)
	if err != nil || !id.Valid {
		return pgtype.UUID{}, false
	}
	return id, true
}

// inboxActorAgent reads the agent an inbox notification names as its actor,
// when it names one. The payload is the map inbox.Deliver builds, whose
// actor fields are pointers (util.TextToPtr / util.UUIDToPtr) and nil for a
// notification a member authored. Both spellings are accepted, the same
// defensive shape itemIDOf uses, so a payload that was re-encoded on its way
// here reads like a native one.
func inboxActorAgent(item map[string]any) (pgtype.UUID, bool) {
	if inboxStringField(item["actor_type"]) != "agent" {
		return pgtype.UUID{}, false
	}
	id := inboxStringField(item["actor_id"])
	if id == "" {
		return pgtype.UUID{}, false
	}
	agentID, err := util.ParseUUID(id)
	if err != nil || !agentID.Valid {
		return pgtype.UUID{}, false
	}
	return agentID, true
}

// inboxStringField reads one payload string that may arrive plain or behind a
// pointer — which is how the two publishers of an inbox item spell the actor
// fields. Anything else, including a nil pointer, reads as absent.
func inboxStringField(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case *string:
		if s != nil {
			return *s
		}
	case pgtype.Text:
		if s.Valid {
			return s.String
		}
	}
	return ""
}

// uuidStringPub renders a pgtype.UUID for a log line without depending on
// engine.uuidString (a different package).
func uuidStringPub(u pgtype.UUID) string {
	return util.UUIDToString(u)
}

// installationCheck is what one permission read established. Three outcomes,
// because collapsing them is how the first version of this gate lost answers:
// a lookup that failed and a row that says revoked are the same refusal for THIS
// attempt and opposite facts about every later one.
type installationCheck int

const (
	// installationOK — active. Write.
	installationOK installationCheck = iota
	// installationGone — revoked, or the row is not there. Final: nobody may
	// write to it again, and an answer held for it is not owed to anyone.
	installationGone
	// installationUnreadable — the read itself failed. Nothing is established.
	// Refuse this attempt either way; what differs is what the caller owes
	// afterwards. An answer must NOT be reported finished — it is still the only
	// copy and still this subscriber's to deliver. An attachment has nowhere to
	// report to and nothing to lose by waiting: the file stays in object storage
	// and the user can ask again, so the delivery simply stops.
	installationUnreadable
)

// String names the outcomes for the log, so a line saying a delivery stopped
// also says whether anything is coming back — gone is final, unreadable is this
// read and no more. Same reason deliveryState carries one (outbound_media.go).
func (c installationCheck) String() string {
	switch c {
	case installationOK:
		return "ok"
	case installationGone:
		return "gone"
	case installationUnreadable:
		return "unreadable"
	default:
		return "invalid"
	}
}

// mayStillWrite reads the installation's permission for one attempt.
//
// The three-way split follows the convention the rest of this file already
// keeps: pgx.ErrNoRows is a fact, every other error is a failed question. The
// gate that preceded this returned a bool and answered "no" to both, so a
// database blip on one attempt confirmed a one-shot chat:done as handled and
// threw the answer away.
func (o *Outbound) mayStillWrite(ctx context.Context, id pgtype.UUID) installationCheck {
	return readInstallationCheck(ctx, o.q, id)
}

// installationReader is the one read a permission check makes. Both the
// outbound subscriber's queries and the typing manager's delivery lookup carry
// it, which is what lets the two ask the same question of the same row.
type installationReader interface {
	GetChannelInstallation(ctx context.Context, arg db.GetChannelInstallationParams) (db.ChannelInstallation, error)
}

// readInstallationCheck is mayStillWrite for a caller that is not the outbound
// subscriber.
func readInstallationCheck(ctx context.Context, q installationReader, id pgtype.UUID) installationCheck {
	if !id.Valid {
		return installationGone
	}
	inst, err := q.GetChannelInstallation(ctx, db.GetChannelInstallationParams{
		ID:          id,
		ChannelType: channelTypeWecom,
	})
	switch {
	case err == nil:
	case errors.Is(err, pgx.ErrNoRows):
		return installationGone
	default:
		return installationUnreadable
	}
	if inst.Status != string(InstallationActive) {
		return installationGone
	}
	return installationOK
}

// errInstallationGone marks a reply frame refused at the socket because its
// installation was revoked, or its row is gone, after the reply was addressed.
// What it settles is the obligation: there is no longer an installation to
// deliver through, so the reply is not owed to anyone — skipInstallationInactive,
// the same outcome taskAddress reaches when the revocation came first.
var errInstallationGone = errors.New("wecom: installation revoked")

// replyWriteGuard is the permission check for the frames of a reply: the
// message, each piece of a long one, and the closing frame of its bubble. It
// is installed in the context (withWriteGuard) and run by the ws layer with
// the writer in hand, for the same reason attachmentWriteGuard is: the address
// was read once, before the chat's turn and the writer's, and a revocation in
// between is otherwise written straight through.
//
// Unlike attachmentWriteGuard it keeps the two refusals apart, because a reply
// has an outcome to report and the two are opposite facts about it. Gone is
// errInstallationGone. Unreadable is a lookup that failed ahead of the write —
// the dropTransport case, and on the relay one more offer, since the answer is
// still owed and still the only copy.
func replyWriteGuard(q installationReader, id pgtype.UUID) func(context.Context) error {
	return func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, permissionReadBudget)
		defer cancel()
		switch check := readInstallationCheck(ctx, q, id); check {
		case installationOK:
			return nil
		case installationGone:
			return errInstallationGone
		default:
			return fmt.Errorf("wecom: installation could not be read (%s)", check)
		}
	}
}

// guardReply puts replyWriteGuard on ctx. A nil reader leaves ctx as it was:
// a manager built without a delivery lookup has nothing to ask, and writes as
// it did before the guard existed.
func guardReply(ctx context.Context, q installationReader, id pgtype.UUID) context.Context {
	if q == nil {
		return ctx
	}
	return withWriteGuard(ctx, replyWriteGuard(q, id))
}
