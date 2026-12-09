package substratebridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Actor management: naming, resolve-or-create with revision-mismatch
// policy, resume, suspend.
//
// Reuse policy (per-issue actor reuse): an actor is deterministic
// per (workspace, issue, revision digest) — the same issue with the same
// compiled revision always resolves to the same actor name, so a second run
// on the issue resumes the existing actor, its durable volume and its prior
// ACP session. Actors are never re-pinned to a different template revision:
// a changed digest means a changed image/config, and resuming would mutate
// a live agent's software underneath its session. A changed digest therefore
// resolves to a DIFFERENT actor (name scoped to the digest, W3): the new
// actor is created before any replacement decision, and the superseded
// actor is left intact — work products on its volume and its snapshots
// remain addressable for an operator, and recompiling the old config
// resumes it seamlessly. Deletion of superseded actors is documented as an
// M5 GC hook (policy: TTL after supersede, never during a run).

// actorName derives the per-issue actor resource name, scoped to the
// revision digest (W3). Deterministic per (workspace, issue, digest): the
// same issue + revision always yields the same name, which is what makes
// reuse resumable across bridge restarts without extra state. The slug is
// DNS-safe and the digest suffix disambiguates revisions; the digest
// truncation is 46 hex chars (184 bits — see actorDigestHex) with the
// per-issue slug kept at 12 hex chars (W5 round-2 rebalance), for 62
// chars total within the 63-char DNS-label cap.
func actorName(workspaceID, issueID, digest string) string {
	return "mu-" + slugID(workspaceID+"/"+issueID, 12) + "-" + digest[:actorDigestHex]
}

// ActorManager owns the actor lifecycle calls for claimed runs.
type ActorManager struct {
	ate      AteAPI
	atespace string
}

// NewActorManager builds an actor manager over the given AteAPI.
func NewActorManager(ate AteAPI, atespace string) *ActorManager {
	return &ActorManager{ate: ate, atespace: atespace}
}

// ResolvedActor describes the outcome of resolving the per-issue actor.
type ResolvedActor struct {
	Name string
	// Created is true when the actor was created (fresh workdir), false
	// when an existing actor was reused (resume from snapshot).
	Created bool
	// Rebuilt is true when an actor had to be replaced in place because
	// the digest-scoped name resolved to a mismatched template (digest
	// truncation collision). The normal digest-change path does not set
	// this: a new digest resolves to a new actor without touching the old
	// one (W3).
	Rebuilt bool
}

// ResolveOrReuse returns the actor for (workspaceID, issueID) pinned to
// tpl. It creates the actor on first sight (per digest) and reuses it when
// the name resolves with a matching template. Because the name is scoped
// to the digest (W3), a digest change resolves to a NEW actor whose
// creation happens before the old one is touched — the superseded actor is
// left in place entirely. A template mismatch on a digest-scoped name is
// not expected (it would mean a truncation collision); if it happens the
// mismatched actor is replaced in place as a fail-safe.
func (am *ActorManager) ResolveOrReuse(ctx context.Context, workspaceID, issueID string, tpl *CompiledTemplate) (ResolvedActor, error) {
	name := actorName(workspaceID, issueID, tpl.Digest)
	ref := ObjectRef{Atespace: am.atespace, Name: name}

	actor, err := am.ate.GetActor(ctx, &GetActorRequest{ObjectRef: ref})
	if err == nil {
		if actor.ActorTemplate.Name == tpl.TemplateName {
			// Reuse path (W6): the egress policy is part of the actor's
			// readiness contract, so it is re-asserted on every resolve —
			// not only at creation. A failure between CreateActor and the
			// policy upsert would otherwise leave an actor every retry
			// reuses but can never resume (ResumeActor fails closed per
			// proto without a policy). The upsert is idempotent.
			if err := am.ensureEgressPolicy(ctx, ref, tpl); err != nil {
				return ResolvedActor{}, err
			}
			return ResolvedActor{Name: name, Created: false}, nil
		}
		// Unexpected mismatch (digest truncation collision): names are
		// unique, so replacement in place is the only option. The create-
		// before-delete ordering (W3) governs the normal digest-change path
		// where the new actor has its own name.
		if err := am.ate.DeleteActor(ctx, &DeleteActorRequest{ObjectRef: ref}); err != nil {
			return ResolvedActor{}, fmt.Errorf("replace mismatched actor %s: %w", name, err)
		}
		if err := am.createActor(ctx, ref, tpl); err != nil {
			return ResolvedActor{}, err
		}
		return ResolvedActor{Name: name, Created: true, Rebuilt: true}, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return ResolvedActor{}, fmt.Errorf("read actor %s: %w", name, err)
	}
	if err := am.createActor(ctx, ref, tpl); err != nil {
		return ResolvedActor{}, err
	}
	return ResolvedActor{Name: name, Created: true}, nil
}

