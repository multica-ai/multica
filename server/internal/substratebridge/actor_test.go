package substratebridge

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestActorResolveCreatesAndReuses pins the per-issue actor lifecycle: a
// first run creates the actor; a second run on the same issue with the same
// revision reuses it; a changed revision (new digest → new template) lands
// on a NEW actor (digest-scoped name, W3) while the superseded actor stays
// intact for its volume/snapshots — deletion is an M5 GC decision.
func TestActorResolveCreatesAndReuses(t *testing.T) {
	ate := NewFakeAte()
	am := NewActorManager(ate, "atespace-a")
	cfg := Config{ProfileID: "profile-1234", ServerURL: "https://multica.example.com", DialCredKey: testCredHex, DialCredEpoch: 1}
	compiler := NewTemplateCompiler(ate, "atespace-a", &cfg)

	ctx := context.Background()
	tplA, err := compiler.Compile(ctx, StableConfig{Model: "openai/gpt-5"})
	requireNoError(t, err, "compile A")
	tplB, err := compiler.Compile(ctx, StableConfig{Model: "anthropic/claude-4"})
	requireNoError(t, err, "compile B")

	// First run: creates the actor and its egress policy.
	res, err := am.ResolveOrReuse(ctx, "ws", "issue-1", tplA)
	requireNoError(t, err, "first resolve")
	assertEqual(t, res.Created, true, "first resolve creates")
	assertEqual(t, res.Name, actorName("ws", "issue-1", tplA.Digest), "actor name is digest-scoped per issue")

	// Egress policy must have been created with the actor.
	policyCalls := 0
	for _, c := range ate.Calls {
		if c == "UpsertActorEgressPolicy" {
			policyCalls++
		}
	}
	assertEqual(t, policyCalls, 1, "one egress policy for one actor creation")

	// Second run, same revision: reuse — the only write is the W6
	// idempotent egress-policy re-assertion (part of the actor's
	// readiness contract on every resolve); no create/delete writes.
	writeCalls := func() int {
		n := 0
		for _, c := range ate.Calls {
			switch c {
			case "CreateActor", "DeleteActor", "UpsertActorEgressPolicy", "ResumeActor", "SuspendActor":
				n++
			}
		}
		return n
	}
	before := writeCalls()
	res2, err := am.ResolveOrReuse(ctx, "ws", "issue-1", tplA)
	requireNoError(t, err, "second resolve")
	assertEqual(t, res2.Created, false, "second resolve reuses")
	assertEqual(t, writeCalls()-before, 1, "reuse only re-asserts the egress policy (W6)")
	assertEqual(t, countPolicyCalls(ate), 2, "reuse re-asserts the egress policy idempotently (W6)")

	// Same issue, different revision: a NEW actor (digest-scoped name);
	// the superseded actor is NOT deleted here (W3/M5 GC policy).
	res3, err := am.ResolveOrReuse(ctx, "ws", "issue-1", tplB)
	requireNoError(t, err, "revision-change resolve")
	assertEqual(t, res3.Created, true, "revision change creates a new actor")
	assertEqual(t, res3.Rebuilt, false, "revision change does not rebuild in place")
	if res3.Name == res.Name {
		t.Fatal("a revision change must resolve to a different actor name")
	}
	if _, err := am.ate.GetActor(ctx, &GetActorRequest{ObjectRef: ObjectRef{Atespace: "atespace-a", Name: res.Name}}); err != nil {
		t.Fatalf("superseded actor must remain intact (M5 GC): %v", err)
	}

	// A different issue under the same revision gets its own actor.
	res4, err := am.ResolveOrReuse(ctx, "ws", "issue-2", tplB)
	requireNoError(t, err, "other-issue resolve")
	assertEqual(t, res4.Created, true, "other issue gets its own actor")
	if res4.Name == res3.Name {
		t.Fatal("two issues must not share an actor")
	}
	// Recompiling the superseded revision resumes the previous actor.
	res5, err := am.ResolveOrReuse(ctx, "ws", "issue-1", tplA)
	requireNoError(t, err, "back-resolve to prior revision")
	assertEqual(t, res5.Created, false, "prior revision resumes its actor")
	assertEqual(t, res5.Name, res.Name, "prior revision name is stable")
}

