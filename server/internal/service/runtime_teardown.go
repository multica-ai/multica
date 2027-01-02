package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// OfflineRuntimeTTLSeconds is how long an offline runtime is kept before
// retention GC deletes it, once no active agent and no non-terminal task
// remain on it. GC applies this to every runtime row, including the
// profile-backed ones that are ineligible for immediate retirement — so those
// refusal messages quote this same number to tell the user when the row they
// cannot delete will disappear on its own. Keeping one constant is what stops
// that promise from drifting away from the sweeper that has to honour it.
const OfflineRuntimeTTLSeconds = 7 * 24 * 3600.0

// OfflineRuntimeTTLDays renders OfflineRuntimeTTLSeconds for user-facing copy.
func OfflineRuntimeTTLDays() int {
	return int(OfflineRuntimeTTLSeconds / 86400)
}

var (
	// ErrRuntimeNotDrained means a runtime or one of its bound user agents
	// still owns a non-terminal task. Callers must abort the transaction rather
	// than delete the runtime under it.
	ErrRuntimeNotDrained = errors.New("runtime still has non-terminal tasks")
	// ErrRuntimeWorkspaceMismatch protects tenant isolation if legacy or
	// corrupted data binds an agent to a runtime from another workspace.
	ErrRuntimeWorkspaceMismatch = errors.New("runtime agent workspace mismatch")
	// ErrRuntimeStillReferenced refuses to delete a runtime that an agent or a
	// task still names. It stands in for agent.runtime_id's dropped ON DELETE
	// RESTRICT, and for agent_task_queue.runtime_id's dropped cascade, which no
	// delete path relied on: task history is detached or moved, never deleted
	// with a runtime.
	ErrRuntimeStillReferenced = errors.New("runtime is still referenced")
)

// RuntimeTeardownOptions controls how destructive teardown differs from
// retiring a drained instance. Both retention GC and on-demand
// profile-instance retirement require drain and keep Builder conversations.
type RuntimeTeardownOptions struct {
	CancelNonTerminalTasks bool
	// KeepBuilderConversations unbinds the carrier of every Builder
	// conversation its creator can still return to instead of deleting it with
	// the runtime's other system agents. Retirement and GC remove a machine
	// nobody chose to give up on, so they must not take a colleague's unfinished
	// agent draft with it; the creator later picks a runtime they can use.
	// Explicit deletes of a whole runtime or profile keep their existing scope.
	KeepBuilderConversations bool
	// DeferAutopilotSettlement skips settling autopilot_run /
	// autopilot_quota_period inside TeardownRuntime so callers tearing down
	// multiple runtimes in one transaction can settle all cancelled tasks in a
	// single batch right before commit without holding autopilot_quota_period
	// across subsequent runtime/task locks.
	DeferAutopilotSettlement bool
}

// RuntimeTeardownResult reports committed business-object changes so callers
// can publish events after their transaction commits.
type RuntimeTeardownResult struct {
	UnboundAgents    []db.Agent
	CancelledTasks   []db.AgentTaskQueue
	PausedAutopilots []db.Autopilot
	// KeptBuilderConversations counts Builder carriers left unbound by
	// KeepBuilderConversations.
	KeptBuilderConversations int64
	// DeletedChats is what deleting the runtime's system agents removed with
	// their conversations, for the broadcasts and stored-file cleanup that
	// follow the commit.
	DeletedChats ChatSessionDeletion
}

// LockRuntimeDependenciesNoWait is the drain gate retirement and retention GC
// share, taken right after the caller's runtime FOR UPDATE lock. The runtime
// lock fences new references, but an existing writer can already hold one of
// this runtime's agents, chat sessions or tasks and be waiting for the runtime
// (a Builder send holds its session and agent, then enqueues), so these rows
// are taken without waiting: a busy row fails the statement with
// lock_not_available (see IsLockNotAvailable) and the caller rolls back and
// retries later instead of deadlocking. It also refuses with
// ErrRuntimeNotDrained when one of this runtime's system agents still has an
// unfinished run pinned to another runtime: teardown deletes that agent with
// its runs, yet the runtime-or-user-agent drain count cannot see it.
func LockRuntimeDependenciesNoWait(ctx context.Context, qtx *db.Queries, runtimeID pgtype.UUID) error {
	if err := qtx.LockRuntimeRetirementAgents(ctx, runtimeID); err != nil {
		return err
	}
	if err := qtx.LockRuntimeRetirementSessions(ctx, runtimeID); err != nil {
		return err
	}
	pendingElsewhere, err := qtx.LockRuntimeRetirementTasks(ctx, runtimeID)
	if err != nil {
		return err
	}
	if pendingElsewhere > 0 {
		return fmt.Errorf("%w: %d system-agent task(s) pinned to another runtime", ErrRuntimeNotDrained, pendingElsewhere)
	}
	return nil
}

