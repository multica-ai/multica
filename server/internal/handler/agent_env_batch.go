package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Bulk env editing from the agents list (GH #8765, MUL-7653): set or remove
// the same keys on many agents in one request. It is a merge, not a
// replace — keys the request does not name are left as they are — and it
// never returns a value, so the browser can rotate a key on fifty agents
// without revealing any of them.
//
// Each agent is its own transaction: a failure or a permission skip on one
// agent does not roll back the others, matching the bulk access action.

const (
	// batchAgentEnvMaxAgents bounds one request. Every agent is a locked
	// read-modify-write plus an audit row; a few hundred stays well inside a
	// request timeout.
	batchAgentEnvMaxAgents = 200
	// batchAgentEnvMaxKeys bounds set + unset together.
	batchAgentEnvMaxKeys = 100
)

// envKeyPattern is the name shape the env editors accept (see env-file.ts).
// The single-agent PUT predates it and stays lenient; this endpoint is new, so
// it starts strict.
var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Per-agent outcomes.
const (
	batchEnvStatusUpdated   = "updated"
	batchEnvStatusUnchanged = "unchanged"
	batchEnvStatusSkipped   = "skipped"
	batchEnvStatusFailed    = "failed"
)

// Reasons attached to skipped / failed outcomes.
const (
	batchEnvReasonNotFound           = "not_found"
	batchEnvReasonForbidden          = "forbidden"
	batchEnvReasonUnsupportedRuntime = "unsupported_runtime"
	batchEnvReasonError              = "error"
)

type BatchUpdateAgentEnvRequest struct {
	AgentIDs []string          `json:"agent_ids"`
	Set      map[string]string `json:"set"`
	Unset    []string          `json:"unset"`
	// DryRun computes every outcome without writing anything or recording
	// an audit row. The dialog calls it for its preview.
	DryRun bool `json:"dry_run"`
}

// BatchAgentEnvResult reports what the request does (or did) to one agent,
// by key name only. A key that already exists is reported as overwritten
// whether or not the new value happens to match: comparing values would
// turn the unaudited dry run into an oracle for guessing a stored secret.
type BatchAgentEnvResult struct {
	AgentID     string   `json:"agent_id"`
	Status      string   `json:"status"`
	Reason      string   `json:"reason,omitempty"`
	Added       []string `json:"added"`
	Overwritten []string `json:"overwritten"`
	Removed     []string `json:"removed"`
}

type BatchUpdateAgentEnvResponse struct {
	DryRun  bool                  `json:"dry_run"`
	Results []BatchAgentEnvResult `json:"results"`
}

// batchEnvPlan is the key-level diff for one agent.
type batchEnvPlan struct {
	merged      map[string]string
	added       []string
	overwritten []string
	removed     []string
}

func (p batchEnvPlan) empty() bool {
	return len(p.added) == 0 && len(p.overwritten) == 0 && len(p.removed) == 0
}

// planBatchAgentEnv applies set / unset to an agent's existing env.
func planBatchAgentEnv(existing, set map[string]string, unset []string) batchEnvPlan {
	plan := batchEnvPlan{merged: make(map[string]string, len(existing)+len(set))}
	for k, v := range existing {
		plan.merged[k] = v
	}
	for k, v := range set {
		if _, ok := existing[k]; ok {
			plan.overwritten = append(plan.overwritten, k)
		} else {
			plan.added = append(plan.added, k)
		}
		plan.merged[k] = v
	}
	for _, k := range unset {
		if _, ok := existing[k]; ok {
			plan.removed = append(plan.removed, k)
			delete(plan.merged, k)
		}
	}
	sort.Strings(plan.added)
	sort.Strings(plan.overwritten)
	sort.Strings(plan.removed)
	return plan
}

// validateBatchAgentEnvRequest normalises the request in place (dedupes agent
// ids and unset keys) and returns a client-facing error.
func validateBatchAgentEnvRequest(req *BatchUpdateAgentEnvRequest) error {
	if req.Set == nil {
		req.Set = map[string]string{}
	}
	if len(req.AgentIDs) == 0 {
		return errors.New("agent_ids is required")
	}
	ids := make([]string, 0, len(req.AgentIDs))
	seenIDs := make(map[string]bool, len(req.AgentIDs))
	for _, id := range req.AgentIDs {
		if seenIDs[id] {
			continue
		}
		seenIDs[id] = true
		ids = append(ids, id)
	}
	if len(ids) > batchAgentEnvMaxAgents {
		return fmt.Errorf("at most %d agents per request", batchAgentEnvMaxAgents)
	}
	req.AgentIDs = ids

	unset := make([]string, 0, len(req.Unset))
	seenUnset := make(map[string]bool, len(req.Unset))
	for _, k := range req.Unset {
		if seenUnset[k] {
			continue
		}
		seenUnset[k] = true
		unset = append(unset, k)
	}
	req.Unset = unset

	if len(req.Set) == 0 && len(req.Unset) == 0 {
		return errors.New("set or unset is required")
	}
	if len(req.Set)+len(req.Unset) > batchAgentEnvMaxKeys {
		return fmt.Errorf("at most %d keys per request", batchAgentEnvMaxKeys)
	}
	for k, v := range req.Set {
		if !envKeyPattern.MatchString(k) {
			return fmt.Errorf("invalid variable name %q", k)
		}
		if v == envSentinel {
			return fmt.Errorf("%q is a reserved placeholder, not a value", envSentinel)
		}
	}
	for _, k := range req.Unset {
		if !envKeyPattern.MatchString(k) {
			return fmt.Errorf("invalid variable name %q", k)
		}
		if _, ok := req.Set[k]; ok {
			return fmt.Errorf("%q is both set and unset", k)
		}
	}
	return nil
}

// BatchUpdateAgentEnv handles POST /api/agents/env/batch.
//
// Authorization mirrors the single-agent endpoint: agent actors are refused
// outright, and each agent needs its owner or a workspace owner/admin
// (canManageAgentEnv). An agent the caller may not manage is reported as
// skipped rather than failing the whole request.
func (h *Handler) BatchUpdateAgentEnv(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	if workspaceID == "" {
		writeError(w, http.StatusBadRequest, "workspace_id is required")
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}

	actorType, _ := h.resolveActor(r, userID, workspaceID)
	if actsAsAgent(r, actorType) {
		writeError(w, http.StatusForbidden, "agents may not access env management endpoints")
		return
	}
	member, ok := h.requireWorkspaceRole(w, r, workspaceID, "workspace not found", "owner", "admin", "member")
	if !ok {
		return
	}

	var req BatchUpdateAgentEnvRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := validateBatchAgentEnvRequest(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	agentUUIDs := make([]pgtype.UUID, len(req.AgentIDs))
	for i, id := range req.AgentIDs {
		u, ok := parseUUIDOrBadRequest(w, id, "agent id")
		if !ok {
			return
		}
		agentUUIDs[i] = u
	}

	if !req.DryRun && h.runVerificationEnabled(r) {
		// One second factor covers the batch.
		var runtimeIDs []pgtype.UUID
		for _, agentUUID := range agentUUIDs {
			agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{ID: agentUUID, WorkspaceID: wsUUID})
			if err == nil && agent.RuntimeID.Valid && canManageAgentEnv(agent, member) {
				runtimeIDs = append(runtimeIDs, agent.RuntimeID)
			} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				h.runVerificationReadFailed(w, r, err)
				return
			}
		}
		if !h.requireSecondFactorOnProtected(w, r, runtimeIDs...) {
			return
		}
	}

	results := make([]BatchAgentEnvResult, len(agentUUIDs))
	for i, agentUUID := range agentUUIDs {
		if err := r.Context().Err(); err != nil {
			// The client went away; stop touching agents it can no longer
			// hear about. Whatever already committed stays committed.
			return
		}
		results[i] = h.batchUpdateOneAgentEnv(r, wsUUID, member, agentUUID, req)
	}

	writeJSON(w, http.StatusOK, BatchUpdateAgentEnvResponse{DryRun: req.DryRun, Results: results})
}

