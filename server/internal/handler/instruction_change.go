package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// An agent run's change to an agent's instructions on a machine that asks for
// two-step verification waits for the person behind the run (MUL-12583). The
// rules are in service/instruction_change.go.

const (
	instructionChangeGoneMessage = "this change is no longer waiting for you"

	instructionsChangedCode    = "instructions_changed"
	instructionsChangedMessage = "The agent's instructions changed after this was submitted. Ask for the change to be submitted again."
)

// SubmittedInstructionChangeResponse answers an agent update that was stored
// instead of applied, with 202. Only a client that advertises
// protocol.ClientCapabilityInstructionChangesV1 gets it: an older CLI would
// report the agent as updated.
type SubmittedInstructionChangeResponse struct {
	Status    string `json:"status"`
	Message   string `json:"message"`
	ChangeID  string `json:"change_id"`
	AgentID   string `json:"agent_id"`
	ExpiresAt string `json:"expires_at"`
}

type InstructionChangeResponse struct {
	ID                 string `json:"id"`
	AgentID            string `json:"agent_id"`
	AgentName          string `json:"agent_name"`
	SubmittedByAgentID string `json:"submitted_by_agent_id"`
	Before             string `json:"before"`
	After              string `json:"after"`
	// Outdated: the agent's instructions are no longer Before, so this can
	// only be rejected.
	Outdated  bool   `json:"outdated"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
}

func instructionChangeExpiry(c db.AgentInstructionChange) string {
	return c.CreatedAt.Time.Add(24 * time.Hour).UTC().Format(time.RFC3339)
}

// submitInstructionChange takes over an update in which a run changes the
// instructions of an agent on a protected machine. It returns false, with
// nothing answered, for every other update.
func (h *Handler) submitInstructionChange(w http.ResponseWriter, r *http.Request, agent db.Agent, req UpdateAgentRequest, rawFields map[string]json.RawMessage) (handled bool) {
	if !isTaskTokenRequest(r) || !requestHasClientCapability(r, protocol.ClientCapabilityInstructionChangesV1) ||
		req.Instructions == nil || *req.Instructions == agent.Instructions {
		return false
	}
	protected, ok := h.anyProtectedMachine(w, r, []pgtype.UUID{agent.RuntimeID})
	if !ok || !protected {
		return !ok
	}
	refuse := func(message string) bool {
		writeErrorCode(w, http.StatusForbidden, sessionRequiredCode, message)
		return true
	}
	if len(rawFields) != 1 {
		return refuse("This machine asks for two-step verification. An agent run can only submit new instructions here, for a person to confirm. Send them without other changes.")
	}
	run, ok := taskFromRequestHeader(r, h.Queries)
	person := lentOriginator(run)
	if !ok || !person.Valid {
		return refuse("This machine asks for two-step verification, and there is no person behind this run who could confirm new instructions. Ask someone to change them in the Multica web or desktop app.")
	}
	member, err := h.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID: person, WorkspaceID: agent.WorkspaceID,
	})
	if err != nil && !isNotFound(err) {
		h.runVerificationReadFailed(w, r, err)
		return true
	}
	if err != nil || !canManageAgentEnv(agent, member) {
		return refuse("This machine asks for two-step verification, and the person behind this run cannot manage this agent, so they could not confirm new instructions. Ask the agent's owner or a workspace admin to change them.")
	}
	change, err := h.TaskService.SubmitInstructionChange(r.Context(), agent, run, person, *req.Instructions)
	if err != nil {
		slog.Error("submit instruction change failed", append(logger.RequestAttrs(r), "error", err, "agent_id", uuidToString(agent.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to submit the new instructions")
		return true
	}
	slog.Info("instruction change submitted", append(logger.RequestAttrs(r),
		"agent_id", uuidToString(agent.ID), "change_id", uuidToString(change.ID), "person_id", uuidToString(person))...)
	name := "the person behind this run"
	if user, err := h.Queries.GetUser(r.Context(), person); err == nil {
		name = user.Name
	}
	writeJSON(w, http.StatusAccepted, SubmittedInstructionChangeResponse{
		Status: "waiting_for_confirmation",
		Message: "Not in effect yet: this machine asks for two-step verification, so " + name +
			" has to confirm the new instructions in their Multica Inbox within 24 hours. Until then " + agent.Name +
			" keeps its current instructions. Submitting again replaces this change.",
		ChangeID:  uuidToString(change.ID),
		AgentID:   uuidToString(agent.ID),
		ExpiresAt: instructionChangeExpiry(change),
	})
	return true
}

// loadInstructionChange resolves the change in the URL for the person it waits
// for. It is nobody else's to see.
func (h *Handler) loadInstructionChange(w http.ResponseWriter, r *http.Request) (db.AgentInstructionChange, bool) {
	none := db.AgentInstructionChange{}
	userID, ok := requireUserID(w, r)
	if !ok {
		return none, false
	}
	user, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return none, false
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "change id")
	if !ok {
		return none, false
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, h.resolveWorkspaceID(r), "workspace id")
	if !ok {
		return none, false
	}
	if !h.runVerificationEnabled(r) {
		writeError(w, http.StatusNotFound, instructionChangeGoneMessage)
		return none, false
	}
	change, err := h.Queries.GetInstructionChangeForUser(r.Context(), db.GetInstructionChangeForUserParams{
		ID: id, WorkspaceID: workspaceID, UserID: user,
	})
	if isNotFound(err) {
		writeError(w, http.StatusNotFound, instructionChangeGoneMessage)
		return none, false
	}
	if err != nil {
		h.runVerificationReadFailed(w, r, err)
		return none, false
	}
	return change, true
}

// decideInstructionChange is loadInstructionChange for a decision, which only
// the person makes, signed in as themselves. Otherwise a run holding one of
// their tokens could approve its own change. That does not depend on whether
// the machine is still protected.
func (h *Handler) decideInstructionChange(w http.ResponseWriter, r *http.Request) (db.AgentInstructionChange, bool) {
	change, ok := h.loadInstructionChange(w, r)
	if !ok {
		return change, false
	}
	if isMachineCredentialActor(r) || !service.SessionUserIs(r.Context(), change.UserID) {
		writeErrorCode(w, http.StatusForbidden, sessionRequiredCode, sessionRequiredMessage)
		return change, false
	}
	return change, true
}

// GetInstructionChange — GET /api/instruction-changes/{id}
func (h *Handler) GetInstructionChange(w http.ResponseWriter, r *http.Request) {
	change, ok := h.loadInstructionChange(w, r)
	if !ok {
		return
	}
	agent, ok := h.loadAgentForUser(w, r, uuidToString(change.AgentID))
	if !ok || !h.canManageAgent(w, r, agent) {
		return
	}
	writeJSON(w, http.StatusOK, InstructionChangeResponse{
		ID:                 uuidToString(change.ID),
		AgentID:            uuidToString(agent.ID),
		AgentName:          agent.Name,
		SubmittedByAgentID: uuidToString(change.SubmittedByAgentID),
		Before:             change.BaseInstructions,
		After:              change.Instructions,
		Outdated:           agent.Instructions != change.BaseInstructions,
		CreatedAt:          timestampToString(change.CreatedAt),
		ExpiresAt:          instructionChangeExpiry(change),
	})
}

// ConfirmInstructionChange — POST /api/instruction-changes/{id}/confirm
//
// It takes no text: what was stored is what takes effect. The person must still
// be allowed to manage the agent, and be verified for the machine it is on now.
func (h *Handler) ConfirmInstructionChange(w http.ResponseWriter, r *http.Request) {
	change, ok := h.decideInstructionChange(w, r)
	if !ok {
		return
	}
	agent, ok := h.loadAgentForUser(w, r, uuidToString(change.AgentID))
	if !ok || !h.canManageAgent(w, r, agent) || !h.requireMachineGrant(w, r, agent.RuntimeID) {
		return
	}
	updated, err := h.TaskService.ConfirmInstructionChange(r.Context(), change, agent)
	switch {
	case errors.Is(err, service.ErrInstructionChangeGone):
		writeError(w, http.StatusNotFound, instructionChangeGoneMessage)
		return
	case errors.Is(err, service.ErrInstructionsChanged):
		writeErrorCode(w, http.StatusConflict, instructionsChangedCode, instructionsChangedMessage)
		return
	case errors.Is(err, service.ErrAgentMoved):
		writeError(w, http.StatusConflict, "the agent just moved to another runtime; try again")
		return
	case err != nil:
		slog.Error("confirm instruction change failed", append(logger.RequestAttrs(r), "error", err, "change_id", uuidToString(change.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to save the new instructions")
		return
	}
	slog.Info("instruction change confirmed", append(logger.RequestAttrs(r),
		"agent_id", uuidToString(agent.ID), "change_id", uuidToString(change.ID),
		"submitted_by_agent_id", uuidToString(change.SubmittedByAgentID), "submitted_by_task_id", uuidToString(change.SubmittedByTaskID))...)

	resp := h.agentToResponse(updated)
	err = h.enrichAgentResponseWithTargets(r.Context(), &resp, updated.ID)
	if err == nil {
		err = h.attachAgentSkills(r, &resp, updated.ID)
	}
	if err != nil {
		// Saved. Without the event, other pages show it when they next load.
		slog.Warn("confirm instruction change: load agent for the event failed", append(logger.RequestAttrs(r), "error", err)...)
	} else {
		h.publish(protocol.EventAgentStatus, uuidToString(updated.WorkspaceID), "member", uuidToString(change.UserID),
			map[string]any{"agent": broadcastAgentResponse(resp)})
	}
	w.WriteHeader(http.StatusNoContent)
}

// RejectInstructionChange — POST /api/instruction-changes/{id}/reject
func (h *Handler) RejectInstructionChange(w http.ResponseWriter, r *http.Request) {
	change, ok := h.decideInstructionChange(w, r)
	if !ok {
		return
	}
	if err := h.TaskService.RejectInstructionChange(r.Context(), change.ID); err != nil {
		slog.Error("reject instruction change failed", append(logger.RequestAttrs(r), "error", err, "change_id", uuidToString(change.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to reject the new instructions")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