// IsLockNotAvailable reports a NOWAIT lock that found its row busy.
func IsLockNotAvailable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}

// ValidateRuntimeAgentWorkspaces refuses to mutate cross-workspace bindings.
// agent.runtime_id is not backed by a composite workspace foreign key, so this
// application-layer guard is required before a runtime teardown changes data.
func ValidateRuntimeAgentWorkspaces(runtime db.AgentRuntime, agents []db.Agent) error {
	for _, agent := range agents {
		if agent.WorkspaceID != runtime.WorkspaceID {
			return fmt.Errorf("%w: agent %x runtime %x", ErrRuntimeWorkspaceMismatch, agent.ID.Bytes, runtime.ID.Bytes)
		}
	}
	return nil
}

// RuntimeTeardown contains the runtime and user agents locked for deletion
// in the caller's transaction. Preparation also locks the associated chat
// sessions, through LockRuntimeTeardowns or the retirement/GC NOWAIT gate.
type RuntimeTeardown struct {
	Runtime    db.AgentRuntime
	UserAgents []db.Agent
}

func LockRuntimeTeardown(ctx context.Context, qtx *db.Queries, runtimeID pgtype.UUID) (RuntimeTeardown, error) {
	targets, err := LockRuntimeTeardowns(ctx, qtx, []pgtype.UUID{runtimeID})
	if err != nil {
		return RuntimeTeardown{}, err
	}
	return targets[0], nil
}

// LockRuntimeTeardowns prepares a batch for validation and deletion. The
// runtime IDs must be in ascending order. Keep these locks through commit.
func LockRuntimeTeardowns(ctx context.Context, qtx *db.Queries, runtimeIDs []pgtype.UUID) ([]RuntimeTeardown, error) {
	if len(runtimeIDs) == 0 {
		return nil, nil
	}
	// Serialize binding, claim delivery and other runtime writers. An enqueue
	// already holding a session or agent can still take runtime KEY SHARE and
	// finish. Upgrade only when we've locked the dependencies for the whole
	// batch, then re-read them without waiting on any references we missed.
	for _, id := range runtimeIDs {
		if _, err := qtx.LockAgentRuntimeForAccessChange(ctx, id); err != nil {
			return nil, fmt.Errorf("lock runtime for teardown: %w", err)
		}
	}
	if err := qtx.LockRuntimeTeardownChatSessions(ctx, runtimeIDs); err != nil {
		return nil, fmt.Errorf("lock runtime chat sessions: %w", err)
	}
	if err := qtx.LockRuntimeTeardownAgents(ctx, runtimeIDs); err != nil {
		return nil, fmt.Errorf("lock runtime agents: %w", err)
	}
	targets := make([]RuntimeTeardown, len(runtimeIDs))
	targetByID := make(map[pgtype.UUID]*RuntimeTeardown, len(runtimeIDs))
	for i, id := range runtimeIDs {
		runtime, err := qtx.LockAgentRuntime(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("fence runtime references: %w", err)
		}
		targets[i].Runtime = runtime
		targetByID[id] = &targets[i]
	}
	agents, err := qtx.ListLockedRuntimeTeardownAgents(ctx, runtimeIDs)
	if err != nil {
		return nil, fmt.Errorf("recheck locked runtime agents: %w", err)
	}
	if err := qtx.LockLateRuntimeTeardownChatSessions(ctx, runtimeIDs); err != nil {
		return nil, fmt.Errorf("recheck locked runtime chat sessions: %w", err)
	}
	for _, agent := range agents {
		if agent.Kind == "user" {
			target := targetByID[agent.RuntimeID]
			target.UserAgents = append(target.UserAgents, agent)
		}
	}
	return targets, nil
}

