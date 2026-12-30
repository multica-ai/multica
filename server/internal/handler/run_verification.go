package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/logger"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Two-step verification for runs on a machine (MUL-12583). The rules for runs
// are in service/run_verification.go; this file has the machine setting, the
// list of held runs and the step-up check other handlers call.

// SecondFactorHeader carries a SecondFactorRequest as JSON on a request that
// needs one. It is a header, so any request can carry it: a client answers
// second_factor_required by sending the same request again with it.
const SecondFactorHeader = "X-Second-Factor"

const (
	secondFactorRequiredCode   = "second_factor_required"
	sessionRequiredCode        = "session_required"
	sessionRequiredMessage     = "This machine asks for two-step verification. Do this in the Multica web or desktop app, signed in as yourself."
	secondFactorMissingMessage = "This machine asks for two-step verification. Update Multica, or use the web app."

	minVerificationWindow = 5 * time.Minute
	maxVerificationWindow = 24 * time.Hour
	maxReleaseTasks       = 200
)

type RunVerificationMachine struct {
	RuntimeID     string `json:"runtime_id"`
	WindowSeconds int32  `json:"window_seconds"`
	// VerifiedUntil is when the viewer's own verification for the machine
	// ends; absent when there is none.
	VerifiedUntil *string `json:"verified_until"`
}

type HeldRunResponse struct {
	TaskID          string  `json:"task_id"`
	AgentID         string  `json:"agent_id"`
	RuntimeID       string  `json:"runtime_id"`
	IssueID         *string `json:"issue_id"`
	IssueIdentifier string  `json:"issue_identifier"`
	IssueTitle      string  `json:"issue_title"`
	ChatSessionID   *string `json:"chat_session_id"`
	DocID           *string `json:"doc_id"`
	Autopilot       bool    `json:"autopilot"`
	Summary         string  `json:"summary"`
	CreatedAt       string  `json:"created_at"`
	ExpiresAt       string  `json:"expires_at"`
}

type RunVerificationResponse struct {
	Available bool                     `json:"available"`
	Machines  []RunVerificationMachine `json:"machines"`
	// HeldRuns are the viewer's own: nobody else can release them.
	HeldRuns []HeldRunResponse `json:"held_runs"`
}

func (h *Handler) runVerificationEnabled(r *http.Request) bool {
	return featureflags.TwoFactorRunsEnabled(r.Context(), h.FeatureFlags)
}