// batchUpdateOneAgentEnv plans and, unless this is a dry run, applies the
// change to one agent inside its own transaction. The row is locked before
// it is read so a concurrent single-agent save or another batch cannot be
// overwritten with a stale map.
func (h *Handler) batchUpdateOneAgentEnv(r *http.Request, wsUUID pgtype.UUID, member db.Member, agentUUID pgtype.UUID, req BatchUpdateAgentEnvRequest) BatchAgentEnvResult {
	ctx := r.Context()
	result := BatchAgentEnvResult{
		AgentID:     uuidToString(agentUUID),
		Added:       []string{},
		Overwritten: []string{},
		Removed:     []string{},
	}
	skip := func(reason string) BatchAgentEnvResult {
		result.Status = batchEnvStatusSkipped
		result.Reason = reason
		return result
	}
	fail := func(msg string, err error) BatchAgentEnvResult {
		slog.Error("batch agent env: "+msg,
			append(logger.RequestAttrs(r), "error", err, "agent_id", result.AgentID)...)
		result.Status = batchEnvStatusFailed
		result.Reason = batchEnvReasonError
		return result
	}

	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: agentUUID, WorkspaceID: wsUUID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return skip(batchEnvReasonNotFound)
		}
		return fail("load agent failed", err)
	}
	if !canManageAgentEnv(agent, member) {
		return skip(batchEnvReasonForbidden)
	}

	if req.DryRun {
		existing, err := h.agentCustomEnv(agent)
		if err != nil {
			return fail("read env failed", err)
		}
		planned, err := finishBatchEnvPlan(ctx, h.Queries, agent, planBatchAgentEnv(existing, req.Set, req.Unset), result)
		if err != nil {
			return fail("resolve runtime failed", err)
		}
		return planned
	}

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return fail("begin tx failed", err)
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	locked, err := qtx.GetAgentForUpdate(ctx, agentUUID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return skip(batchEnvReasonNotFound)
		}
		return fail("lock agent failed", err)
	}
	// Re-check against the locked row: ownership or the workspace could have
	// changed between the unlocked read and the lock.
	if locked.WorkspaceID != wsUUID || locked.Kind != "user" {
		return skip(batchEnvReasonNotFound)
	}
	if !canManageAgentEnv(locked, member) {
		return skip(batchEnvReasonForbidden)
	}
	existing, err := h.agentCustomEnv(locked)
	if err != nil {
		return fail("read env failed", err)
	}
	plan := planBatchAgentEnv(existing, req.Set, req.Unset)
	// Keep the runtime lookup on the transaction's connection while holding the row lock.
	planned, err := finishBatchEnvPlan(ctx, qtx, locked, plan, result)
	if err != nil {
		return fail("resolve runtime failed", err)
	}
	result = planned
	if result.Status != batchEnvStatusUpdated {
		return result
	}

	envBytes, err := json.Marshal(plan.merged)
	if err != nil {
		return fail("encode env failed", err)
	}
	envBytes, envSealed, err := h.sealAgentCustomEnv(locked.WorkspaceID, envBytes)
	if err != nil {
		return fail("encrypt env failed", err)
	}
	updated, err := qtx.UpdateAgentCustomEnv(ctx, db.UpdateAgentCustomEnvParams{
		ID:              locked.ID,
		CustomEnv:       envBytes,
		CustomEnvSealed: envSealed,
	})
	if err != nil {
		return fail("update env failed", err)
	}

	// Same audit shape as the single-agent PUT (keys only, never values),
	// plus `batch` so a reader can tell the two entry points apart.
	details, _ := json.Marshal(map[string]any{
		"agent_id":       uuidToString(locked.ID),
		"agent_name":     locked.Name,
		"added_keys":     result.Added,
		"removed_keys":   result.Removed,
		"changed_keys":   result.Overwritten,
		"preserved_keys": []string{},
		"batch":          true,
	})
	if _, err := qtx.CreateActivity(ctx, db.CreateActivityParams{
		ID:          dbid.NewV7(),
		WorkspaceID: locked.WorkspaceID,
		IssueID:     pgtype.UUID{},
		ActorType:   pgtype.Text{String: "member", Valid: true},
		ActorID:     parseUUID(uuidToString(member.UserID)),
		Action:      agentEnvActivityUpdated,
		Details:     details,
	}); err != nil {
		return fail("audit write failed; rolled back", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fail("commit failed", err)
	}

	h.broadcastAgentEnvChange(r, updated, member)
	return result
}

