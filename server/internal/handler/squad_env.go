package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// squadMemberEnvActivityRead and squadMemberEnvActivityUpdated are the
// activity_log actions for the squad member env endpoints. Same contract as
// the agent env pair in agent_env.go: keys only, never values, and stored
// with a NULL issue_id because env access is not tied to an issue.
//
// The read action is not a "reveal": unlike the agent env endpoint, a
// member's VALUES are never served. Unlocking them the way the agent
// endpoint does would have to be its own explicit, audited operation, which
// nothing in the requirement asks for.
const (
	squadMemberEnvActivityRead    = "squad_member_env_read"
	squadMemberEnvActivityUpdated = "squad_member_env_updated"
)

// maskedSquadMemberEnv renders a member's env for the wire: every key, no
// value. **** is the sentinel PUT reads back as "keep the stored value", so
// a client that round-trips this map can add, replace and remove variables
// without ever holding a secret — and cannot destroy one by saving it.
func maskedSquadMemberEnv(env map[string]string) map[string]string {
	masked := make(map[string]string, len(env))
	for key := range env {
		masked[key] = envSentinel
	}
	return masked
}

// SquadMemberEnvResponse is the wire shape for the dedicated member env
// endpoint. Kept separate from SquadMemberResponse for the same reason
// AgentEnvResponse is separate from AgentResponse: the member resource can
// never start carrying values by accident.
type SquadMemberEnvResponse struct {
	SquadID   string            `json:"squad_id"`
	MemberID  string            `json:"member_id"`
	CustomEnv map[string]string `json:"custom_env"`
}

// UpdateSquadMemberEnvRequest is the wire shape for PUT
// /api/squads/{id}/members/{memberId}/env.
type UpdateSquadMemberEnvRequest struct {
	CustomEnv map[string]string `json:"custom_env"`
}

// authorizeSquadMemberEnv enforces the auth contract for the member env
// endpoints. Member-level env is injected into the agent's process, so it is
// agent env management and nothing less:
//
//  1. The actor must resolve to a human member. Agent actors and machine
//     credentials are rejected first, exactly as in authorizeAgentEnv.
//  2. The member must be able to manage the squad (canManageSquad).
//  3. The member must be able to manage the underlying agent's env
//     (canManageAgentEnv): its owner, or a workspace owner/admin.
//
// Requiring both is what keeps a squad creator from reaching an agent they do
// not own. memberCanWireAgent lets a creator add a public agent to their
// squad; without rule 3 that would hand them a path to set env — provider
// endpoints, credentials — on someone else's agent.
//
// memberId is the agent id of an agent member. Human members have no env, so
// a non-agent member id resolves to 404.
//
// All non-2xx branches write their own response and return ok=false.
func (h *Handler) authorizeSquadMemberEnv(w http.ResponseWriter, r *http.Request) (db.Squad, db.SquadMember, db.Agent, db.Member, bool) {
	workspaceID := workspaceIDFromURL(r, "workspaceId")
	member, ok := h.requireWorkspaceMember(w, r, workspaceID, "workspace not found")
	if !ok {
		return db.Squad{}, db.SquadMember{}, db.Agent{}, db.Member{}, false
	}

	// resolveActor returns "agent" only for a server-validated task token or
	// an X-Agent-ID / X-Task-ID pair whose task belongs to that agent.
	if actorType, _ := h.resolveActor(r, requestUserID(r), workspaceID); actsAsAgent(r, actorType) {
		writeError(w, http.StatusForbidden, "agents may not access env management endpoints")
		return db.Squad{}, db.SquadMember{}, db.Agent{}, db.Member{}, false
	}
	// Same admission as the agent env endpoint: owner, admin or member. A
	// guest may appear as an agent's owner, and canManageAgentEnv would let
	// that ownership through, but guests do not manage agents — the UI's
	// canEditAgent refuses them too.
	if !roleAllowed(member.Role, "owner", "admin", "member") {
		writeError(w, http.StatusForbidden, "insufficient permissions")
		return db.Squad{}, db.SquadMember{}, db.Agent{}, db.Member{}, false
	}

	squad, _, ok := h.loadSquadInWorkspace(w, r)
	if !ok {
		return db.Squad{}, db.SquadMember{}, db.Agent{}, db.Member{}, false
	}
	if !h.canManageSquad(r, member, squad) {
		writeError(w, http.StatusForbidden, "insufficient permissions")
		return db.Squad{}, db.SquadMember{}, db.Agent{}, db.Member{}, false
	}

	memberUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "memberId"), "member id")
	if !ok {
		return db.Squad{}, db.SquadMember{}, db.Agent{}, db.Member{}, false
	}
	squadMember, err := h.Queries.GetSquadMember(r.Context(), db.GetSquadMemberParams{
		SquadID:    squad.ID,
		MemberType: "agent",
		MemberID:   memberUUID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "squad member not found or not an agent")
		return db.Squad{}, db.SquadMember{}, db.Agent{}, db.Member{}, false
	}
	agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          memberUUID,
		WorkspaceID: squad.WorkspaceID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "squad member not found or not an agent")
		return db.Squad{}, db.SquadMember{}, db.Agent{}, db.Member{}, false
	}
	if !canManageAgentEnv(agent, member) {
		writeError(w, http.StatusForbidden, "only the agent owner or a workspace owner/admin can manage this agent's env")
		return db.Squad{}, db.SquadMember{}, db.Agent{}, db.Member{}, false
	}

	return squad, squadMember, agent, member, true
}

