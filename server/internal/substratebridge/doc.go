// Package substratebridge implements the server-side bridge for the Agent
// Substrate (ate) PoC: it registers as a cloud runtime for a substrate
// runtime profile, claims Multica tasks, and drives each claimed run through
// a Substrate actor.
//
// # Run cycle (per claimed task)
//
//  1. Claim a task from the Multica daemon API (same boundary the local
//     daemon uses) and mark it started.
//  2. Compile the run's stable agent configuration into an
//     ActorTemplate revision (see Compile).
//  3. Resolve the per-issue actor: reuse the existing actor when it was
//     created from the same template revision; a changed revision resolves
//     to a NEW digest-scoped actor while the superseded actor stays
//     intact (deletion is an M5 GC decision, never during a run).
//  4. ResumeActor, which returns once the actor's wakeup probe answers
//     HTTP 200 — the platform-side readiness barrier.
//  5. Open the ACP WebSocket session to the actor's shim (the M3 contract,
//     documented in contract.md): a multica/handshake carrying the per-run
//     items, then initialize, session/new or session/load, session/prompt.
//  6. Stream session/update notifications back to the daemon as task
//     messages, flushed incrementally while the run is in flight and
//     capped at the output limit, and report completion or failure.
//  7. Suspend the actor at the turn boundary; an idle reaper suspends
//     actors that have been idle past the configured TTL.
//
// Runs for the same issue serialize: a second claim queues on the issue
// guard instead of resuming the same actor concurrently (W1).
//
// # Configuration classes
//
// The ticket's context-carriage classes map to exactly one carrier:
//
//	stable, non-secret config (instructions, model config, agent-level
//	args/skills, bridge template shape) → ActorTemplate revision, literal env
//	per-run items (auth token, agent custom env, run env, checkout spec,
//	skills manifest, remote-MCP config, agent custom args) → WS handshake
//	(contract.md §2)
//	per-issue durable workdir           → actor durable volume (DurableDir)
//
// Per-run secrets (the daemon's MULTICA_TOKEN, an mat_ token) never appear
// in a template revision: templates are immutable and long-lived, so a
// secret baked into one would outlive its run and be readable by every
// resume of the actor. The compile stage rejects configuration that would
// leak such material (see Compile and the reserved-name checks).
//
// The agent's custom env is per-run carriage (W5): it rides the WS
// handshake run_env after the bridge-owned MULTICA_* vars, is validated
// by validateRunEnv (reserved names are rejected case-insensitively,
// oversize values are rejected), and never enters a StableConfig — so a
// rotated credential lands in the next run's handshake, not in a
// historical immutable template revision.
//
// The agent's custom CLI args are per-run carriage for the same reason
// (W2): they ride the handshake as the custom_args JSON array, are
// validated by validateCustomArgs against the same per-value cap, and are
// excluded from StableConfig — credential-shaped args (--api-key=…) must
// not persist in an immutable revision, and a changed arg list must not
// force a new revision (rotation lands on the next handshake, exactly
// like custom env).
//
// # Failure and cancellation
//
// Failures are classified into Multica's canonical failure reasons
// (pkg/taskfailure) so the platform's existing retry semantics apply
// unchanged (classification table in failure.go). Daemon cancellation is
// observed by polling the task status while a run is executing and is
// propagated to the shim within the 5-second budget (cancel_test.go).
//
// The bridge does not implement the shim (M3) or actor images (M4); it
// speaks the ACP-over-WebSocket contract the shim will implement, and it
// compiles actor templates against a digest-pinned image reference that
// M4 will build.
package substratebridge