// TeardownRuntime performs the shared mutation phase used immediately before
// deleting an agent_runtime row. The target must have been locked in the
// same transaction.
//
// User agents are persistent business objects and survive unbound. System
// agents are runtime-local infrastructure and are deleted with everything keyed
// by them (deleteSystemAgents), their conversations included, unless
// KeepBuilderConversations keeps a Builder conversation by unbinding its
// carrier. Task history is detached before runtime deletion, so the runtime
// delete (DeleteAgentRuntime) finds nothing left that names the runtime.
func TeardownRuntime(ctx context.Context, qtx *db.Queries, target RuntimeTeardown, opts RuntimeTeardownOptions) (RuntimeTeardownResult, error) {
	var out RuntimeTeardownResult

	runtimeID := target.Runtime.ID
	if err := ValidateRuntimeAgentWorkspaces(target.Runtime, target.UserAgents); err != nil {
		return out, err
	}

	lockedAgentIDs := make([]pgtype.UUID, len(target.UserAgents))
	for i, agent := range target.UserAgents {
		lockedAgentIDs[i] = agent.ID
	}

	if opts.CancelNonTerminalTasks {
		cancelled, err := qtx.CancelAgentTasksByRuntimeOrAgent(ctx, db.CancelAgentTasksByRuntimeOrAgentParams{
			RuntimeIds: []pgtype.UUID{runtimeID},
			AgentIds:   lockedAgentIDs,
		})
		if err != nil {
			return out, fmt.Errorf("cancel tasks: %w", err)
		}
		// Task locks precede receipt locks, as in delivery acknowledgement.
		// Removing the runtime withdraws guidance rather than starting new work.
		if err := qtx.WithdrawChatTaskSupplementsByRuntime(ctx, runtimeID); err != nil {
			return out, err
		}
		if err := SettleTerminalTaskStateDeferredAutopilot(ctx, qtx, cancelled...); err != nil {
			return out, err
		}
		out.CancelledTasks = cancelled
	}

	undrained, err := qtx.CountUndrainedTasksByRuntimeOrAgent(ctx, db.CountUndrainedTasksByRuntimeOrAgentParams{
		RuntimeIds: []pgtype.UUID{runtimeID},
		AgentIds:   lockedAgentIDs,
	})
	if err != nil {
		return out, fmt.Errorf("count undrained tasks: %w", err)
	}
	if undrained > 0 {
		return out, fmt.Errorf("%w: %d", ErrRuntimeNotDrained, undrained)
	}

	if _, err := qtx.ClearAgentUserRuntimeConfigsByRuntime(ctx, runtimeID); err != nil {
		return out, fmt.Errorf("clear personal runtime bindings: %w", err)
	}
	if _, err := qtx.ClearUserRuntimePreferencesByRuntime(ctx, runtimeID); err != nil {
		return out, fmt.Errorf("clear user runtime preferences: %w", err)
	}
	unbound, err := qtx.UnbindUserAgentsFromRuntime(ctx, runtimeID)
	if err != nil {
		return out, fmt.Errorf("unbind agents: %w", err)
	}
	out.UnboundAgents = unbound

	unboundIDs := make([]pgtype.UUID, len(unbound))
	for i, agent := range unbound {
		unboundIDs[i] = agent.ID
	}
	paused, err := qtx.PauseAutopilotsByUnboundAgents(ctx, unboundIDs)
	if err != nil {
		return out, fmt.Errorf("pause autopilots: %w", err)
	}
	out.PausedAutopilots = paused

	if _, err := qtx.UnbindTasksFromRuntime(ctx, runtimeID); err != nil {
		return out, fmt.Errorf("unbind task history: %w", err)
	}
	remaining, err := qtx.CountTasksByRuntime(ctx, runtimeID)
	if err != nil {
		return out, fmt.Errorf("confirm task history detached: %w", err)
	}
	if remaining != 0 {
		return out, fmt.Errorf("task history still references runtime after detach: %d", remaining)
	}

	if opts.KeepBuilderConversations {
		// Preparation already locked these sessions and carriers. An unbound
		// carrier no longer matches the runtime-scoped cleanup below, so its
		// session, draft, receipts and wakeups all stay.
		kept, err := qtx.UnbindAgentBuilderCarriersWithWorkByRuntime(ctx, runtimeID)
		if err != nil {
			return out, fmt.Errorf("keep builder conversations: %w", err)
		}
		out.KeptBuilderConversations = kept
	}

	// These tables have no agent foreign keys and are keyed by the system
	// agents' runtime, so they are pruned while the agents still name it.
	if err := qtx.DeleteAgentInvocationTargetsBySystemRuntimeAgents(ctx, runtimeID); err != nil {
		return out, fmt.Errorf("clean up agent invocation targets: %w", err)
	}
	if err := qtx.DeleteChannelInstallationsBySystemRuntimeAgents(ctx, runtimeID); err != nil {
		return out, fmt.Errorf("clean up channel installations: %w", err)
	}
	if err := qtx.DeleteChatPinnedAgentsBySystemRuntimeAgents(ctx, runtimeID); err != nil {
		return out, fmt.Errorf("clean up chat pins: %w", err)
	}
	if err := qtx.DeleteAgentLabelAssignmentsBySystemRuntimeAgents(ctx, runtimeID); err != nil {
		return out, fmt.Errorf("clean up agent label assignments: %w", err)
	}
	if err := pruneRuntimeSystemAgentChatDraftRestores(ctx, qtx, runtimeID); err != nil {
		return out, fmt.Errorf("clean up chat draft restores: %w", err)
	}
	if err := deleteRuntimeSystemAgents(ctx, qtx, runtimeID, &out.DeletedChats); err != nil {
		return out, fmt.Errorf("clean up system agents: %w", err)
	}
	if !opts.DeferAutopilotSettlement && len(out.CancelledTasks) > 0 {
		if err := SettleAutopilotRunsForTerminalTasks(ctx, qtx, out.CancelledTasks...); err != nil {
			return out, err
		}
	}
	return out, nil
}

