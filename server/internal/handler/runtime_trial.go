package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// A runtime trial answers the one question an installed, online runtime leaves
// open: does its agent actually reply (MUL-11767)? Sign-in, quota, network and
// a broken start only show once something runs, so the trial is an ordinary
// chat turn on a hidden system agent. It needs nothing new from the daemon, and
// a failure is classified the way every other run's is.
const (
	runtimeTrialSystemKey = "runtime_trial"
	// A trial still unfinished after this long is reported as failed. Starting
	// another one cancels it.
	runtimeTrialTimeoutSecs = 150

	runtimeTrialInstructions = "This conversation only checks that you can reply. Answer with the single word OK. Do not run commands, call tools or read files."
	runtimeTrialMessage      = "Reply with the single word OK."
)

const (
	runtimeTrialRunning = "running"
	runtimeTrialPassed  = "passed"
	runtimeTrialFailed  = "failed"
)

// RuntimeTrialResponse is the state of the caller's latest trial on a runtime.
type RuntimeTrialResponse struct {
	RuntimeID string `json:"runtime_id"`
	TaskID    string `json:"task_id"`
	// Status is running, passed or failed.
	Status string `json:"status"`
	// Reason is the taskfailure value of a failed trial.
	Reason string `json:"reason,omitempty"`
}

func runtimeTrialToResponse(row db.ListRuntimeTrialsRow) RuntimeTrialResponse {
	resp := RuntimeTrialResponse{
		RuntimeID: uuidToString(row.RuntimeID),
		TaskID:    uuidToString(row.TaskID),
	}
	switch {
	case row.Status == "completed" && row.Replied:
		resp.Status = runtimeTrialPassed
	case row.Status == "completed":
		resp.Status, resp.Reason = runtimeTrialFailed, string(taskfailure.ReasonAgentEmptyOrUnparseableOutput)
	case row.Status == "failed" || row.Status == "cancelled":
		resp.Status, resp.Reason = runtimeTrialFailed, row.FailureReason.String
	case row.Overdue:
		resp.Status, resp.Reason = runtimeTrialFailed, string(taskfailure.ReasonTimeout)
	default:
		resp.Status = runtimeTrialRunning
	}
	return resp
}

func (h *Handler) listRuntimeTrials(ctx context.Context, workspaceID, userID pgtype.UUID) ([]RuntimeTrialResponse, error) {
	rows, err := h.Queries.ListRuntimeTrials(ctx, db.ListRuntimeTrialsParams{
		WorkspaceID: workspaceID, OwnerID: userID, TimeoutSecs: runtimeTrialTimeoutSecs,
	})
	if err != nil {
		return nil, err
	}
	out := make([]RuntimeTrialResponse, len(rows))
	for i, row := range rows {
		out[i] = runtimeTrialToResponse(row)
	}
	return out, nil
}

// ListRuntimeTrials returns the caller's latest trial on each runtime.
func (h *Handler) ListRuntimeTrials(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok || !h.requireProjectWorkbenchEnabled(w, r) {
		return
	}
	trials, err := h.listRuntimeTrials(r.Context(), parseUUID(ctxWorkspaceID(r.Context())), parseUUID(userID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list runtime trials")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trials": trials})
}

// StartRuntimeTrial runs one short turn on the runtime as the caller. A trial
// the caller already has under way there is returned instead of doubled.
func (h *Handler) StartRuntimeTrial(w http.ResponseWriter, r *http.Request) {
	runtimeParam := chi.URLParam(r, "runtimeId")
	// As in RuntimeRestart, hide inaccessible runtimes before refusing machine
	// credentials. Human requests check access under the runtime lock below.
	if isMachineCredentialActor(r) {
		if _, _, ok := h.requireRuntimeReadAccess(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, runtimeParam); ok {
			writeError(w, http.StatusForbidden, humanActorOnlyMessage)
		}
		return
	}

	userID, ok := requireUserID(w, r)
	if !ok || !h.requireProjectWorkbenchEnabled(w, r) {
		return
	}
	ctx := r.Context()
	workspaceID := ctxWorkspaceID(ctx)
	wsUUID, userUUID := parseUUID(workspaceID), parseUUID(userID)
	runtimeID, ok := parseUUIDOrBadRequest(w, runtimeParam, "runtime_id")
	if !ok {
		return
	}
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start the trial")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))",
		"runtime-trial:"+uuidToString(runtimeID)+":"+userID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start the trial")
		return
	}
	if _, err := qtx.LockWorkspaceForChatSessionCreate(ctx, wsUUID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to lock workspace")
		return
	}
	// Held through the insert, as CreateAgentBuilderSession does, so access
	// cannot be withdrawn between the check and the new binding.
	runtime, err := qtx.LockAgentRuntimeForAccessChange(ctx, runtimeID)
	if err != nil || runtime.WorkspaceID != wsUUID {
		writeError(w, http.StatusNotFound, "runtime not found in this workspace")
		return
	}
	if !h.canUseRuntimeForAgent(r, member, runtime) {
		writeError(w, http.StatusForbidden, "this runtime is private; ask its owner to grant you access")
		return
	}
	if runtime.Status != "online" {
		writeErrorCode(w, http.StatusConflict, "runtime_offline", "runtime must be online to try it")
		return
	}

	agent, err := qtx.GetRuntimeTrialAgent(ctx, db.GetRuntimeTrialAgentParams{
		WorkspaceID: wsUUID, OwnerID: userUUID, RuntimeID: runtime.ID,
	})
	existed := err == nil
	if errors.Is(err, pgx.ErrNoRows) {
		agent, err = qtx.CreateAgentBuilder(ctx, db.CreateAgentBuilderParams{
			WorkspaceID:  wsUUID,
			Name:         ".multica-runtime-trial-" + uuid.NewString(),
			RuntimeMode:  runtime.RuntimeMode,
			RuntimeID:    runtime.ID,
			OwnerID:      userUUID,
			Instructions: runtimeTrialInstructions,
			SystemKey:    pgtype.Text{String: runtimeTrialSystemKey, Valid: true},
		})
	}
	if err != nil {
		slog.Warn("runtime trial: prepare agent failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to prepare the trial")
		return
	}
	if existed {
		trials, err := h.listRuntimeTrials(ctx, wsUUID, userUUID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load the trial")
			return
		}
		for _, trial := range trials {
			if trial.RuntimeID == uuidToString(runtime.ID) && trial.Status == runtimeTrialRunning {
				writeJSON(w, http.StatusOK, trial)
				return
			}
		}
	}
	// A new session each time: a failed one must not be resumed.
	session, err := qtx.CreateChatSession(ctx, db.CreateChatSessionParams{
		ID: dbid.NewV7(), WorkspaceID: wsUUID, AgentID: agent.ID, CreatorID: userUUID, Title: "Connection check",
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to prepare the trial")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to prepare the trial")
		return
	}

	if existed {
		if _, err := h.TaskService.CancelTasksForAgent(ctx, agent.ID); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to stop the previous trial")
			return
		}
	}
	sent, err := h.TaskService.SendDirectChatMessage(ctx, session, agent, userUUID, runtimeTrialMessage, nil, "member", userUUID)
	if err != nil {
		slog.Warn("runtime trial: enqueue failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start the trial")
		return
	}
	writeJSON(w, http.StatusCreated, RuntimeTrialResponse{
		RuntimeID: uuidToString(runtime.ID),
		TaskID:    uuidToString(sent.Task.ID),
		Status:    runtimeTrialRunning,
	})
}
