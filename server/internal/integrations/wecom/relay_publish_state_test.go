package wecom

// relay_publish_state_test.go — what one trip through the relay reports.
//
// A bool could not tell "the bus took it" from "a replica took the delivery"
// from "the publish call failed", and an inbox push needs all three. These pin
// the states that decision rests on, without a database: the bus and the claim
// store are the same doubles the reply-path tests use.

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/multica-ai/multica/server/internal/util"
)

func inboxPublishRouter(t *testing.T, relay *fanoutRelay, dedupe DedupeStore, cfg RelayConfig, handler *Outbound) *RelayOutbound {
	t.Helper()
	router := NewRelayOutbound(relay, dedupe, cfg, slog.Default())
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); router.Wait() })
	router.Start(ctx)
	router.Attach(handler)
	relay.register(router)
	return router
}

// TestRelayPublish_InboxWithNoHolderIsNoHolder: the bus took the frame, but no
// replica holds that installation's socket, so no dispatcher can take the
// delivery. The publisher must read that as a proven miss (and must FENCE the
// claim so a late dispatcher cannot deliver it after the fallback ran).
func TestRelayPublish_InboxWithNoHolderIsNoHolder(t *testing.T) {
	t.Parallel()
	relay, dedupe := &fanoutRelay{}, newSharedDedupe()
	// A handler that owns no socket at all.
	// Keep the normal acceptance budget: this tests the verdict and fence,
	// not scheduler latency on a loaded race runner.
	router := inboxPublishRouter(t, relay, dedupe,
		RelayConfig{},
		&Outbound{senders: newSendersRegistry(), logger: slog.Default()})

	instID := util.UUIDToString(mustTestUUID(t))
	eventID := relayInboxEventID("item-1", "recipient-1", instID)
	got := router.publishAwaitingHolder(context.Background(), relayFrame{
		Kind: relayKindInbox, InstallationID: instID,
		ChatID: "T_USER", ChatType: chatTypeSingleInt, Content: "card",
	}, eventID)
	if got != relayNoHolder {
		t.Fatalf("publish = %v, want relayNoHolder", got)
	}
	if v := dedupe.valueOf(dedupeKey(eventID)); v == "" || v == claimSettledValue || v == claimLostValue {
		t.Fatalf("claim value = %q, want a fencing token: a late holder must find the delivery taken", v)
	}
}

// stallFirstPollDedupe holds the FIRST ClaimState read until `until`, so the
// poll's next wait starts a known distance from the deadline instead of
// wherever eight sleeps happened to land. The poll runs on its caller's
// goroutine, so `until` needs no lock.
type stallFirstPollDedupe struct {
	*sharedDedupe
	until time.Time
}

func (d *stallFirstPollDedupe) ClaimState(ctx context.Context, key string) (claimState, error) {
	if d.sharedDedupe.claimStateCount() == 0 {
		time.Sleep(time.Until(d.until))
	}
	return d.sharedDedupe.ClaimState(ctx, key)
}

// TestRelayPublish_AcceptancePollEndsOnDeadline: a poll whose wait began near
// the deadline must be CLAMPED to what remains of the window -- the timer
// wait, no more and no less. Left at a full step, it ends up to a step
// (window/8) past the deadline: the publishing request is held that much
// longer before its caller may take the fallback route, and the wait now
// ends within a step of pollCtx's backstop (deadline + window/8 + 1ms),
// which turns the verdict into relayUncertain whenever it wins the select.
// Ended early instead, it fences the claim while a holder still has time to
// take the delivery.
//
// Virtual time makes the window exact. The stall wakes half a step short of
// the deadline; the clamped wait then ends ON it, while a full step returns
// half a step late and no wait at all returns half a step early.
func TestRelayPublish_AcceptancePollEndsOnDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const window = 400 * time.Millisecond
		step := window / 8
		dedupe := &stallFirstPollDedupe{sharedDedupe: newSharedDedupe()}
		router := inboxPublishRouter(t, &fanoutRelay{}, dedupe,
			RelayConfig{AcceptanceWindow: window},
			&Outbound{senders: newSendersRegistry(), logger: slog.Default()})
		instID := util.UUIDToString(mustTestUUID(t))
		eventID := relayInboxEventID("item-deadline", "recipient-deadline", instID)

		start := time.Now()
		dedupe.until = start.Add(window - step/2)
		got := router.publishAwaitingHolder(context.Background(), relayFrame{
			Kind: relayKindInbox, InstallationID: instID,
			ChatID: "T_USER", ChatType: chatTypeSingleInt, Content: "card",
		}, eventID)
		elapsed := time.Since(start)

		if got != relayNoHolder {
			t.Fatalf("publish = %v over %d polls, want relayNoHolder", got, dedupe.claimStateCount())
		}
		if elapsed != window {
			t.Fatalf("publish returned after %v over %d polls, want exactly the %v window: the poll must wait out what the window has left, and no longer", elapsed, dedupe.claimStateCount(), window)
		}
		if v := dedupe.valueOf(dedupeKey(eventID)); v == "" || v == claimSettledValue || v == claimLostValue {
			t.Fatalf("claim value = %q, want a fencing token: a late holder must find the delivery taken", v)
		}
	})
}

