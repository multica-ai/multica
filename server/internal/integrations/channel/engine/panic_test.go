package engine

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

// Without the recovery in each of these paths the test binary itself exits, so
// reaching the assertions is most of the proof.

func TestSupervisorReconnectsAfterConnectPanics(t *testing.T) {
	q := newFakeStore()
	q.installations = []Installation{activeInst(uuidFromString(t, "11111111-1111-1111-1111-111111111111"), "fp1")}
	fc := &fakeChannel{typ: channel.TypeFeishu, script: []func(context.Context) error{
		func(context.Context) error { panic("broken connection") },
	}}
	var builds int32
	sup := NewSupervisor(q, q, fakeRegistry(fc, &builds, nil), nil, fastConfig())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sup.Run(ctx)

	if !waitFor(3*time.Second, func() bool { return fc.Connects() >= 2 }) {
		t.Fatalf("connects = %d, want a reconnect after the panic", fc.Connects())
	}
	cancel()
	sup.Wait()
}

type panicReplier struct{}

func (panicReplier) Reply(context.Context, ResolvedInstallation, channel.InboundMessage, Result) {
	panic("reply")
}

type panicTyping struct{}

func (panicTyping) OnIngested(context.Context, ResolvedInstallation, channel.InboundMessage, pgtype.UUID, pgtype.UUID) {
	panic("typing")
}
func (panicTyping) OnSettled(context.Context, pgtype.UUID, TypingSettlement) { panic("settled") }

func TestRouterDetachedWorkSurvivesPanics(t *testing.T) {
	h := newHarness(t)
	h.media.resolve = func(_ context.Context, msg channel.InboundMessage) channel.InboundMessage {
		if msg.MessageID == "om-1" {
			panic("media")
		}
		return msg
	}
	h.router.Register(channel.TypeFeishu, ResolverSet{
		Installation: h.inst, Identity: h.ident, Dedup: h.dedup, Session: h.binder,
		Audit: h.audit, Replier: panicReplier{}, Typing: panicTyping{}, Media: h.media,
		OriginType: "lark_chat",
	})

	for _, id := range []string{"om-1", "om-2"} {
		msg := p2pMessage(t)
		msg.MessageID = id
		if err := h.router.Handle(context.Background(), msg); err != nil {
			t.Fatalf("Handle %s: %v", id, err)
		}
	}
	// The second message waits behind the first in the session's media queue.
	if !waitFor(3*time.Second, func() bool { return h.tasks.promotionCalls() == 1 }) {
		t.Fatalf("promotions = %d, want the second message's media to finish", h.tasks.promotionCalls())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if !h.router.Drain(ctx) {
		t.Fatal("Drain is still waiting for a goroutine that panicked")
	}
}

func TestRouterBatchedRunTriggerSurvivesPanic(t *testing.T) {
	h := newHarness(t)
	h.media.noMedia = true
	h.reader.sessErr = context.Canceled // takes the path that settles typing
	h.router.EnableRunBatching(time.Millisecond)
	h.router.Register(channel.TypeFeishu, ResolverSet{
		Installation: h.inst, Identity: h.ident, Dedup: h.dedup, Session: h.binder,
		Audit: h.audit, Typing: panicTyping{}, Media: h.media, OriginType: "lark_chat",
	})
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatal(err)
	}
	if !waitFor(3*time.Second, func() bool { return h.router.batcher.pendingCount() == 0 }) {
		t.Fatal("the batched run trigger never fired")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if !h.router.Drain(ctx) {
		t.Fatal("Drain is still waiting for the run trigger that panicked")
	}
}