// DeleteAgentRuntime deletes a runtime row in the caller's transaction, once
// TeardownRuntime or the legacy merge has moved everything off it. The caller
// holds the runtime FOR UPDATE, which every write naming a runtime conflicts
// with: agent binds lock it first (LockAgentRuntimeForAccessChange,
// LockRuntimesForMerge) and task writes take FOR KEY SHARE on it
// (lock_task_owner_rows). So the checks below cannot go stale before commit.
func DeleteAgentRuntime(ctx context.Context, qtx *db.Queries, runtimeID pgtype.UUID) error {
	if err := PrepareAgentRuntimeDelete(ctx, qtx, runtimeID); err != nil {
		return err
	}
	return qtx.DeleteAgentRuntime(ctx, runtimeID)
}

// PrepareAgentRuntimeDelete does what the runtime's legacy foreign keys did
// when its row was deleted (MUL-11575): it refuses while an agent or a task
// still names the runtime (ErrRuntimeStillReferenced), and clears the resume
// pointer of the chat sessions that name it. Callers that delete the row
// themselves (a profile delete removes its runtimes in one statement) run it
// for each runtime first, under the same lock as DeleteAgentRuntime.
func PrepareAgentRuntimeDelete(ctx context.Context, qtx *db.Queries, runtimeID pgtype.UUID) error {
	refs, err := qtx.CountAgentRuntimeReferences(ctx, runtimeID)
	if err != nil {
		return fmt.Errorf("check runtime references: %w", err)
	}
	if refs.Agents > 0 || refs.Tasks > 0 {
		return fmt.Errorf("%w: runtime %s has %d agent(s) and %d task(s)", ErrRuntimeStillReferenced, util.UUIDToString(runtimeID), refs.Agents, refs.Tasks)
	}
	if err := qtx.DetachChatSessionsFromRuntime(ctx, runtimeID); err != nil {
		return fmt.Errorf("detach chat sessions from runtime: %w", err)
	}
	return nil
}

// pruneRuntimeSystemAgentChatDraftRestores removes rows without a database FK
// before the system agents and their chat sessions are deleted. Preparation
// already locked the sessions, before their agents.
func pruneRuntimeSystemAgentChatDraftRestores(ctx context.Context, q *db.Queries, runtimeID pgtype.UUID) error {
	if err := q.DeleteChatSubmissionReceiptsBySystemRuntimeAgents(ctx, runtimeID); err != nil {
		return err
	}
	if err := q.DeleteChatDraftRestoresBySystemRuntimeAgents(ctx, runtimeID); err != nil {
		return err
	}
	if err := q.DeleteChatWakeupsBySystemRuntimeAgents(ctx, runtimeID); err != nil {
		return err
	}
	return q.DeleteAgentBuilderDraftsBySystemRuntimeAgents(ctx, runtimeID)
}