// GetSquadMemberEnv returns the member's variable NAMES with masked values
// after gating through authorizeSquadMemberEnv. Values are never served: the
// contract is that a member's env stays masked in API responses, so this
// endpoint discloses which variables exist and nothing else. Audit is
// fail-closed for the same reason as GetAgentEnv: a read that cannot be
// recorded must not be served.
func (h *Handler) GetSquadMemberEnv(w http.ResponseWriter, r *http.Request) {
	squad, squadMember, agent, member, ok := h.authorizeSquadMemberEnv(w, r)
	if !ok {
		return
	}

	customEnv, err := h.squadMemberCustomEnv(squadMember, squad.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read env")
		return
	}

	listedKeys := sortedKeys(customEnv)
	details, _ := json.Marshal(map[string]any{
		"squad_id":    uuidToString(squad.ID),
		"squad_name":  squad.Name,
		"member_id":   uuidToString(agent.ID),
		"agent_name":  agent.Name,
		"listed_keys": listedKeys,
		"key_count":   len(listedKeys),
	})
	if _, err := h.Queries.CreateActivity(r.Context(), db.CreateActivityParams{
		ID:          dbid.NewV7(),
		WorkspaceID: squad.WorkspaceID,
		IssueID:     pgtype.UUID{},
		ActorType:   pgtype.Text{String: "member", Valid: true},
		ActorID:     parseUUID(uuidToString(member.UserID)),
		Action:      squadMemberEnvActivityRead,
		Details:     details,
	}); err != nil {
		slog.Error("squad_member_env_read audit write failed; refusing to serve the key list",
			append(logger.RequestAttrs(r), "error", err, "squad_id", uuidToString(squad.ID), "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "audit log write failed; refusing to serve env without a recorded read")
		return
	}

	writeJSON(w, http.StatusOK, SquadMemberEnvResponse{
		SquadID:   uuidToString(squad.ID),
		MemberID:  uuidToString(agent.ID),
		CustomEnv: maskedSquadMemberEnv(customEnv),
	})
}

// UpdateSquadMemberEnv replaces a member's env wholesale. The **** sentinel
// and the audit diff come from mergeAgentEnv, so this endpoint preserves
// masked values exactly like PUT /api/agents/{id}/env, and the map is stored
// through the same sealing codec: sealed at rest whenever the workspace's
// data keys are configured. Persist and audit share one transaction: an audit
// outage rolls the write back, and a failed write leaves no audit row
// claiming a change that never happened.
//
// Read, merge and write happen under a row lock taken inside that
// transaction. Resolving **** against a map read before it would let a value
// another request rotated in between be restored by this one — and the audit
// would still record the key as preserved. The response carries the stored
// key names with masked values, never the values themselves.
func (h *Handler) UpdateSquadMemberEnv(w http.ResponseWriter, r *http.Request) {
	squad, _, agent, member, ok := h.authorizeSquadMemberEnv(w, r)
	if !ok {
		return
	}

	var req UpdateSquadMemberEnvRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.CustomEnv == nil {
		req.CustomEnv = map[string]string{}
	}

	// The runtime check below runs inside the transaction, on the agent row
	// this update serializes against: reading the provider before it let a
	// concurrent runtime switch land in between and store member variables on
	// an agent already moved to a runtime that refuses them.

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		slog.Error("squad member env update: begin tx failed",
			append(logger.RequestAttrs(r), "error", err, "squad_id", uuidToString(squad.ID), "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to update env")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	locked, err := qtx.LockSquadMemberForEnvUpdate(r.Context(), db.LockSquadMemberForEnvUpdateParams{
		SquadID:    squad.ID,
		MemberType: "agent",
		MemberID:   agent.ID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "squad member not found or not an agent")
			return
		}
		slog.Warn("lock squad member for env update failed",
			append(logger.RequestAttrs(r), "error", err, "squad_id", uuidToString(squad.ID), "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to update env")
		return
	}

	existing, err := h.squadMemberCustomEnv(locked, squad.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read env")
		return
	}
	// A **** that matches no stored variable cannot be resolved: it is a
	// rename that kept the mask, or a new variable whose only value is the
	// sentinel. Merging would drop that row, and because PUT replaces the map
	// wholesale the stored key would go with its credential while the client
	// reports success. Reject the whole write instead — nothing is written
	// yet, so the stored map and the client's editor both stay intact.
	for key, value := range req.CustomEnv {
		if value != envSentinel {
			continue
		}
		if _, stored := existing[key]; !stored {
			writeError(w, http.StatusBadRequest, "masked value for a variable that is not stored; send its real value")
			return
		}
	}

	merged, audit := mergeAgentEnv(existing, req.CustomEnv)

	// Serialize with the runtime switch on the agent row itself, then decide
	// from what that row says NOW. The switch takes the same lock before it
	// re-stamps the runtime, so at most one of the two incompatible writes —
	// member variables on this agent, an agent on a runtime that refuses
	// them — can commit, whichever arrives first.
	lockedAgent, err := qtx.GetAgentForUpdate(r.Context(), agent.ID)
	if err != nil {
		slog.Error("squad member env update: lock agent failed",
			append(logger.RequestAttrs(r), "error", err, "squad_id", uuidToString(squad.ID), "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to update env")
		return
	}
	qoderProvider := ""
	if lockedAgent.RuntimeID.Valid {
		runtime, err := qtx.GetAgentRuntimeForWorkspace(r.Context(), db.GetAgentRuntimeForWorkspaceParams{
			ID:          lockedAgent.RuntimeID,
			WorkspaceID: agent.WorkspaceID,
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			// The runtime the agent is bound to cannot be read: allowing the
			// write would store member variables on an agent whose runtime
			// may or may not refuse them.
			slog.Error("squad member env update: read runtime failed",
				append(logger.RequestAttrs(r), "error", err, "agent_id", uuidToString(agent.ID))...)
			writeError(w, http.StatusInternalServerError, "failed to update env")
			return
		}
		if err == nil {
			qoderProvider = runtime.Provider
		}
	}
	// The member's env reaches the same process as the agent's own, so a
	// runtime that refuses agent env overrides refuses these too.
	if len(merged) > 0 && rejectQoderOverridesForProvider(w, qoderProvider, qoderOverrides{customEnv: len(merged)}) {
		return
	}

	envBytes, err := json.Marshal(merged)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode env")
		return
	}
	envBytes, envSealed, err := h.sealSquadMemberCustomEnv(squad.WorkspaceID, envBytes)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encrypt env")
		return
	}

	if _, err := qtx.UpdateSquadMemberCustomEnv(r.Context(), db.UpdateSquadMemberCustomEnvParams{
		SquadID:         squad.ID,
		MemberType:      "agent",
		MemberID:        agent.ID,
		CustomEnv:       envBytes,
		CustomEnvSealed: envSealed,
	}); err != nil {
		slog.Warn("update squad member custom_env failed",
			append(logger.RequestAttrs(r), "error", err, "squad_id", uuidToString(squad.ID), "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to update env")
		return
	}

	details, _ := json.Marshal(map[string]any{
		"squad_id":       uuidToString(squad.ID),
		"squad_name":     squad.Name,
		"member_id":      uuidToString(agent.ID),
		"agent_name":     agent.Name,
		"added_keys":     audit.added,
		"removed_keys":   audit.removed,
		"changed_keys":   audit.changed,
		"preserved_keys": audit.preserved,
	})
	if _, err := qtx.CreateActivity(r.Context(), db.CreateActivityParams{
		ID:          dbid.NewV7(),
		WorkspaceID: squad.WorkspaceID,
		IssueID:     pgtype.UUID{},
		ActorType:   pgtype.Text{String: "member", Valid: true},
		ActorID:     parseUUID(uuidToString(member.UserID)),
		Action:      squadMemberEnvActivityUpdated,
		Details:     details,
	}); err != nil {
		slog.Error("squad_member_env_updated audit write failed; rolling back update",
			append(logger.RequestAttrs(r), "error", err, "squad_id", uuidToString(squad.ID), "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "audit log write failed; env update rolled back")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		slog.Error("squad member env update: tx commit failed",
			append(logger.RequestAttrs(r), "error", err, "squad_id", uuidToString(squad.ID), "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to update env")
		return
	}

	// Same event the other member mutations publish, so other clients refresh
	// the member list and its "N variables configured" count. The payload
	// carries only the squad id.
	h.publish(protocol.EventSquadUpdated, uuidToString(squad.WorkspaceID), "member", uuidToString(member.UserID), map[string]any{
		"squad_id": uuidToString(squad.ID),
	})

	writeJSON(w, http.StatusOK, SquadMemberEnvResponse{
		SquadID:   uuidToString(squad.ID),
		MemberID:  uuidToString(agent.ID),
		CustomEnv: maskedSquadMemberEnv(merged),
	})
}

// ── Claim-time overlay ──────────────────────────────────────────────────────

// applySquadMemberEnv layers the member-level env of squadID onto the claimed
// agent payload, member values winning over the agent's own on the same key.
//
// The lookup is keyed on (squad, agent, the agent's own workspace) and returns
// no row unless the agent is an agent member of a live squad in that
// workspace, so the caller only has to name the squad. Only a confirmed
// non-member keeps the agent's base env; a read FAILURE is returned as
// squadMemberEnvLoadError so the claim does not launch, and a sealed member
// value that cannot be opened is returned for the same reason: launching
// without this squad's credentials would run a misconfigured agent (see
// failSecretUnavailable). Read on every claim, so an edit lands on the agent's
// next task with nothing to restart.
//
// squadMemberEnvLoadError marks a failed READ of the member row, as opposed to
// a member that is not in the squad. When a squad exists to give an agent
// different credentials, a transient read error must not silently start the
// run on the agent's global ones, so the caller preserves the task for
// redelivery instead of launching it.
type squadMemberEnvLoadError struct{ err error }

func (e *squadMemberEnvLoadError) Error() string { return e.err.Error() }

func (e *squadMemberEnvLoadError) Unwrap() error { return e.err }
func (h *Handler) applySquadMemberEnv(ctx context.Context, squadID pgtype.UUID, agent db.Agent, taskAgent *TaskAgentData) error {
	if taskAgent == nil || !squadID.Valid {
		return nil
	}
	member, err := h.Queries.GetSquadAgentMember(ctx, db.GetSquadAgentMemberParams{
		SquadID:     squadID,
		MemberID:    agent.ID,
		WorkspaceID: agent.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Not an agent member of that squad, or the squad is archived:
			// the agent's own env is the whole story.
			return nil
		}
		return &squadMemberEnvLoadError{err: err}
	}
	memberEnv, err := h.squadMemberCustomEnv(member, agent.WorkspaceID)
	if err != nil {
		return err
	}
	if len(memberEnv) == 0 {
		return nil
	}
	merged := make(map[string]string, len(taskAgent.CustomEnv)+len(memberEnv))
	for k, v := range taskAgent.CustomEnv {
		merged[k] = v
	}
	for k, v := range memberEnv {
		merged[k] = v
	}
	taskAgent.CustomEnv = merged
	return nil
}

// squadScopeForClaim names the squad an issue-bound task belongs to when the
// task row carries no squad_id of its own. It covers the two ways an agent
// runs as a squad member without a leader having delegated to it by mention:
//
//   - the issue is assigned to the squad, so any member's run on it is the
//     squad's work;
//   - the issue was created by one of the squad's leader runs (a child issue
//     handed to a member), recorded as origin_type "agent_create" with the
//     creating task as origin_id.
//
// Returns an invalid UUID when neither applies. Membership is not checked
// here; applySquadMemberEnv finds no row for a non-member and does nothing.
//
// The origin rule keys on where the work came from, not on who holds the
// issue now. A child issue the squad's leader created stays the squad's work
// after a human moves it to another assignee, so a member of that squad still
// runs on it with the member env; an agent from outside the squad is not a
// member and gets nothing. An issue that never came from the squad is only
// squad work while it is assigned to it.
func (h *Handler) squadScopeForClaim(ctx context.Context, issue db.Issue) (pgtype.UUID, error) {
	if issue.AssigneeType.Valid && issue.AssigneeType.String == "squad" && issue.AssigneeID.Valid {
		return issue.AssigneeID, nil
	}
	if !issue.OriginType.Valid || issue.OriginType.String != "agent_create" || !issue.OriginID.Valid {
		return pgtype.UUID{}, nil
	}
	origin, err := h.Queries.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{
		ID:          issue.OriginID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// The creating run is gone, so the issue carries no squad scope.
			return pgtype.UUID{}, nil
		}
		return pgtype.UUID{}, err
	}
	if !origin.IsLeaderTask || !origin.SquadID.Valid {
		return pgtype.UUID{}, nil
	}
	return origin.SquadID, nil
}

// squadOfMemberRun is the member-run counterpart of squadOfLeaderRun: the
// squad a comment's authoring run executes as a MEMBER of, for comment
// routing (delegation stamps, hand-off resolution, reply continuation). The
// stamped squad_id wins — it is the delegation's own record. An unstamped run
// resolves exactly the way the claim handler does (squadScopeForClaim), so a
// member handed a child issue by the squad's leader routes its comments in
// that squad too, instead of dropping to a squad-less mention that another
// squad's queued task would absorb. The run must be the author's own and not
// a leader task, and the author must still be a member of the live squad.
func (h *Handler) squadOfMemberRun(ctx context.Context, issue db.Issue, sourceTaskID, authorID pgtype.UUID) (db.Squad, bool) {
	if !sourceTaskID.Valid || !authorID.Valid {
		return db.Squad{}, false
	}
	task, err := h.Queries.GetAgentTask(ctx, sourceTaskID)
	if err != nil || task.IsLeaderTask || uuidToString(task.AgentID) != uuidToString(authorID) {
		return db.Squad{}, false
	}
	squadID := task.SquadID
	if !squadID.Valid {
		// The unstamped run's scope comes from the issue IT executed on —
		// the source task's own issue — not from the issue this comment now
		// targets. A member run on a child issue keeps that issue's squad
		// when it hands off on the parent; borrowing the target's assignee
		// or creating run would swap in another squad's identity. The source
		// issue is read scoped to the comment's workspace, so a task id from
		// elsewhere resolves to nothing.
		sourceIssue, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{
			ID:          task.IssueID,
			WorkspaceID: issue.WorkspaceID,
		})
		if err != nil {
			return db.Squad{}, false
		}
		squadID, err = h.squadScopeForClaim(ctx, sourceIssue)
		if err != nil || !squadID.Valid {
			return db.Squad{}, false
		}
	}
	squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
		ID:          squadID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil || squad.ArchivedAt.Valid {
		return db.Squad{}, false
	}
	isMember, err := h.Queries.IsSquadMember(ctx, db.IsSquadMemberParams{
		SquadID: squad.ID, MemberType: "agent", MemberID: authorID,
	})
	if err != nil || !isMember {
		return db.Squad{}, false
	}
	return squad, true
}

// quickCreateSquadForClaim resolves the squad a quick-create task was started
// with. A squad that no longer exists is not an error — the run simply has no
// squad context — but a read failure is: launching without the member env the
// picker promised would start the agent on its global credentials.
func (h *Handler) quickCreateSquadForClaim(ctx context.Context, workspaceID, squadID pgtype.UUID) (db.Squad, error) {
	squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
		ID:          squadID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return db.Squad{}, nil
		}
		return db.Squad{}, err
	}
	return squad, nil
}