// TestRelayPublish_InboxWithAHolderIsAccepted: one replica owns the socket and
// takes the claim, so the publisher may stop there.
func TestRelayPublish_InboxWithAHolderIsAccepted(t *testing.T) {
	t.Parallel()
	relay, dedupe := &fanoutRelay{}, newSharedDedupe()
	instID := mustTestUUID(t)
	reg := newSendersRegistry()
	conn := &recordingConn{}
	reg.set(instID, conn.autoAck(newWSSender(conn, nil)))
	router := inboxPublishRouter(t, relay, dedupe,
		RelayConfig{AcceptanceWindow: 500 * time.Millisecond},
		NewOutbound(nil, reg, nil, slog.Default()))

	eventID := relayInboxEventID("item-2", "recipient-1", util.UUIDToString(instID))
	got := router.publishAwaitingHolder(context.Background(), relayFrame{
		Kind: relayKindInbox, InstallationID: util.UUIDToString(instID),
		ChatID: "T_USER", ChatType: chatTypeSingleInt, Content: "card",
	}, eventID)
	if got != relayAccepted {
		t.Fatalf("publish = %v, want relayAccepted", got)
	}
}

// TestRelayPublish_FailedPublishIsUncertain: a publish call that errors is not
// proof the frame was refused. Nothing may be concluded from it.
func TestRelayPublish_FailedPublishIsUncertain(t *testing.T) {
	t.Parallel()
	relay, dedupe := &fanoutRelay{}, newSharedDedupe()
	// No deliverer, so the fan-out itself is empty and only the error is left.
	router := NewRelayOutbound(relay, dedupe, RelayConfig{}, slog.Default())

	instID := util.UUIDToString(mustTestUUID(t))
	eventID := relayInboxEventID("item-3", "recipient-1", instID)
	relay.failAfterFanout = true
	got := router.publishAwaitingHolder(context.Background(), relayFrame{
		Kind: relayKindInbox, InstallationID: instID,
		ChatID: "T_USER", ChatType: chatTypeSingleInt, Content: "card",
	}, eventID)
	if got != relayUncertain {
		t.Fatalf("publish = %v, want relayUncertain", got)
	}
}

// TestRelayPublish_UnreadableClaimStoreIsUncertain: without an answer from the
// claim store the publisher cannot tell a holder from a miss, and a duplicate
// card is worse than a late one, so it must not fall back.
func TestRelayPublish_UnreadableClaimStoreIsUncertain(t *testing.T) {
	t.Parallel()
	relay, dedupe := &fanoutRelay{}, newSharedDedupe()
	dedupe.fail = true
	router := inboxPublishRouter(t, relay, dedupe,
		RelayConfig{AcceptanceWindow: 40 * time.Millisecond},
		&Outbound{senders: newSendersRegistry(), logger: slog.Default()})

	instID := util.UUIDToString(mustTestUUID(t))
	eventID := relayInboxEventID("item-4", "recipient-1", instID)
	got := router.publishAwaitingHolder(context.Background(), relayFrame{
		Kind: relayKindInbox, InstallationID: instID,
		ChatID: "T_USER", ChatType: chatTypeSingleInt, Content: "card",
	}, eventID)
	if got != relayUncertain {
		t.Fatalf("publish = %v, want relayUncertain", got)
	}
}

// TestRelayPublish_ReplyKeepsTheBoolSemantics: the reply and seal paths ask
// only "did the bus take it", and a frame that may have been accepted must not
// be re-sent, so a failed publish still reads as not routed.
func TestRelayPublish_ReplyKeepsTheBoolSemantics(t *testing.T) {
	t.Parallel()
	if got := (relayPublish(relayAccepted)).routed(); !got {
		t.Errorf("relayAccepted.routed() = false, want true")
	}
	for _, p := range []relayPublish{relayNotWired, relayNoHolder, relayUncertain} {
		if p.routed() {
			t.Errorf("relayPublish(%d).routed() = true, want false", p)
		}
	}
}

