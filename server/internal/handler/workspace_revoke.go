package handler

import (
	"context"
	"log/slog"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// revokeAndRemoveMember converges all server-side state that should follow a
// member leaving a workspace: every runtime they own becomes unusable, every
// agent pinned to one of those runtimes is archived, every in-flight task on
// those runtimes is cancelled (cancelled rather than failed so the daemon's
// per-task status poller interrupts the running agent gracefully), the
// member's durable subscriptions and daemon_token rows are deleted, and
// finally the member row itself is removed.
//
// All DB writes run inside a single transaction so a partial revocation never
// leaves the workspace half-converged — e.g. a member who is "gone" but whose
// runtime row is still active. Once the transaction commits, daemon_token
// cache entries are invalidated and events are published (see
// publishRevocation) so connected clients and other workspace members observe
// the new state immediately.
//
// Note on scope: this revokes every runtime whose owner_id matches userID,
// regardless of how the daemon authenticates. Today most daemons fall back to
// PAT/JWT and `daemon_token` rows are unused in production; deleting them is
// a no-op for those daemons but takes effect once the mdt_ flow is live.
// Either way the agent-archive + task-cancel + force-offline writes are the
// actual production safety net: even if the daemon races back online with a
// still-valid PAT, it finds no agent it can run for, no queued task to claim,
// and the dispatcher (which gates on agent.archived_at IS NULL) won't hand it
// new work — and the member-row deletion in the same tx means subsequent
// requireWorkspaceMember checks will reject the daemon's PAT-authenticated
// requests with 404.
//
// archivedBy is the actor who triggered the revocation. For DeleteMember it's
// the requester (the admin doing the kick); for LeaveWorkspace it's the leaver
// themselves.
func (h *Handler) revokeAndRemoveMember(ctx context.Context, workspaceID, userID, memberID, archivedBy pgtype.UUID) (revocationResult, error) {
	return h.revokeMember(ctx, workspaceID, userID, memberID, archivedBy, nil, "", memberLimit{})
}

// revokeAndDemoteToGuest is revokeAndRemoveMember for a member who becomes a
// guest (MUL-9420): the same revocation, since a guest runs no agents, holds
// no seat and sees only its projects, but the member row stays, with the
// guest role and exactly guestProjects as its projects. fromRole is the role
// the demotion was decided on: if the member no longer has it when the
// transaction locks the row, nothing changes and errMemberRoleChanged is
// returned. guestLimit is the guest slot the new guest takes (memberLimitFor
// with the guest role); over an enforced limit nothing changes and
// errGuestLimitReached is returned.
func (h *Handler) revokeAndDemoteToGuest(ctx context.Context, workspaceID, userID, memberID, archivedBy pgtype.UUID, guestProjects []pgtype.UUID, fromRole string, guestLimit memberLimit) (revocationResult, error) {
	return h.revokeMember(ctx, workspaceID, userID, memberID, archivedBy, guestProjects, fromRole, guestLimit)
}

func (h *Handler) revokeMember(ctx context.Context, workspaceID, userID, memberID, archivedBy pgtype.UUID, guestProjects []pgtype.UUID, fromRole string, guestLimit memberLimit) (revocationResult, error) {
	var empty revocationResult
	demote := guestProjects != nil

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback(ctx)

	qtx := h.Queries.WithTx(tx)

	// A new guest takes a guest slot. The admission lock comes before every
	// other lock, as on every admission path; it is a no-op for a removal.
	if err := guestLimit.lock(ctx, qtx); err != nil {
		return empty, err
	}

	// Taken before this tx touches member or issue_subscriber. The
	// delegated auto-subscribe rule takes the same (workspace, user) lock, so
	// a run that is mid-decomposition cannot slip a new subscriber row in
	// between this tx's membership delete and its subscription cleanup below.
	// Taking it before any row lock means every holder acquires it in the
	// same order, so these paths cannot deadlock against each other (MUL-5483
	// review round 7). Only the admission lock above comes earlier, and no
	// other path holds both.
	if err := qtx.LockSubscriberWrites(ctx, db.LockSubscriberWritesParams{
		WorkspaceID: workspaceID,
		UserID:      userID,
	}); err != nil {
		return empty, err
	}

	// Removing or demoting an owner must leave another one, counted under the
	// owner row locks so a concurrent change to another owner is seen.
	if err := lockOtherOwner(ctx, qtx, workspaceID, memberID); err != nil {
		return empty, err
	}

	// A demotion re-checks the role under the row lock: a concurrent role
	// change that committed first wins, and this one is refused.
	var limitAdmission memberLimitAdmission
	if demote {
		if _, err := lockMemberRole(ctx, qtx, memberID, fromRole); err != nil {
			return empty, err
		}
		if limitAdmission, err = guestLimit.admit(ctx, qtx); err != nil {
			_ = tx.Rollback(ctx)
			if isLimitReached(err) {
				limitAdmission.record(ctx)
			}
			return empty, err
		}
	}

	if _, err := qtx.LockRuntimeShareMemberRemoval(ctx, db.LockRuntimeShareMemberRemovalParams{
		WorkspaceID: workspaceID, UserID: userID,
	}); err != nil {
		return empty, err
	}

	runtimes, err := qtx.ListAgentRuntimesByOwner(ctx, db.ListAgentRuntimesByOwnerParams{
		WorkspaceID: workspaceID,
		OwnerID:     userID,
	})
	if err != nil {
		return empty, err
	}

	result := revocationResult{Runtimes: runtimes}

	if len(runtimes) > 0 {
		runtimeIDs := make([]pgtype.UUID, len(runtimes))
		daemonIDs := make([]string, 0, len(runtimes))
		for i, rt := range runtimes {
			runtimeIDs[i] = rt.ID
			if rt.DaemonID.Valid && rt.DaemonID.String != "" {
				daemonIDs = append(daemonIDs, rt.DaemonID.String)
			}
		}

		result.ArchivedAgents, err = qtx.ArchiveAgentsByRuntime(ctx, db.ArchiveAgentsByRuntimeParams{
			ArchivedBy: archivedBy,
			RuntimeIds: runtimeIDs,
		})
		if err != nil {
			return empty, err
		}

		// Cancel by runtime AND by archived agent. agent.runtime_id can be
		// reassigned via UpdateAgent without rewriting the runtime_id on
		// historical agent_task_queue rows, so an archived agent may still
		// have queued/running tasks pinned to a different runtime — and
		// ClaimAgentTask does not gate on agent.archived_at, so those tasks
		// would otherwise stay claimable after the agent is gone.
		archivedAgentIDs := make([]pgtype.UUID, len(result.ArchivedAgents))
		for i, a := range result.ArchivedAgents {
			archivedAgentIDs[i] = a.ID
		}
		result.CancelledTasks, err = qtx.CancelAgentTasksByRuntimeOrAgent(ctx, db.CancelAgentTasksByRuntimeOrAgentParams{
			RuntimeIds: runtimeIDs,
			AgentIds:   archivedAgentIDs,
		})
		if err != nil {
			return empty, err
		}
		cancelledIDs := make([]pgtype.UUID, 0, len(result.CancelledTasks))
		for _, task := range result.CancelledTasks {
			cancelledIDs = append(cancelledIDs, task.ID)
		}
		if err = qtx.WithdrawChatTaskSupplementsByTasks(ctx, cancelledIDs); err != nil {
			return empty, err
		}
		if err = service.SettleTerminalTaskStateDeferredAutopilot(ctx, qtx, result.CancelledTasks...); err != nil {
			return empty, err
		}

		result.OfflineRuntimeIDs, err = qtx.ForceOfflineRuntimesByIDs(ctx, runtimeIDs)
		if err != nil {
			return empty, err
		}

		if len(daemonIDs) > 0 {
			result.RevokedTokenHashes, err = qtx.DeleteDaemonTokensByWorkspaceAndDaemons(ctx, db.DeleteDaemonTokensByWorkspaceAndDaemonsParams{
				WorkspaceID: workspaceID,
				DaemonIds:   daemonIDs,
			})
			if err != nil {
				return empty, err
			}
		}
	}

	// The runtime block above only reaches the member's own runtimes. What they
	// own or started elsewhere in the workspace stops here too (MUL-10284).
	heir, err := service.MemberAssetHeir(ctx, qtx, workspaceID, userID, archivedBy)
	if err != nil {
		return empty, err
	}
	result.Retired, err = service.RetireMemberAssetsDeferredAutopilot(ctx, qtx, workspaceID, userID, archivedBy, heir)
	if err != nil {
		return empty, err
	}

	// channel_user_binding used to carry a member FK with ON DELETE CASCADE, so
	// a removed member's IM bindings vanished automatically. MUL-3515 §4 dropped
	// every channel_* foreign key, moving that integrity rule to the application
	// layer: prune the bindings here, in the same tx as the member-row delete.
	// The inbound path also re-checks membership (see ChannelStore.IsWorkspaceMember),
	// but pruning stops a stale binding from lingering across a remove/re-add.
	if err := qtx.DeleteChannelUserBindingsByWorkspaceMember(ctx, db.DeleteChannelUserBindingsByWorkspaceMemberParams{
		WorkspaceID:   workspaceID,
		MulticaUserID: userID,
	}); err != nil {
		return empty, err
	}

	// agent_invocation_target carries member-target grants with NO database FK
	// (MUL-3963 keeps the new table FK-free, matching the MUL-3515 channel
	// generalization). Prune this leaving member's grants in the same tx as the
	// member-row delete so a re-invited user does not silently reclaim old
	// invocation permission on agents that had allow-listed them. SCOPED to
	// this workspace: the same user may belong to other workspaces, and
	// removing them here must not touch their grants on agents elsewhere.
	if err := qtx.DeleteAgentInvocationTargetsByMember(ctx, db.DeleteAgentInvocationTargetsByMemberParams{
		WorkspaceID: workspaceID,
		TargetID:    userID,
	}); err != nil {
		return empty, err
	}

	// skill.visible_to has no FK either: drop this member from every skill's
	// list here, so a re-invited user does not regain restricted skills.
	if err := qtx.RemoveUserFromSkillVisibleTo(ctx, db.RemoveUserFromSkillVisibleToParams{
		WorkspaceID: workspaceID,
		UserID:      userID,
	}); err != nil {
		return empty, err
	}

	// A private quick action is visible and runnable ONLY by its creator
	// (quick_action carries no FK, so nothing removes it implicitly). Once the
	// creator is gone the row is unreachable by every remaining member while
	// still consuming the workspace's active-action limit, so drop those in
	// the same tx. Public actions are workspace furniture and survive.
	if err := qtx.DeletePrivateQuickActionsByCreator(ctx, db.DeletePrivateQuickActionsByCreatorParams{
		WorkspaceID: workspaceID,
		CreatedByID: userID,
	}); err != nil {
		return empty, err
	}

	// Saved views follow the private-quick-action rule above: a departed
	// member's PRIVATE views are invisible to everyone left yet still count
	// against quota, and a re-invite must not resurrect them. Shared views
	// stay — they are workspace furniture other members may rely on. The
	// per-user view-bar preferences are meaningless without the member.
	if err := qtx.DeletePrivateIssueViewsByOwner(ctx, db.DeletePrivateIssueViewsByOwnerParams{
		WorkspaceID: workspaceID,
		OwnerID:     userID,
	}); err != nil {
		return empty, err
	}
	if err := qtx.DeleteIssueViewPreferencesByUser(ctx, db.DeleteIssueViewPreferencesByUserParams{
		WorkspaceID: workspaceID,
		UserID:      userID,
	}); err != nil {
		return empty, err
	}

	// Private docs and folders are visible only to their owner (and guests are
	// excluded from docs), so drop them on removal or demotion while leaving
	// workspace-visible docs untouched.
	deletedPrivateDocIDs, err := qtx.DeletePrivateDocsByOwner(ctx, db.DeletePrivateDocsByOwnerParams{
		WorkspaceID: workspaceID,
		OwnerID:     userID,
	})
	if err != nil {
		return empty, err
	}

	// issue_subscriber carries no FK either (same MUL-3515 rule as the two
	// prunes above), and MUL-5483 gave agents a path that writes member
	// subscriber rows on their own initiative. Dropping them in this tx is what
	// stops a departed member from accruing inbox rows, and stops a re-invite
	// from silently restoring visibility of everything they used to watch.
	if err := qtx.DeleteSubscriptionsByMember(ctx, db.DeleteSubscriptionsByMemberParams{
		WorkspaceID: workspaceID,
		UserID:      userID,
	}); err != nil {
		return empty, err
	}

	// autopilot_subscriber is another FK-free subscription template. Leaving
	// stale rows here made the detail API return a user the member picker could
	// no longer render; the next full-replace PATCH then failed membership
	// validation, blocking every edit to that autopilot. Prune only templates in
	// this workspace so the same user's subscriptions elsewhere survive.
	if err := qtx.DeleteAutopilotSubscribersByMember(ctx, db.DeleteAutopilotSubscribersByMemberParams{
		WorkspaceID: workspaceID,
		UserID:      userID,
	}); err != nil {
		return empty, err
	}

	// autopilot_collaborator holds write grants, FK-free like the templates
	// above. A grant left behind would hand a re-invited user their old write
	// access back without anyone granting it.
	if err := qtx.DeleteAutopilotCollaboratorsByMember(ctx, db.DeleteAutopilotCollaboratorsByMemberParams{
		WorkspaceID: workspaceID,
		UserID:      userID,
	}); err != nil {
		return empty, err
	}

	// squad_member rows are FK-free too. A row left behind keeps a removed user
	// on the squad roster and puts a re-invited user back into the squad.
	if err := qtx.DeleteSquadMembersByMember(ctx, db.DeleteSquadMembersByMemberParams{
		WorkspaceID: workspaceID,
		UserID:      userID,
	}); err != nil {
		return empty, err
	}

	// App requests waiting on the member would otherwise let a later OAuth
	// connect, or a stale tab, resume an agent in a workspace they left.
	cancelledAppRequests, err := qtx.CancelPendingAppActionRequestsForApprover(ctx, db.CancelPendingAppActionRequestsForApproverParams{
		WorkspaceID: workspaceID, ApproverUserID: userID,
	})
	if err != nil {
		return empty, err
	}

	// Member row deletion lives inside the same tx so a successful revoke is
	// never followed by a failed member-delete (which would leave the user
	// still a member with a dead runtime), and a failed revoke never leaves
	// the user out of the workspace with a still-online runtime.
	if h.seatCapacityEnabled() {
		if err := enqueueMemberCapacityRelease(ctx, qtx, uuid.UUID(workspaceID.Bytes), uuid.UUID(memberID.Bytes)); err != nil {
			return empty, err
		}
	}
	sharedRuntimes, err := qtx.ListSharedAgentRuntimesForUpdate(ctx, db.ListSharedAgentRuntimesForUpdateParams{
		WorkspaceID: workspaceID, UserID: userID,
	})
	if err != nil {
		return empty, err
	}
	result.SharedRuntimeCount = len(sharedRuntimes)
	for _, rt := range sharedRuntimes {
		rt.SharedWith = slices.DeleteFunc(rt.SharedWith, func(id pgtype.UUID) bool { return id == userID })
		if rt.Visibility == "public" {
			if _, err := qtx.UpdateAgentRuntimeVisibility(ctx, db.UpdateAgentRuntimeVisibilityParams{
				ID: rt.ID, Visibility: rt.Visibility, SharedWith: rt.SharedWith,
			}); err != nil {
				return empty, err
			}
			continue
		}
		if _, err := lockRuntimeRevocationPlan(ctx, qtx, rt); err != nil {
			return empty, err
		}
		_, teardown, readyChats, err := applyRuntimeAccessRevocationDeferredAutopilot(ctx, qtx, rt)
		if err != nil {
			return empty, err
		}
		result.SharedTeardown.UnboundAgents = append(result.SharedTeardown.UnboundAgents, teardown.UnboundAgents...)
		result.SharedTeardown.CancelledTasks = append(result.SharedTeardown.CancelledTasks, teardown.CancelledTasks...)
		result.SharedTeardown.PausedAutopilots = append(result.SharedTeardown.PausedAutopilots, teardown.PausedAutopilots...)
		result.ReadyChats = append(result.ReadyChats, readyChats...)
	}

	// No FK cascade (repo rule): a departing member leaves every private
	// project in the workspace and stops watching every project. A new guest
	// keeps its guest projects and the private projects hidden from the
	// operator (guestProjectsToKeep).
	if demote {
		keep, err := guestProjectsToKeep(ctx, qtx, workspaceID, archivedBy, guestProjects)
		if err != nil {
			return empty, err
		}
		if _, err := qtx.RemoveUserFromProjectsExcept(ctx, db.RemoveUserFromProjectsExceptParams{
			WorkspaceID: workspaceID, UserID: userID, KeepProjectIds: keep,
		}); err != nil {
			return empty, err
		}
		if _, err := qtx.AddUserToProjects(ctx, db.AddUserToProjectsParams{
			WorkspaceID: workspaceID, UserID: userID, ProjectIds: guestProjects, AddedBy: archivedBy,
		}); err != nil {
			return empty, err
		}
	} else if err := qtx.DeleteProjectMembersByUser(ctx, db.DeleteProjectMembersByUserParams{
		WorkspaceID: workspaceID, UserID: userID,
	}); err != nil {
		return empty, err
	}
	if err := qtx.DeleteProjectSubscribersByUser(ctx, db.DeleteProjectSubscribersByUserParams{
		WorkspaceID: workspaceID, UserID: userID,
	}); err != nil {
		return empty, err
	}
	if demote {
		if _, err := qtx.UpdateMemberRole(ctx, db.UpdateMemberRoleParams{ID: memberID, Role: projectaccess.RoleGuest}); err != nil {
			return empty, err
		}
		// The new guest no longer sees most of what its local search copy
		// holds; make that copy rebuild.
		if err := markSearchAccessChanged(ctx, qtx, workspaceID, userID); err != nil {
			return empty, err
		}
	} else {
		if err := qtx.DeleteMember(ctx, memberID); err != nil {
			return empty, err
		}
		// No foreign key cascades from member any more (MUL-11572).
		if err := qtx.DeleteLegacyLarkUserBindingsByMember(ctx, db.DeleteLegacyLarkUserBindingsByMemberParams{
			UserID: userID, WorkspaceID: workspaceID,
		}); err != nil {
			return empty, err
		}
	}
	if err := qtx.DeleteRecentAgentSelectionForMember(ctx, db.DeleteRecentAgentSelectionForMemberParams{WorkspaceID: workspaceID, UserID: userID}); err != nil {
		return empty, err
	}
	if err := qtx.DeleteAgentUserRuntimeConfigsForMember(ctx, db.DeleteAgentUserRuntimeConfigsForMemberParams{WorkspaceID: workspaceID, UserID: userID}); err != nil {
		return empty, err
	}
	if err := qtx.DeleteUserRuntimePreference(ctx, db.DeleteUserRuntimePreferenceParams{WorkspaceID: workspaceID, UserID: userID}); err != nil {
		return empty, err
	}

	// A link the person has seen would let them straight back in, or up from
	// guest, with the role it grants. Someone who leaves on their own (or whose
	// account is deleted) is not being kept out, so the link stays for the
	// others. After the member row write, in the order CreateShareLink takes
	// the two.
	if demote || archivedBy != userID {
		if err := qtx.DeactivateWorkspaceShareLinks(ctx, workspaceID); err != nil {
			return empty, err
		}
	}

	// Settle autopilot runs and quota reservations once at the end of the
	// transaction across all three cancellation batches (own runtimes, retired
	// member assets, and shared runtimes) so we never hold the workspace-wide
	// autopilot_quota_period lock while acquiring subsequent task locks.
	allCancelled := make([]db.AgentTaskQueue, 0, len(result.CancelledTasks)+len(result.Retired.CancelledTasks)+len(result.SharedTeardown.CancelledTasks))
	allCancelled = append(allCancelled, result.CancelledTasks...)
	allCancelled = append(allCancelled, result.Retired.CancelledTasks...)
	allCancelled = append(allCancelled, result.SharedTeardown.CancelledTasks...)
	if err := service.SettleAutopilotRunsForTerminalTasks(ctx, qtx, allCancelled...); err != nil {
		return empty, err
	}

	if err := tx.Commit(ctx); err != nil {
		return empty, err
	}
	limitAdmission.record(ctx)
	// After commit, like publishRevocation: admins are told about what is
	// still waiting only once the cancellations are final.
	if h.ConnectedApps != nil {
		h.ConnectedApps.RequestsCancelled(ctx, cancelledAppRequests...)
	}
	for _, docID := range deletedPrivateDocIDs {
		if err := h.TaskService.CancelTasksForDoc(ctx, docID); err != nil {
			slog.Warn("revoke member: cancel private doc runs failed", "doc_id", uuidToString(docID), "error", err)
		}
	}

	return result, nil
}

// revocationResult captures everything revokeMemberRuntimes touched so the
// caller can fan out events and analytics after the transaction commits.
// Publishing inside the transaction would let subscribers observe a state the
// tx might still roll back (see TaskService.BroadcastCancelledTasks docstring).
type revocationResult struct {
	Runtimes           []db.AgentRuntime
	ArchivedAgents     []db.Agent
	CancelledTasks     []db.AgentTaskQueue
	OfflineRuntimeIDs  []db.ForceOfflineRuntimesByIDsRow
	RevokedTokenHashes []string
	SharedRuntimeCount int
	SharedTeardown     service.RuntimeTeardownResult
	ReadyChats         []pgtype.UUID
	Retired            service.RetiredMemberAssets
}

func (r revocationResult) isEmpty() bool {
	return len(r.Runtimes) == 0 && r.SharedRuntimeCount == 0 && r.Retired.IsEmpty()
}

// publishRevocation runs all post-commit side effects: invalidate daemon token
// cache, broadcast task:cancelled with per-agent reconciliation, broadcast
// agent:archived, and signal a runtime-list refresh. Safe to call on an empty
// result — it returns immediately.
func (h *Handler) publishRevocation(ctx context.Context, result revocationResult, workspaceIDStr, actorType, actorIDStr string) {
	if result.isEmpty() {
		return
	}

	for _, hash := range result.RevokedTokenHashes {
		h.DaemonTokenCache.Invalidate(ctx, hash)
	}

	// Per-task cancellation: TaskService handles status reconciliation and
	// per-task event broadcast. Run this before the agent:archived burst so
	// subscribers see "task cancelled" before the parent agent disappears
	// from active lists, matching the order ArchiveAgent uses.
	cancelledTasks := append(slices.Clone(result.CancelledTasks), result.Retired.CancelledTasks...)
	if h.TaskService != nil && len(cancelledTasks) > 0 {
		// Revocation only archives agents, so a per-task lookup would still
		// resolve here; the workspace is passed for the same reason as
		// everywhere else — it is known, and it is the one being revoked.
		h.TaskService.BroadcastCancelledTasks(ctx, workspaceIDStr, cancelledTasks)
	}

	for _, agent := range slices.Concat(result.ArchivedAgents, result.Retired.ArchivedAgents) {
		h.publish(protocol.EventAgentArchived, workspaceIDStr, actorType, actorIDStr, map[string]any{
			"agent": broadcastAgentResponse(h.agentToResponse(agent)),
		})
	}
	for _, agent := range result.Retired.TransferredAgents {
		h.publish(protocol.EventAgentStatus, workspaceIDStr, actorType, actorIDStr, map[string]any{
			"agent": broadcastAgentResponse(h.agentToResponse(agent)),
		})
	}
	for _, ap := range result.Retired.PausedAutopilots {
		h.publish(protocol.EventAutopilotUpdated, workspaceIDStr, actorType, actorIDStr, map[string]any{
			"autopilot": autopilotToResponse(ap, nil),
		})
	}

	// The member's daemon connections stay open after the commit, and their
	// heartbeat leases were authorized when they opened. Invalidating each
	// runtime drops it from every connection's heartbeat scope, on every node.
	for _, rt := range result.Runtimes {
		h.NotifyRuntimeGone(uuidToString(rt.ID))
	}

	h.PublishRuntimeTeardown(ctx, result.SharedTeardown, workspaceIDStr, actorType, actorIDStr, "revoke", false)
	if h.TaskService != nil {
		for _, taskID := range result.ReadyChats {
			h.TaskService.FinalizeDeferredCancelledChat(ctx, taskID)
		}
	}

	// Tell connected clients to refresh the runtime list. We piggyback on
	// EventDaemonRegister with a "revoke" action — same channel the runtime
	// delete handler uses — so the frontend invalidates its cached list
	// without us having to introduce a new event type the desktop app would
	// need a build to learn about.
	if len(result.OfflineRuntimeIDs) > 0 || result.SharedRuntimeCount > 0 {
		h.publish(protocol.EventDaemonRegister, workspaceIDStr, actorType, actorIDStr, map[string]any{
			"action": "revoke",
		})
	}
}

// logRevocation emits a structured info line summarising the revocation. Kept
// separate from publish so the log is identical whether or not the bus is wired.
func logRevocation(result revocationResult, workspaceID, userID string, attrs ...any) {
	if result.isEmpty() {
		return
	}
	base := []any{
		"workspace_id", workspaceID,
		"user_id", userID,
		"runtimes_revoked", len(result.Runtimes),
		"agents_archived", len(result.ArchivedAgents),
		"tasks_cancelled", len(result.CancelledTasks),
		"runtimes_taken_offline", len(result.OfflineRuntimeIDs),
		"daemon_tokens_revoked", len(result.RevokedTokenHashes),
		"owned_agents_archived", len(result.Retired.ArchivedAgents),
		"started_tasks_cancelled", len(result.Retired.CancelledTasks),
		"product_agents_transferred", len(result.Retired.TransferredAgents),
		"autopilots_paused", len(result.Retired.PausedAutopilots),
		"issue_wakeups_disabled", result.Retired.DisabledWakeups,
		"chat_wakeups_ended", result.Retired.EndedChatWakeups,
	}
	slog.Info("member runtimes revoked", append(base, attrs...)...)
}
