package engine

import (
	"context"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func openAccessGroupMessage(t *testing.T) channel.InboundMessage {
	t.Helper()
	msg := p2pMessage(t)
	msg.Source.ChatType = channel.ChatTypeGroup
	msg.AddressedToBot = true
	return msg
}

// TestRouter_OpenAccessTurnEnqueuesWithoutInitiatorApps pins the boundary the
// identity gate's flag buys: a turn a group stranger started is attributed to
// the installer, and the run it enqueues carries none of the installer's
// connected apps.
func TestRouter_OpenAccessTurnEnqueuesWithoutInitiatorApps(t *testing.T) {
	h := newHarness(t)
	h.ident.id = ResolvedIdentity{UserID: h.inst.inst.InstallerUserID, OpenAccess: true}

	if err := h.router.Handle(context.Background(), openAccessGroupMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !h.binder.lastAppend.OpenAccess {
		t.Fatal("append did not carry the open-access flag")
	}
	if !waitFor(time.Second, func() bool { return h.tasks.calls() == 1 }) {
		t.Fatalf("enqueues = %d, want 1", h.tasks.calls())
	}
	if got := h.tasks.initiatorArg(); got != h.inst.inst.InstallerUserID {
		t.Fatalf("initiator = %v, want the installer %v", got, h.inst.inst.InstallerUserID)
	}
	opts := h.tasks.optsArgs()
	if len(opts) != 1 || !opts[0].WithoutInitiatorApps {
		t.Fatalf("enqueue options = %+v, want WithoutInitiatorApps", opts)
	}
}

// TestRouter_MemberTurnKeepsInitiatorApps is the other half: an ordinary
// member's turn is unchanged.
func TestRouter_MemberTurnKeepsInitiatorApps(t *testing.T) {
	h := newHarness(t)

	if err := h.router.Handle(context.Background(), openAccessGroupMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if h.binder.lastAppend.OpenAccess {
		t.Fatal("a member's turn must not be flagged open access")
	}
	if !waitFor(time.Second, func() bool { return h.tasks.calls() == 1 }) {
		t.Fatalf("enqueues = %d, want 1", h.tasks.calls())
	}
	opts := h.tasks.optsArgs()
	if len(opts) != 1 || opts[0].WithoutInitiatorApps {
		t.Fatalf("enqueue options = %+v, want the initiator's apps kept", opts)
	}
}

// TestRouter_OpenAccessNewChatPreparesWithoutInitiatorApps covers the /new
// route rotation, whose first turn is prepared before the transaction opens.
func TestRouter_OpenAccessNewChatPreparesWithoutInitiatorApps(t *testing.T) {
	h := newHarness(t)
	h.ident.id = ResolvedIdentity{UserID: h.inst.inst.InstallerUserID, OpenAccess: true}
	msg := openAccessGroupMessage(t)
	msg.Text = "/new start here"
	msg.CommandText = "/new start here"

	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !h.binder.lastStart.OpenAccess {
		t.Fatal("started chat did not carry the open-access flag")
	}
	prepared := h.tasks.prepareOptsArgs()
	if len(prepared) != 1 || !prepared[0].WithoutInitiatorApps {
		t.Fatalf("prepare options = %+v, want WithoutInitiatorApps", prepared)
	}
}

// TestRouter_OpenAccessIssueCommandCreatesTaskWithoutCreatorApps covers the
// /issue command: the issue is created as the installer, and the agent task it
// assigns must not reach the installer's connected apps either.
func TestRouter_OpenAccessIssueCommandCreatesTaskWithoutCreatorApps(t *testing.T) {
	for _, tc := range []struct {
		name       string
		openAccess bool
	}{
		{"open access", true},
		{"member", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.ident.id = ResolvedIdentity{UserID: h.inst.inst.InstallerUserID, OpenAccess: tc.openAccess}
			h.binder.parseIssue = true
			h.issues.result = service.IssueCreateResult{
				Issue: db.Issue{ID: uuidFromString(t, "77777777-7777-7777-7777-777777777777"), Number: 42, Title: "Fix login"},
			}
			msg := openAccessGroupMessage(t)
			msg.Text = "/issue Fix login"
			msg.CommandText = "/issue Fix login"

			if err := h.router.Handle(context.Background(), msg); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if h.issues.opts.WithoutCreatorApps != tc.openAccess {
				t.Fatalf("issue options WithoutCreatorApps = %v, want %v", h.issues.opts.WithoutCreatorApps, tc.openAccess)
			}
			if h.tasks.calls() != 0 {
				t.Fatalf("chat enqueues = %d, want 0 (the issue command is terminal)", h.tasks.calls())
			}
		})
	}
}

// TestRouter_RecoveredOpenAccessGenerationStaysWithoutInitiatorApps pins the
// crash-recovery half: an older generation re-armed from its durable snapshot
// keeps the verdict it was started with, while the live generation uses the
// current sender's.
func TestRouter_RecoveredOpenAccessGenerationStaysWithoutInitiatorApps(t *testing.T) {
	h := newHarness(t)
	timers := &fakeTimerFactory{}
	h.router.batcher = newTestBatcher(timers)
	stranger := uuidFromString(t, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	h.binder.appendResult.ContextRevision = 2
	h.binder.appendResult.PendingContexts = []PendingContext{
		{Revision: 1, InitiatorUserID: stranger, OpenAccess: true},
		{Revision: 2, InitiatorUserID: h.ident.id.UserID},
	}
	msg := openAccessGroupMessage(t)
	msg.ForceFresh = true

	if err := h.router.Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	timers.fireArmed()
	if !waitFor(time.Second, func() bool { return h.tasks.calls() == 2 }) {
		t.Fatalf("generation flushes = %d, want 2", h.tasks.calls())
	}
	revisions := h.tasks.revisions()
	opts := h.tasks.optsArgs()
	if len(revisions) != 2 || len(opts) != 2 {
		t.Fatalf("revisions = %v, options = %+v, want two of each", revisions, opts)
	}
	for i, revision := range revisions {
		want := revision == 1
		if opts[i].WithoutInitiatorApps != want {
			t.Fatalf("revision %d WithoutInitiatorApps = %v, want %v", revision, opts[i].WithoutInitiatorApps, want)
		}
	}
}