// TestRelayPublish_FenceHoldsAgainstThePublishingReplica is the review's
// remaining blocker: the fence must be unclaimable by EVERY delivery worker,
// the one on the publishing replica included. That replica is the ordinary
// reconnect case -- the acting agent's bot is down, the push falls back to the
// recipient-wide bot, the socket then comes back here, and the frame the
// fallback replaced is offered again. A fence planted under tokenFor would be
// reclaimable by that very dispatcher (Claim answers "won" on a token match)
// and the member would get a second card.
func TestRelayPublish_FenceHoldsAgainstThePublishingReplica(t *testing.T) {
	t.Parallel()
	relay, dedupe := &fanoutRelay{}, newSharedDedupe()
	reg := newSendersRegistry()
	// Keep the normal acceptance budget, as the no-holder test above does: a
	// 40ms window leaves the poll 6ms of slack before its backstop context
	// fires, and a loaded race runner then reports relayUncertain instead.
	router := inboxPublishRouter(t, relay, dedupe,
		RelayConfig{},
		NewOutbound(nil, reg, nil, slog.Default()))

	instID := mustTestUUID(t)
	inst := util.UUIDToString(instID)
	frame := relayFrame{
		Kind: relayKindInbox, InstallationID: inst,
		ChatID: "T_USER", ChatType: chatTypeSingleInt, Content: "card",
	}
	eventID := relayInboxEventID("item-6", "recipient-1", inst)

	// The bot is offline here, so nobody claims and the publisher fences the
	// key -- the miss the fallback is owed for.
	if got := router.publishAwaitingHolder(context.Background(), frame, eventID); got != relayNoHolder {
		t.Fatalf("publish = %v, want relayNoHolder", got)
	}
	body, err := json.Marshal(frame)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}

	// The socket comes back ON THE PUBLISHING REPLICA and the same frame is
	// offered again. The dispatcher retries it while it cannot take the claim,
	// so give it room to try before asserting it delivered nothing.
	conn := &recordingConn{}
	reg.set(instID, conn.autoAck(newWSSender(conn, nil)))
	router.DeliverWecomOutbound(inst, body, eventID)
	time.Sleep(120 * time.Millisecond)
	if n := conn.frameCount(); n != 0 {
		t.Fatalf("the publishing replica delivered %d cards through the fence it planted", n)
	}

	// A DIFFERENT replica is blocked too, which it always was: the fenced value
	// is not that replica's token either. Kept so the property is asserted as
	// "every worker", not only the ones this change moved.
	otherReg := newSendersRegistry()
	otherConn := &recordingConn{}
	otherReg.set(instID, otherConn.autoAck(newWSSender(otherConn, nil)))
	other := NewRelayOutbound(relay, dedupe, RelayConfig{AcceptanceWindow: 40 * time.Millisecond}, slog.Default())
	octx, ocancel := context.WithCancel(context.Background())
	t.Cleanup(func() { ocancel(); other.Wait() })
	other.Start(octx)
	other.Attach(NewOutbound(nil, otherReg, nil, slog.Default()))
	other.DeliverWecomOutbound(inst, body, eventID)
	time.Sleep(60 * time.Millisecond)
	if n := otherConn.frameCount(); n != 0 {
		t.Fatalf("another replica delivered %d cards through the fence", n)
	}
}

// TestRelayPublish_PlainPublishNeverWaits pins the split between the two entry
// points: an inbox frame handed to publish answers as soon as the bus took it,
// even with a 2s window configured and no holder anywhere. Every caller that
// cannot act on a no-holder answer -- reply and seal frames, a member-authored
// push, the fallback attempt -- goes through here, and none of them may hold
// the request's goroutine for a verdict it will discard.
func TestRelayPublish_PlainPublishNeverWaits(t *testing.T) {
	t.Parallel()
	relay, dedupe := &fanoutRelay{}, newSharedDedupe()
	router := inboxPublishRouter(t, relay, dedupe,
		RelayConfig{AcceptanceWindow: 2 * time.Second},
		&Outbound{senders: newSendersRegistry(), logger: slog.Default()})

	instID := util.UUIDToString(mustTestUUID(t))
	start := time.Now()
	got := router.publish(relayFrame{
		Kind: relayKindInbox, InstallationID: instID,
		ChatID: "T_USER", ChatType: chatTypeSingleInt, Content: "card",
	}, relayInboxEventID("item-7", "recipient-1", instID))
	elapsed := time.Since(start)

	if got != relayAccepted {
		t.Fatalf("publish = %v, want relayAccepted", got)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("publish waited %v; the non-awaiting path must not spend the acceptance window", elapsed)
	}
	if n := dedupe.claimStateCount(); n != 0 {
		t.Fatalf("publish polled the claim %d times; the non-awaiting path must not poll at all", n)
	}
}
