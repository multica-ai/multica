package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// disconnectManagedCloudRequest carries the active agents the admin was shown as
// losing their runtime. A different live set refuses with the latest list.
type disconnectManagedCloudRequest struct {
	ExpectedActiveAgentIDs []string `json:"expected_active_agent_ids"`
}

// disconnectManagedCloudConnection removes the workspace connection for good:
// the encrypted credentials and the managed runtime go, and agents on that
// runtime are unbound (kept, with their history). Unlike stop, nothing is left
// to resume from.
//
// The bridge is stopped first so no step or dispatch can start, then remote
// sessions are cancelled while the credentials still exist, and only then is
// the connection deleted. A refusal after the stop leaves the connection
// stopped, which is where the admin was headed anyway.
func (h *Handler) disconnectManagedCloudConnection(provider string, w http.ResponseWriter, r *http.Request) {
	name := managedCloudDisplayName(provider)
	ws, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace_id")
	if !ok {
		return
	}
	user, ok := requireUserID(w, r)
	if !ok {
		return
	}
	var req disconnectManagedCloudRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	expected, ok := parseExpectedActiveAgentIDs(req.ExpectedActiveAgentIDs)
	if !ok {
		writeError(w, http.StatusBadRequest, "expected_active_agent_ids must be a list of valid UUIDs")
		return
	}
	wsID := uuidToString(ws)

	if !h.stopManagedCloudForDisconnect(provider, w, r, ws, expected) {
		return
	}
	if err := h.cleanupManagedCloudJournal(r.Context(), provider, wsID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("managed cloud disconnect waiting on remote cleanup", "provider", provider, "workspace_id", wsID, "error", err)
		writeError(w, http.StatusConflict, fmt.Sprintf("%s is stopped and still cancelling remote sessions; retry shortly", name))
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot disconnect %s", name))
		return
	}
	defer tx.Rollback(r.Context())
	if _, err = tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1,19))`, wsID); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot lock %s configuration", name))
		return
	}
	qtx := h.Queries.WithTx(tx)
	targets, refused := h.checkManagedCloudDisconnectPlan(provider, w, r.Context(), tx, ws, expected)
	if refused {
		return
	}
	teardowns := make([]service.RuntimeTeardownResult, 0, len(targets))
	for _, target := range targets {
		runtimeID := target.Runtime.ID
		teardown, err := service.TeardownRuntime(r.Context(), qtx, target, service.RuntimeTeardownOptions{
			CancelNonTerminalTasks:   true,
			DeferAutopilotSettlement: true,
		})
		if err != nil {
			if errors.Is(err, service.ErrRuntimeNotDrained) {
				writeError(w, http.StatusConflict, fmt.Sprintf("%s still has tasks in flight; retry in a moment", name))
				return
			}
			slog.Error("managed cloud disconnect teardown failed", "provider", provider, "runtime_id", uuidToString(runtimeID), "error", err)
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot disconnect %s", name))
			return
		}
		if err := service.DeleteAgentRuntime(r.Context(), qtx, runtimeID); err != nil {
			slog.Error("managed cloud runtime delete failed", "provider", provider, "runtime_id", uuidToString(runtimeID), "error", err)
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot disconnect %s", name))
			return
		}
		teardowns = append(teardowns, teardown)
	}
	tag, err := tx.Exec(r.Context(), `DELETE FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1 AND journal_encrypted=''`, ws, provider)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot disconnect %s", name))
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("%s is stopped and still cancelling remote sessions; retry shortly", name))
		return
	}
	var allCancelled []db.AgentTaskQueue
	for _, teardown := range teardowns {
		allCancelled = append(allCancelled, teardown.CancelledTasks...)
	}
	if err := service.SettleAutopilotRunsForTerminalTasks(r.Context(), qtx, allCancelled...); err != nil {
		slog.Error("managed cloud disconnect: settle cancelled autopilot runs failed", "provider", provider, "error", err)
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot disconnect %s", name))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot disconnect %s", name))
		return
	}

	userID := user
	for i, target := range targets {
		h.NotifyRuntimeGone(uuidToString(target.Runtime.ID))
		h.publishRuntimeTeardown(r.Context(), teardowns[i], wsID, userID)
	}
	slog.Info("managed cloud disconnected", "provider", provider, "workspace_id", wsID, "disconnected_by", userID, "runtimes_removed", len(targets))
	h.getManagedCloudConnection(provider, w, r)
}

// stopManagedCloudForDisconnect disables the connection and revokes the bridge's
// credential, after the same checks as stop plus the confirmed agent plan.
// It reports whether the caller may continue; on false a response was written.
func (h *Handler) stopManagedCloudForDisconnect(provider string, w http.ResponseWriter, r *http.Request, ws pgtype.UUID, expected map[string]struct{}) bool {
	name := managedCloudDisplayName(provider)
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot disconnect %s", name))
		return false
	}
	defer tx.Rollback(r.Context())
	if _, err = tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1,19))`, uuidToString(ws)); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot lock %s configuration", name))
		return false
	}
	var exists, busy bool
	if err := tx.QueryRow(r.Context(), `SELECT true, COALESCE(busy_until>now(),false) FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1`, ws, provider).Scan(&exists, &busy); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("%s is not connected", name))
			return false
		}
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot check %s connection", name))
		return false
	}
	if busy {
		writeError(w, http.StatusConflict, fmt.Sprintf("%s is synchronizing; retry shortly", name))
		return false
	}
	if _, refused := h.checkManagedCloudDisconnectPlan(provider, w, r.Context(), tx, ws, expected); refused {
		return false
	}
	var revokedHash string
	_ = tx.QueryRow(r.Context(), `SELECT d.token_hash FROM daemon_token d JOIN cloud_agent_connection c ON c.token_id=d.id AND c.provider=$2 WHERE c.workspace_id=$1`, ws, provider).Scan(&revokedHash)
	if _, err = tx.Exec(r.Context(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1)`, ws, provider); err != nil {
		writeError(w, http.StatusInternalServerError, "cannot revoke runtime credential")
		return false
	}
	if _, err = tx.Exec(r.Context(), `UPDATE cloud_agent_connection SET enabled=false,revision=revision+1,status='stopped',last_error='' WHERE provider=$2 AND workspace_id=$1`, ws, provider); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot stop %s runtime", name))
		return false
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot stop %s runtime", name))
		return false
	}
	if revokedHash != "" {
		h.DaemonTokenCache.Invalidate(r.Context(), revokedHash)
	}
	return true
}

// checkManagedCloudDisconnectPlan locks this provider’s runtimes and refuses
// while tasks run on them or when their active agents differ from the
// confirmed set. It returns the runtimes to remove.
func (h *Handler) checkManagedCloudDisconnectPlan(provider string, w http.ResponseWriter, ctx context.Context, tx pgx.Tx, ws pgtype.UUID, expected map[string]struct{}) ([]service.RuntimeTeardown, bool) {
	name := managedCloudDisplayName(provider)
	rows, err := tx.Query(ctx, `SELECT id FROM agent_runtime WHERE workspace_id=$1 AND provider=$2 ORDER BY id FOR NO KEY UPDATE`, ws, provider)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot load %s runtime", name))
		return nil, true
	}
	runtimeIDs, err := pgx.CollectRows(rows, pgx.RowTo[pgtype.UUID])
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot load %s runtime", name))
		return nil, true
	}
	qtx := h.Queries.WithTx(tx)
	targets, err := service.LockRuntimeTeardowns(ctx, qtx, runtimeIDs)
	if err != nil {
		if !writeRuntimeTeardownBusy(w, err) {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot lock %s runtime dependencies", name))
		}
		return nil, true
	}
	var active bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent_task_queue t JOIN agent_runtime rt ON rt.id=t.runtime_id WHERE rt.workspace_id=$1 AND rt.provider=$2 AND t.status IN ('running','dispatched'))`, ws, provider).Scan(&active); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot check active %s tasks", name))
		return nil, true
	}
	if active {
		writeError(w, http.StatusConflict, fmt.Sprintf("wait for or cancel active %s tasks before disconnecting", name))
		return nil, true
	}
	var agents []db.Agent
	for _, runtimeID := range runtimeIDs {
		bound, err := qtx.ListActiveAgentsByRuntime(ctx, runtimeID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("cannot check %s agents", name))
			return nil, true
		}
		agents = append(agents, bound...)
	}
	if !activeAgentSetMatches(agents, expected) {
		body := h.runtimeHasActiveAgentsResponse(agents)
		body["code"] = "runtime_delete_plan_changed"
		body["error"] = fmt.Sprintf("the agents on %s changed; please review and confirm again.", name)
		writeJSON(w, http.StatusConflict, body)
		return nil, true
	}
	return targets, false
}

// connectionManagesRuntime reports whether a runtime belongs to a live managed cloud
// connection, whose lifecycle is owned by connect and disconnect rather than
// the generic runtime endpoints.
func connectionManagesRuntime(ctx context.Context, q dbExecutor, rt db.AgentRuntime) (bool, error) {
	provider := rt.Provider
	if !isManagedCloudProvider(provider) {
		return false, nil
	}
	var managed bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1)`, rt.WorkspaceID, provider).Scan(&managed)
	return managed, err
}

// refuseConnectionManagedRuntime writes the refusal for generic runtime mutations
// on a connection-managed runtime and reports whether it did.
func refuseConnectionManagedRuntime(w http.ResponseWriter, ctx context.Context, q dbExecutor, rt db.AgentRuntime, message string) bool {
	managed, err := connectionManagesRuntime(ctx, q, rt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check runtime connection")
		return true
	}
	if !managed {
		return false
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": message,
		"code":  "runtime_managed_by_connection",
	})
	return true
}