// createActor creates the actor plus its singleton egress policy.
func (am *ActorManager) createActor(ctx context.Context, ref ObjectRef, tpl *CompiledTemplate) error {
	if _, err := am.ate.CreateActor(ctx, &CreateActorRequest{
		Atespace: am.atespace,
		Wait:     &WaitOp{Wait: true},
		Actor: &Actor{
			Metadata:      ResourceMetadata{Name: ref.Name},
			ActorTemplate: ObjectRef{Atespace: am.atespace, Name: tpl.TemplateName},
		},
	}); err != nil && !errors.Is(err, ErrAlreadyExists) {
		return fmt.Errorf("create actor %s: %w", ref.Name, err)
	}
	return am.ensureEgressPolicy(ctx, ref, tpl)
}

// ensureEgressPolicy upserts the actor's singleton egress policy from the
// template's golden policy. Called on every resolve (creation, reuse, and
// mismatch rebuild) so the policy always exists before the first resume.
func (am *ActorManager) ensureEgressPolicy(ctx context.Context, ref ObjectRef, tpl *CompiledTemplate) error {
	golden := tpl.Template.GoldenEgressPolicy
	if golden == nil {
		golden = &EgressPolicyTemplate{Rules: []*EgressRule{}}
	}
	_, err := am.ate.UpsertActorEgressPolicy(ctx, &UpsertActorEgressPolicyRequest{
		Atespace: am.atespace,
		Actor:    ref,
		Egress: &EgressPolicy{
			Metadata: ResourceMetadata{Name: EgressPolicyName},
			Spec:     *golden,
		},
	})
	if err != nil {
		return fmt.Errorf("upsert egress policy for %s: %w", ref.Name, err)
	}
	return nil
}

// Resume blocks until the actor answers its wakeup probe (the platform
// guarantees ResumeActor returns only after the probe is 200) or until
// timeout elapses. A resumed response carries Resumed=true when the actor
// had a snapshot to restore; a cold boot reports false. Either way the
// actor is ready for an ACP session on return.
func (am *ActorManager) Resume(ctx context.Context, name string, timeout time.Duration) (*ResumeActorResponse, error) {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := am.ate.ResumeActor(callCtx, &ResumeActorRequest{
		ObjectRef: ObjectRef{Atespace: am.atespace, Name: name},
	})
	if errors.Is(err, errUnresumable) || errors.Is(err, errSessionExpired) {
		// The substrate plane refuses to resume: report as platform
		// availability so Multica's retry path can decide.
		return nil, fmt.Errorf("resume actor %s: %w", name, err)
	}
	return resp, err
}

// Suspend suspends the actor at the turn boundary (durability mode from
// the options, defaulting to asynchronous).
func (am *ActorManager) Suspend(ctx context.Context, name string, mode string) error {
	if mode == "" {
		mode = DurabilityAsync
	}
	return am.ate.SuspendActor(ctx, &SuspendActorRequest{
		ObjectRef: ObjectRef{Atespace: am.atespace, Name: name},
		Options:   &SuspendOptions{DurabilityMode: mode},
	})
}

// Delete removes the actor entirely (used by tests and future GC hooks;
// the idle reaper suspends, it does not delete — deletion policy is
// documented for M5).
func (am *ActorManager) Delete(ctx context.Context, name string) error {
	return am.ate.DeleteActor(ctx, &DeleteActorRequest{
		ObjectRef: ObjectRef{Atespace: am.atespace, Name: name},
	})
}

// isRetryableAteError reports whether a substrate-plane error maps to
// Multica's retryable availability class (runtime_offline). Documented
// mapping lives in failure.go.
func isRetryableAteError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	// ErrFailedPrecond is deliberately NOT retryable: the substrate plane
	// permanently rejected the operation (agent_error.substrate_create).
	return strings.Contains(msg, "unavailable") ||
		strings.Contains(msg, "deadline exceeded") ||
		strings.Contains(msg, "context deadline")
}