// TestActorNameStable pins that actor naming is stable across bridge
// instances — the same (workspace, issue, digest) always maps to the same
// name, which is what makes per-issue reuse work across bridge restarts,
// while a digest change lands on a different name (W3).
func TestActorNameStable(t *testing.T) {
	a := actorName("ws-1", "issue-1", digest50)
	b := actorName("ws-1", "issue-1", digest50)
	assertEqual(t, b, a, "actor name determinism")

	// W5 round-2 golden: mu-<slug12>-<digest46>, within the 63-char
	// DNS-label cap (62 chars). The per-issue slug is back at 12 hex (48
	// bits) and the digest partition is 46 hex (184 bits) — see
	// actorDigestHex.
	want := "mu-" + slugID("ws-1/issue-1", 12) + "-" + digest50[:actorDigestHex]
	assertEqual(t, a, want, "actor name format golden (mu-slug12-digest46)")
	if len(a) > 63 {
		t.Fatalf("actor name exceeds the 63-char DNS-label cap: %d chars (%s)", len(a), a)
	}
	if want, total := 3+12+1+actorDigestHex, len(a); total != want {
		t.Fatalf("actor name length %d, want %d (mu-<12>-<46>)", total, want)
	}

	other := actorName("ws-1", "issue-2", digest50)
	if other == a {
		t.Fatal("different issues must not collide")
	}
	revised := actorName("ws-1", "issue-1", digest50Alt)
	if revised == a {
		t.Fatal("different revisions must not share an actor name (W3)")
	}
	prefixOk := len(a) > 3 && a[:3] == "mu-"
	if !prefixOk {
		t.Fatalf("actor name should use the mu- prefix: %s", a)
	}
}

// TestResumeTimeoutMapsToAvailability pins that a ResumeActor that hangs
// past the configured timeout surfaces as runtime_offline (the retryable
// availability class), not as a permanent agent error.
func TestResumeTimeoutMapsToAvailability(t *testing.T) {
	ate := NewFakeAte()
	ate.ResumeDelay = 200 * time.Millisecond
	am := NewActorManager(ate, "a")
	cfg := Config{ProfileID: "p", ServerURL: "https://multica.example.com", DialCredKey: testCredHex, DialCredEpoch: 1}
	compiler := NewTemplateCompiler(ate, "a", &cfg)
	ctx := context.Background()
	tpl, err := compiler.Compile(ctx, StableConfig{})
	requireNoError(t, err, "compile")
	if _, err := am.ResolveOrReuse(ctx, "ws", "issue", tpl); err != nil {
		t.Fatalf("resolve: %v", err)
	}

	_, err = am.Resume(ctx, actorName("ws", "issue", tpl.Digest), 30*time.Millisecond)
	if err == nil {
		t.Fatal("resume should have failed with a timeout")
	}
	classified := classifyRunFailure(err)
	assertEqual(t, classified.Reason, reasonRuntimeOffline, "resume timeout class")
}

// TestActorCrashedMapsToRetryable pins that a substrate-plane availability
// failure (e.g. worker lost) classifies as runtime_offline and thus rides
// Multica's retryable path.
func TestActorCrashedMapsToRetryable(t *testing.T) {
	classified := classifyRunFailure(errors.New("ate: actors:resume: upstream unavailable"))
	assertEqual(t, classified.Reason, reasonRuntimeOffline, "plane-down class")
}

// countPolicyCalls counts UpsertActorEgressPolicy calls recorded by the
// fake ate API.
func countPolicyCalls(ate *FakeAte) int {
	n := 0
	for _, c := range ate.Calls {
		if c == "UpsertActorEgressPolicy" {
			n++
		}
	}
	return n
}