// finishBatchEnvPlan copies the plan into the result and decides the status.
// Managed cloud agents use their remote credentials and refuse custom
// env at run time, so a change that would leave them with any is skipped. When
// the runtime cannot be looked up there is no outcome to report, only the error.
func finishBatchEnvPlan(ctx context.Context, q *db.Queries, agent db.Agent, plan batchEnvPlan, result BatchAgentEnvResult) (BatchAgentEnvResult, error) {
	result.Added = plan.added
	result.Overwritten = plan.overwritten
	result.Removed = plan.removed
	if result.Added == nil {
		result.Added = []string{}
	}
	if result.Overwritten == nil {
		result.Overwritten = []string{}
	}
	if result.Removed == nil {
		result.Removed = []string{}
	}
	if plan.empty() {
		result.Status = batchEnvStatusUnchanged
		return result, nil
	}
	if len(plan.merged) > 0 {
		provider, err := lookupAgentRuntimeProvider(ctx, q, agent)
		if err != nil {
			return BatchAgentEnvResult{}, err
		}
		if isManagedCloudProvider(provider) {
			result.Status = batchEnvStatusSkipped
			result.Reason = batchEnvReasonUnsupportedRuntime
			result.Added, result.Overwritten, result.Removed = []string{}, []string{}, []string{}
			return result, nil
		}
	}
	result.Status = batchEnvStatusUpdated
	return result, nil
}

// broadcastAgentEnvChange tells connected clients to refresh the agent's
// "N variables configured" count. The payload is the redacted agent resource;
// no env value is sent. A failure here only delays that refresh — the change
// itself is committed — so it is logged, not returned.
func (h *Handler) broadcastAgentEnvChange(r *http.Request, updated db.Agent, member db.Member) {
	resp := h.agentToResponse(updated)
	if err := h.attachAgentSkills(r, &resp, updated.ID); err != nil {
		slog.Warn("batch agent env: load skills for broadcast failed",
			"error", err, "agent_id", uuidToString(updated.ID))
		return
	}
	h.publish(protocol.EventAgentStatus, uuidToString(updated.WorkspaceID), "member", uuidToString(member.UserID),
		map[string]any{"agent": broadcastAgentResponse(resp)})
}