// GetRunVerification — GET /api/run-verification
func (h *Handler) GetRunVerification(w http.ResponseWriter, r *http.Request) {
	resp := RunVerificationResponse{Machines: []RunVerificationMachine{}, HeldRuns: []HeldRunResponse{}}
	if !h.runVerificationEnabled(r) {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	resp.Available = true
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.requireWorkspaceMember(w, r, workspaceID, "workspace not found")
	if !ok {
		return
	}
	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return
	}
	policies, err := h.Queries.ListMachinePoliciesForWorkspace(r.Context(), member.WorkspaceID)
	if err != nil {
		h.runVerificationReadFailed(w, r, err)
		return
	}
	grants, err := h.Queries.ListActiveMachineGrants(r.Context(), db.ListActiveMachineGrantsParams{UserID: member.UserID})
	if err != nil {
		h.runVerificationReadFailed(w, r, err)
		return
	}
	for _, p := range policies {
		machine := RunVerificationMachine{RuntimeID: uuidToString(p.RuntimeID), WindowSeconds: p.WindowSeconds}
		for _, g := range grants {
			if g.OwnerID == p.OwnerID && g.TargetID == p.TargetID {
				machine.VerifiedUntil = timestampToPtr(g.ValidUntil)
				break
			}
		}
		resp.Machines = append(resp.Machines, machine)
	}
	held, err := h.Queries.ListHeldTasksForUser(r.Context(), db.ListHeldTasksForUserParams{
		WorkspaceID: member.WorkspaceID, UserID: member.UserID,
	})
	if err != nil {
		h.runVerificationReadFailed(w, r, err)
		return
	}
	var prefix string
	if len(held) > 0 {
		prefix = h.getIssuePrefix(r.Context(), member.WorkspaceID)
	}
	for _, t := range held {
		run := HeldRunResponse{
			TaskID:        uuidToString(t.ID),
			AgentID:       uuidToString(t.AgentID),
			RuntimeID:     uuidToString(t.RuntimeID),
			IssueID:       uuidToPtr(t.IssueID),
			ChatSessionID: uuidToPtr(t.ChatSessionID),
			DocID:         uuidToPtr(t.DocID),
			Autopilot:     t.AutopilotRunID.Valid,
			Summary:       t.TriggerSummary,
			CreatedAt:     timestampToString(t.CreatedAt),
			ExpiresAt:     timestampToString(t.ExpiresAt),
		}
		if t.IssueID.Valid {
			run.IssueIdentifier = prefix + "-" + strconv.Itoa(int(t.IssueNumber))
			run.IssueTitle = t.IssueTitle
		}
		if t.IssueID.Valid && !hidden.CanSeeProject(t.ProjectID) {
			// They left the project since: the run can still be cancelled, but
			// says nothing about the issue.
			run.IssueID, run.IssueIdentifier, run.IssueTitle, run.Summary = nil, "", "", ""
		}
		resp.HeldRuns = append(resp.HeldRuns, run)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) runVerificationReadFailed(w http.ResponseWriter, r *http.Request, err error) {
	slog.Warn("read run verification failed", append(logger.RequestAttrs(r), "error", err)...)
	writeError(w, http.StatusInternalServerError, "failed to read two-step verification for runs")
}

type setRunVerificationRequest struct {
	// WindowSeconds is how long one verification lasts; null turns it off.
	WindowSeconds *int32 `json:"window_seconds"`
}

// SetRunVerification — PUT /api/runtimes/{runtimeId}/run-verification
//
// The setting is the machine's, in every workspace it is in, so only its owner
// changes it, and every change takes a fresh second factor.
func (h *Handler) SetRunVerification(w http.ResponseWriter, r *http.Request) {
	rt, _, ok := h.loadRuntimeForRequest(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, chi.URLParam(r, "runtimeId"))
	if !ok {
		return
	}
	if !h.runVerificationEnabled(r) {
		writeFeatureDisabled(w, "run_verification_not_available", "two-step verification for runs is not available on this server")
		return
	}
	if !rt.OwnerID.Valid || requestUserID(r) != uuidToString(rt.OwnerID) {
		writeError(w, http.StatusForbidden, "only the machine's owner can change its two-step verification")
		return
	}
	var req setRunVerificationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.WindowSeconds != nil {
		if window := time.Duration(*req.WindowSeconds) * time.Second; window < minVerificationWindow || window > maxVerificationWindow {
			writeError(w, http.StatusBadRequest, "window_seconds must be between 300 and 86400")
			return
		}
	}
	user, _, _, ok := h.requireSecondFactor(w, r)
	if !ok {
		return
	}
	machine, err := h.Queries.GetMachineForRuntime(r.Context(), rt.ID)
	if err == nil {
		if req.WindowSeconds != nil {
			_, err = h.Queries.SetMachinePolicy(r.Context(), db.SetMachinePolicyParams{
				OwnerID: machine.OwnerID, TargetID: machine.TargetID, WindowSeconds: *req.WindowSeconds, ChangedBy: user.ID,
			})
		} else {
			err = h.turnOffRunVerification(r, user, machine)
		}
	}
	if err != nil {
		slog.Error("set run verification failed", append(logger.RequestAttrs(r), "error", err, "runtime_id", uuidToString(rt.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to save two-step verification")
		return
	}
	h.publish(protocol.EventDaemonRegister, uuidToString(rt.WorkspaceID), "member", uuidToString(user.ID), map[string]any{"action": "update"})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) turnOffRunVerification(r *http.Request, user db.User, machine db.GetMachineForRuntimeRow) error {
	off, err := h.Queries.DeleteMachinePolicy(r.Context(), db.DeleteMachinePolicyParams{
		OwnerID: machine.OwnerID, TargetID: machine.TargetID, ChangedBy: user.ID,
	})
	if err != nil || off == 0 {
		return err
	}
	h.notifyTwoFactor(user, service.TwoFactorRunsDisabled, 0)
	held, err := h.Queries.ListHeldTasksOnMachine(r.Context(), db.ListHeldTasksOnMachineParams{
		OwnerID: machine.OwnerID, TargetID: machine.TargetID,
	})
	if err == nil {
		err = h.TaskService.RecheckHeldRuns(r.Context(), held)
	}
	if err != nil {
		// The setting is off. A run left waiting can still be released by its
		// person, and otherwise ends after a day.
		slog.Warn("requeue held runs failed", append(logger.RequestAttrs(r), "error", err)...)
	}
	return nil
}

// EndRunVerification — DELETE /api/runtimes/{runtimeId}/run-verification/grant
//
// Ends the caller's own verification for the machine before its time.
func (h *Handler) EndRunVerification(w http.ResponseWriter, r *http.Request) {
	rt, member, ok := h.loadRuntimeForRequest(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, chi.URLParam(r, "runtimeId"))
	if !ok {
		return
	}
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, humanActorOnlyMessage)
		return
	}
	machine, err := h.Queries.GetMachineForRuntime(r.Context(), rt.ID)
	if isNotFound(err) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err == nil {
		_, err = h.Queries.RevokeMachineGrants(r.Context(), db.RevokeMachineGrantsParams{
			UserID: member.UserID, OwnerID: machine.OwnerID, TargetID: machine.TargetID,
		})
	}
	if err != nil {
		slog.Warn("end run verification failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to end the verification")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type releaseHeldRunsRequest struct {
	TaskIDs []string `json:"task_ids"`
}

type ReleaseHeldRunsResponse struct {
	ReleasedTaskIDs []string `json:"released_task_ids"`
}

// ReleaseHeldRuns — POST /api/run-verification/release
//
// Releases runs held for the caller. It names them one by one, so nothing the
// person did not see is released. Each machine they wait on needs a valid
// verification; one second factor with the request verifies for all of them.
func (h *Handler) ReleaseHeldRuns(w http.ResponseWriter, r *http.Request) {
	member, ok := h.requireWorkspaceMember(w, r, h.resolveWorkspaceID(r), "workspace not found")
	if !ok {
		return
	}
	var req releaseHeldRunsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.TaskIDs) == 0 || len(req.TaskIDs) > maxReleaseTasks {
		writeError(w, http.StatusBadRequest, "task_ids must name between 1 and 200 runs")
		return
	}
	wanted, ok := parseUUIDSliceOrBadRequest(w, req.TaskIDs, "task_ids")
	if !ok {
		return
	}
	held, err := h.Queries.ListHeldTasksForUser(r.Context(), db.ListHeldTasksForUserParams{
		WorkspaceID: member.WorkspaceID, UserID: member.UserID,
	})
	if err != nil {
		h.runVerificationReadFailed(w, r, err)
		return
	}
	// Runs by the runtime they wait on. What is no longer held is left out.
	byRuntime := map[pgtype.UUID][]pgtype.UUID{}
	var runtimeIDs []pgtype.UUID
	for _, t := range held {
		if !slices.Contains(wanted, t.ID) {
			continue
		}
		if _, seen := byRuntime[t.RuntimeID]; !seen {
			runtimeIDs = append(runtimeIDs, t.RuntimeID)
		}
		byRuntime[t.RuntimeID] = append(byRuntime[t.RuntimeID], t.ID)
	}
	grants, ok := h.machineGrants(w, r, runtimeIDs)
	if !ok {
		return
	}
	resp := ReleaseHeldRunsResponse{ReleasedTaskIDs: []string{}}
	for _, runtimeID := range runtimeIDs {
		grantID, protected := grants[runtimeID]
		if !protected {
			// The machine stopped asking for it: let the current rules decide.
			if err := h.TaskService.RecheckHeldRuns(r.Context(), byRuntime[runtimeID]); err != nil {
				h.releaseFailed(w, r, err)
				return
			}
			for _, id := range byRuntime[runtimeID] {
				resp.ReleasedTaskIDs = append(resp.ReleasedTaskIDs, uuidToString(id))
			}
			continue
		}
		released, err := h.TaskService.ReleaseRuns(r.Context(), grantID, byRuntime[runtimeID])
		if err != nil {
			h.releaseFailed(w, r, err)
			return
		}
		for _, t := range released {
			resp.ReleasedTaskIDs = append(resp.ReleasedTaskIDs, uuidToString(t.ID))
		}
	}
	archived, err := h.Queries.ArchiveRunVerificationNotices(r.Context(), db.ArchiveRunVerificationNoticesParams{
		WorkspaceID: member.WorkspaceID, UserID: member.UserID,
	})
	if err != nil {
		slog.Warn("run verification: archiving inbox notices failed", append(logger.RequestAttrs(r), "error", err)...)
	} else if archived > 0 {
		userID := uuidToString(member.UserID)
		h.publish(protocol.EventInboxBatchArchived, uuidToString(member.WorkspaceID), "member", userID, map[string]any{
			"recipient_id": userID,
			"count":        archived,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) releaseFailed(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("release held runs failed", append(logger.RequestAttrs(r), "error", err)...)
	writeError(w, http.StatusInternalServerError, "failed to start the runs")
}

// requireSecondFactor checks the second factor the request carries. It answers
// the request and returns false when there is none, or it is not accepted.
//
// Recovery codes are for getting back into an account, not for everyday
// approval, and are refused.
func (h *Handler) requireSecondFactor(w http.ResponseWriter, r *http.Request) (db.User, twoFactorPeriod, string, bool) {
	fail := func() (db.User, twoFactorPeriod, string, bool) { return db.User{}, twoFactorPeriod{}, "", false }
	userID, ok := requireUserID(w, r)
	if !ok {
		return fail()
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return fail()
	}
	if isMachineCredentialActor(r) || !service.SessionUserIs(r.Context(), user.ID) {
		writeErrorCode(w, http.StatusForbidden, sessionRequiredCode, sessionRequiredMessage)
		return fail()
	}
	raw := r.Header.Get(SecondFactorHeader)
	if raw == "" {
		writeErrorCode(w, http.StatusForbidden, secondFactorRequiredCode, secondFactorMissingMessage)
		return fail()
	}
	var proof SecondFactorRequest
	if err := json.Unmarshal([]byte(raw), &proof); err != nil || !proof.complete() || proof.Method == twoFactorMethodRecoveryCode {
		writeError(w, http.StatusBadRequest, "a passkey or an authenticator code is required")
		return fail()
	}
	period, ok := h.checkSecondFactor(w, r, user, proof)
	if !ok {
		return fail()
	}
	return user, period, proof.Method, true
}

// requireSecondFactorOnProtected asks for a fresh second factor when any of
// these runtimes is on a protected machine. It guards settings that decide
// what later runs do there.
func (h *Handler) requireSecondFactorOnProtected(w http.ResponseWriter, r *http.Request, runtimeIDs ...pgtype.UUID) bool {
	protected, ok := h.anyProtectedMachine(w, r, runtimeIDs)
	if !ok || !protected {
		return ok
	}
	_, _, _, ok = h.requireSecondFactor(w, r)
	return ok
}

func (h *Handler) anyProtectedMachine(w http.ResponseWriter, r *http.Request, runtimeIDs []pgtype.UUID) (protected, ok bool) {
	if len(runtimeIDs) == 0 || !h.runVerificationEnabled(r) {
		return false, true
	}
	protected, err := h.Queries.IsAnyRuntimeProtected(r.Context(), runtimeIDs)
	if err != nil {
		h.runVerificationReadFailed(w, r, err)
		return false, false
	}
	return protected, true
}

// requireSecondFactorForAgentUpdate guards the settings in an agent update that
// decide what its runs do on the machine it will be on, and moving it onto that
// machine. It compares with what is stored: older clients send every field.
func (h *Handler) requireSecondFactorForAgentUpdate(w http.ResponseWriter, r *http.Request, existing db.Agent, targetRuntimeID pgtype.UUID, req UpdateAgentRequest, mcpConfig json.RawMessage, mcpConfigSent bool) bool {
	protected, ok := h.anyProtectedMachine(w, r, []pgtype.UUID{targetRuntimeID})
	if !ok || !protected {
		return ok
	}
	changed := req.Instructions != nil && *req.Instructions != existing.Instructions
	if req.RuntimeConfig != nil {
		config, _ := json.Marshal(req.RuntimeConfig)
		changed = changed || !sameJSON(config, existing.RuntimeConfig)
	}
	if req.CustomArgs != nil {
		stored, err := h.agentCustomArgs(existing)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read existing custom_args")
			return false
		}
		changed = changed || !slices.Equal(*req.CustomArgs, stored)
	}
	if mcpConfigSent {
		stored, err := h.agentMcpConfig(existing)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read existing mcp_config")
			return false
		}
		changed = changed || !sameJSON(mcpConfig, stored)
	}
	if !changed && targetRuntimeID != existing.RuntimeID {
		to, err := h.Queries.GetMachineForRuntime(r.Context(), targetRuntimeID)
		var from db.GetMachineForRuntimeRow
		if err == nil && existing.RuntimeID.Valid {
			from, err = h.Queries.GetMachineForRuntime(r.Context(), existing.RuntimeID)
			if isNotFound(err) {
				err = nil
			}
		}
		if err != nil {
			h.runVerificationReadFailed(w, r, err)
			return false
		}
		changed = from != to
	}
	if !changed {
		return true
	}
	_, _, _, ok = h.requireSecondFactor(w, r)
	return ok
}

// sameJSON compares two documents by value. An empty one equals null.
func sameJSON(a, b []byte) bool {
	var x, y any
	if len(a) > 0 && json.Unmarshal(a, &x) != nil {
		return false
	}
	if len(b) > 0 && json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// requireSecondFactorForProfile guards a custom runtime profile, which names
// the command a machine runs. profileID is unset for a new one; daemonID is the
// machine it is being bound to, if any.
func (h *Handler) requireSecondFactorForProfile(w http.ResponseWriter, r *http.Request, workspaceID, profileID pgtype.UUID, daemonID pgtype.Text) bool {
	if !h.runVerificationEnabled(r) {
		return true
	}
	runtimeIDs, err := h.Queries.ListRuntimeIDsForProfile(r.Context(), db.ListRuntimeIDsForProfileParams{
		WorkspaceID: workspaceID, ProfileID: profileID, DaemonID: daemonID,
	})
	if err != nil {
		h.runVerificationReadFailed(w, r, err)
		return false
	}
	return h.requireSecondFactorOnProtected(w, r, runtimeIDs...)
}

// requireMachineGrant admits a person's own action on a machine: anything when
// the machine is not protected, otherwise a valid verification, or a second
// factor with this request, which starts one.
func (h *Handler) requireMachineGrant(w http.ResponseWriter, r *http.Request, runtimeID pgtype.UUID) bool {
	_, ok := h.machineGrants(w, r, []pgtype.UUID{runtimeID})
	return ok
}

// machineGrants returns the caller's grant for each protected runtime, and
// starts the missing ones from the second factor the request carries. A
// runtime left out of the result is not protected.
func (h *Handler) machineGrants(w http.ResponseWriter, r *http.Request, runtimeIDs []pgtype.UUID) (map[pgtype.UUID]pgtype.UUID, bool) {
	grants := map[pgtype.UUID]pgtype.UUID{}
	if !h.runVerificationEnabled(r) {
		return grants, true
	}
	policies := map[pgtype.UUID]db.TwoFactorPolicy{}
	for _, id := range runtimeIDs {
		policy, err := h.Queries.GetMachinePolicyForRuntime(r.Context(), id)
		if isNotFound(err) {
			continue
		}
		if err != nil {
			h.runVerificationReadFailed(w, r, err)
			return nil, false
		}
		policies[id] = policy
	}
	if len(policies) == 0 {
		return grants, true
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return nil, false
	}
	user, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return nil, false
	}
	find := func() (missing []db.TwoFactorPolicy, err error) {
		active, err := h.Queries.ListActiveMachineGrants(r.Context(), db.ListActiveMachineGrantsParams{UserID: user})
		if err != nil {
			return nil, err
		}
		for id, policy := range policies {
			i := slices.IndexFunc(active, func(g db.ListActiveMachineGrantsRow) bool {
				return g.OwnerID == policy.OwnerID && g.TargetID == policy.TargetID
			})
			if i >= 0 {
				grants[id] = active[i].ID
			} else if !slices.ContainsFunc(missing, func(p db.TwoFactorPolicy) bool {
				return p.OwnerID == policy.OwnerID && p.TargetID == policy.TargetID
			}) {
				missing = append(missing, policy)
			}
		}
		return missing, nil
	}
	missing, err := find()
	if err != nil {
		h.runVerificationReadFailed(w, r, err)
		return nil, false
	}
	if len(missing) == 0 {
		// A grant covers what its person does in a session, not their tokens.
		if isMachineCredentialActor(r) || !service.SessionUserIs(r.Context(), user) {
			writeErrorCode(w, http.StatusForbidden, sessionRequiredCode, sessionRequiredMessage)
			return nil, false
		}
		return grants, true
	}
	verified, period, method, ok := h.requireSecondFactor(w, r)
	if !ok {
		return nil, false
	}
	for _, policy := range missing {
		_, err := h.Queries.CreateMachineGrant(r.Context(), db.CreateMachineGrantParams{
			UserID: verified.ID, PeriodID: period.id, Method: method, OwnerID: policy.OwnerID, TargetID: policy.TargetID,
		})
		if err != nil && !isNotFound(err) {
			slog.Error("start run verification failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to save the verification")
			return nil, false
		}
	}
	missing, err = find()
	if err == nil && len(missing) > 0 {
		err = errors.New("verification did not start")
	}
	if err != nil {
		h.runVerificationReadFailed(w, r, err)
		return nil, false
	}
	return grants, true
}
