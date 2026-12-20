package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
)

func (h *Handler) reportBacks() *service.ReportBackService {
	return &service.ReportBackService{Tasks: h.TaskService}
}

func reportBackError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrReportBackInput):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrReportBackNotFound):
		writeError(w, http.StatusNotFound, "report not found")
	case errors.Is(err, service.ErrReportBackForbidden), errors.Is(err, service.ErrReportBackWaiterOnly):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrReportBackFinal):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, service.ErrReportBackEnded):
		writeError(w, http.StatusGone, err.Error())
	default:
		slog.Error("report-back failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

// reportBackTask resolves the agent run behind a task-scoped token. The
// middleware stamps X-Task-ID from the token itself, so a client cannot name
// another run.
func (h *Handler) reportBackTask(r *http.Request) (*service.ReportBackCaller, bool) {
	if r.Header.Get("X-Actor-Source") != "task_token" {
		return nil, false
	}
	taskID, err := util.ParseUUID(r.Header.Get("X-Task-ID"))
	if err != nil {
		return nil, true
	}
	task, err := h.Queries.GetAgentTask(r.Context(), taskID)
	if err != nil {
		return nil, true
	}
	return &service.ReportBackCaller{Task: &task}, true
}

// requireReportVisible answers 404 for a report that does not exist in the
// request's workspace or whose delegated issue sits in a project the caller
// cannot see, so a hidden report looks exactly like a missing one.
func (h *Handler) requireReportVisible(w http.ResponseWriter, r *http.Request, reportID pgtype.UUID) bool {
	var workspaceID, issueID pgtype.UUID
	err := h.DB.QueryRow(r.Context(), "SELECT workspace_id, issue_id FROM report_back WHERE id=$1", reportID).Scan(&workspaceID, &issueID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, service.ErrReportBackNotFound.Error())
		return false
	}
	if err != nil {
		slog.Error("report-back lookup failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return false
	}
	ws := util.UUIDToString(workspaceID)
	if requested := h.resolveWorkspaceID(r); requested != "" && requested != ws {
		writeError(w, http.StatusNotFound, service.ErrReportBackNotFound.Error())
		return false
	}
	return h.requireIssueIDVisible(w, r, ws, issueID, http.StatusNotFound, service.ErrReportBackNotFound.Error())
}

// reportBackCaller is the run or the person calling a report-back endpoint.
func (h *Handler) reportBackCaller(w http.ResponseWriter, r *http.Request) (service.ReportBackCaller, pgtype.UUID, bool) {
	workspace, err := util.ParseUUID(h.resolveWorkspaceID(r))
	if err != nil || !workspace.Valid {
		writeError(w, http.StatusBadRequest, "workspace is required")
		return service.ReportBackCaller{}, workspace, false
	}
	if caller, isTask := h.reportBackTask(r); isTask {
		if caller == nil {
			writeError(w, http.StatusForbidden, "this run's task could not be resolved")
			return service.ReportBackCaller{}, workspace, false
		}
		return *caller, workspace, true
	}
	member, err := util.ParseUUID(requestUserID(r))
	if err != nil || !member.Valid {
		writeError(w, http.StatusUnauthorized, "missing user")
		return service.ReportBackCaller{}, workspace, false
	}
	return service.ReportBackCaller{Member: member}, workspace, true
}

// ReportBack is POST /api/report-backs/{reportID}: the delegate's run reports
// progress (stored, wakes nobody) or its final result (wakes the waiting chat
// or issue at once). Only an agent run may call it, and only a run of the
// delegate agent on the delegated issue: the task token says which run it is.
//
//	200 recorded (woke tells whether the waiter was woken)
//	400 bad status or summary
//	403 not a run, or not the delegate's run on the delegated issue
//	404 no such report, or one on an issue the caller cannot see
//	409 the final report was already made
//	410 nobody is waiting any more
func (h *Handler) ReportBack(w http.ResponseWriter, r *http.Request) {
	reportID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "reportID"), "report id")
	if !ok || !h.requireReportVisible(w, r, reportID) {
		return
	}
	caller, isTask := h.reportBackTask(r)
	if !isTask || caller == nil {
		writeError(w, http.StatusForbidden, service.ErrReportBackForbidden.Error())
		return
	}
	var in service.ReportBackInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid report body")
		return
	}
	result, err := h.reportBacks().Report(r.Context(), *caller.Task, reportID, in)
	if err != nil {
		reportBackError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// GetReportBack is GET /api/report-backs/{reportID}, for the waiting side and
// the delegate: the final report, progress notes and the watchdog's log.
func (h *Handler) GetReportBack(w http.ResponseWriter, r *http.Request) {
	reportID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "reportID"), "report id")
	if !ok {
		return
	}
	caller, workspace, ok := h.reportBackCaller(w, r)
	if !ok || !h.requireReportVisible(w, r, reportID) {
		return
	}
	view, err := h.reportBacks().Get(r.Context(), workspace, caller, reportID)
	if err != nil {
		reportBackError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// RearmReportBackWatchdog is POST /api/report-backs/{reportID}/watchdog: the
// waiting side starts the stall watchdog again, for example after a stall
// wake, keeping the same report ID and wait.
func (h *Handler) RearmReportBackWatchdog(w http.ResponseWriter, r *http.Request) {
	reportID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "reportID"), "report id")
	if !ok {
		return
	}
	caller, workspace, ok := h.reportBackCaller(w, r)
	if !ok || !h.requireReportVisible(w, r, reportID) {
		return
	}
	var in service.WatchdogInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid watchdog body")
		return
	}
	view, err := h.reportBacks().RearmWatchdog(r.Context(), workspace, caller, reportID, in)
	if err != nil {
		reportBackError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
