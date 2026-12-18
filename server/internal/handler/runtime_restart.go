package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/go-chi/chi/v5"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var restartProfile = regexp.MustCompile(`^([a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127})?$`)
var restartID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func validRestartInstance(i protocol.RestartInstance) bool {
	return restartID.MatchString(i.ID) && restartProfile.MatchString(i.Profile) && i.PID > 0 && i.ActiveTasks >= 0
}

func sameBoot(a, b protocol.RestartInstance) bool {
	return a.ID == b.ID && a.Profile == b.Profile && a.PID == b.PID
}

func restartableCLI(rt db.AgentRuntime) bool {
	var meta struct {
		LaunchedBy string `json:"launched_by"`
	}
	return rt.OwnerID.Valid && rt.RuntimeMode == "local" && rt.Provider != "qoder_cloud" && restartKey(rt) != "" &&
		json.Unmarshal(rt.Metadata, &meta) == nil && (meta.LaunchedBy == "" || meta.LaunchedBy == "cli")
}

// RuntimeRestart serves the machine snapshot, compare-and-create, and cancel.
// Clients echo the boot and last observed operation: a stale dialog, lost
// response or repeated click cannot enqueue a second request.
func (h *Handler) RuntimeRestart(w http.ResponseWriter, r *http.Request) {
	rt, member, ok := h.requireRuntimeReadAccess(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, chi.URLParam(r, "runtimeId"))
	if !ok {
		return
	}
	// Check the actor after runtime visibility so out-of-scope IDs still return 404.
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, humanActorOnlyMessage)
		return
	}
	if member.UserID != rt.OwnerID || !h.requestIsUser(r, rt.OwnerID) || !restartableCLI(rt) {
		writeError(w, http.StatusForbidden, "only the owner of a local CLI daemon can restart it")
		return
	}
	var change restartChange
	cancel := chi.URLParam(r, "restartId")
	if cancel != "" {
		change = func(s *restartSnapshot, rec *restartRecord, now time.Time) error {
			if s.Operation == nil || rec.Op.ID != cancel || rec.Op.Status != "queued" {
				return errRestartConflict
			}
			rec.Op.Status = "cancelled"
			rec.Op.UpdatedAt = now
			return nil
		}
	} else if r.Method == http.MethodPost {
		var req struct {
			InstanceID string `json:"instance_id"`
			PreviousID string `json:"previous_id"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF || !restartID.MatchString(req.InstanceID) {
			writeError(w, http.StatusBadRequest, "invalid restart request")
			return
		}
		active, err := h.UpdateStore.GetActive(r.Context(), updateMachineKey(rt))
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "could not check for updates")
			return
		}
		if active != nil {
			writeError(w, http.StatusConflict, "a CLI update is active")
			return
		}
		change = func(s *restartSnapshot, rec *restartRecord, now time.Time) error {
			if rt.Status != "online" || s.Instance == nil || req.InstanceID != s.Instance.ID ||
				rec.Op.ID != req.PreviousID || rec.Op.Status == "queued" || rec.Op.Status == "restarting" {
				return errRestartConflict
			}
			*rec = restartRecord{
				OwnerID: uuidToString(rt.OwnerID),
				Op: restartOperation{
					ID: randomID(), RuntimeID: uuidToString(rt.ID), WorkspaceID: uuidToString(rt.WorkspaceID),
					Source: *s.Instance, Status: "queued", UpdatedAt: now,
				},
			}
			return nil
		}
	}
	snap, _, err := h.Restarts.access(r.Context(), restartKey(rt), change)
	if err != nil {
		writeRestartError(w, err)
		return
	}
	if change != nil && cancel == "" {
		h.requestDaemonPendingWork(uuidToString(rt.ID), protocol.PendingWorkKindRestart)
	}
	if rt.Status != "online" {
		snap.Instance = nil
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, snap)
}

func writeRestartError(w http.ResponseWriter, err error) {
	if errors.Is(err, errRestartConflict) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeError(w, http.StatusServiceUnavailable, "restart status unavailable")
}

func (h *Handler) ReportRestart(w http.ResponseWriter, r *http.Request) {
	rt, ok := h.requireDaemonRuntimeAccess(w, r, chi.URLParam(r, "runtimeId"))
	if !ok {
		return
	}
	if isMachineCredentialActor(r) || !restartableCLI(rt) {
		writeError(w, http.StatusForbidden, "not a CLI runtime")
		return
	}
	var report protocol.RestartReport
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&report) != nil || !validRestartInstance(report.Instance) {
		writeError(w, http.StatusBadRequest, "invalid restart report")
		return
	}
	id := chi.URLParam(r, "restartId")
	snap, receipt, err := h.Restarts.access(r.Context(), restartKey(rt), restartTransition(uuidToString(rt.ID), id, report))
	if err != nil {
		writeRestartError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.RestartGrant{ID: snap.Operation.ID, Receipt: receipt})
}

func restartTransition(runtimeID, id string, report protocol.RestartReport) restartChange {
	return func(s *restartSnapshot, rec *restartRecord, now time.Time) error {
		op := &rec.Op
		if s.Operation == nil || op.ID != id || op.RuntimeID != runtimeID {
			return errRestartConflict
		}
		switch report.Status {
		case "restarting":
			if op.Status != "queued" || s.Instance == nil || !sameBoot(*s.Instance, op.Source) ||
				!sameBoot(report.Instance, op.Source) || report.Instance.ActiveTasks != 0 {
				return errRestartConflict
			}
			rec.Receipt = randomID()
		case "preflight_failed", "unavailable":
			if op.Status != "queued" || !sameBoot(report.Instance, op.Source) {
				return errRestartConflict
			}
		case "completed":
			if op.Status != "restarting" || rec.Receipt == "" || rec.Receipt != report.Receipt ||
				op.Source.ID == report.Instance.ID || op.Source.Profile != report.Instance.Profile ||
				report.Registration == nil || report.Registration.Registered < 0 {
				return errRestartConflict
			}
			op.Successor = &report.Instance
			op.Registration = report.Registration
			rec.Receipt = ""
		default:
			return errRestartConflict
		}
		op.Status = report.Status
		op.UpdatedAt = now
		return nil
	}
}
