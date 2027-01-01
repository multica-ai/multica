package handler

import (
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Runtime rate limits (MUL-9427). While a task runs, the daemon forwards the
// subscription rate-limit state the agent CLI reports for its account (Claude
// Code's 5-hour / weekly windows, Codex's primary / secondary windows) and the
// server keeps the newest snapshot per runtime. Members who may read the
// runtime see it on the runtime pages.

const (
	maxRateLimitBodyBytes  = 32 << 10
	maxRateLimitWindows    = 16
	maxRateLimitString     = 64
	maxRateLimitPercent    = 1000
	maxRateLimitWindowMins = 366 * 24 * 60
	// rateLimitClockSkew bounds how far in the future a daemon's observation
	// time may sit before it is pulled back to the server clock, so a fast
	// daemon clock cannot pin a snapshot no later report can replace.
	rateLimitClockSkew = 5 * time.Minute
)

var rateLimitWindowKinds = map[string]bool{
	"session":       true,
	"weekly":        true,
	"weekly_opus":   true,
	"weekly_sonnet": true,
	"monthly":       true,
	"other":         true,
}

var rateLimitStatuses = map[string]bool{
	"":         true,
	"allowed":  true,
	"warning":  true,
	"rejected": true,
}

// runtimeRateLimitSnapshot is the stored shape. Decoding into it drops any
// field this server does not know, so the column only holds what readers
// are built for.
type runtimeRateLimitSnapshot struct {
	PlanType   string                   `json:"plan_type,omitempty"`
	Status     string                   `json:"status,omitempty"`
	Windows    []runtimeRateLimitWindow `json:"windows"`
	Credits    *runtimeRateLimitCredits `json:"credits,omitempty"`
	ObservedAt time.Time                `json:"observed_at"`
}

type runtimeRateLimitWindow struct {
	Kind          string     `json:"kind"`
	Label         string     `json:"label,omitempty"`
	UsedPercent   *float64   `json:"used_percent,omitempty"`
	WindowMinutes int64      `json:"window_minutes,omitempty"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
	Status        string     `json:"status,omitempty"`
}

type runtimeRateLimitCredits struct {
	HasCredits bool   `json:"has_credits"`
	Unlimited  bool   `json:"unlimited"`
	Balance    string `json:"balance,omitempty"`
}

// normalize validates a daemon report in place. Windows of a kind this server
// cannot label are dropped rather than rejected, so a newer daemon that learns
// a new window still reports the ones this server understands.
func (s *runtimeRateLimitSnapshot) normalize(now time.Time) bool {
	if s.ObservedAt.IsZero() || len(s.Windows) > maxRateLimitWindows {
		return false
	}
	if len(s.PlanType) > maxRateLimitString || !rateLimitStatuses[s.Status] {
		return false
	}
	if s.Credits != nil && len(s.Credits.Balance) > maxRateLimitString {
		return false
	}
	if s.ObservedAt.After(now.Add(rateLimitClockSkew)) {
		s.ObservedAt = now
	}
	s.ObservedAt = s.ObservedAt.UTC()
	windows := make([]runtimeRateLimitWindow, 0, len(s.Windows))
	for _, w := range s.Windows {
		if !rateLimitWindowKinds[w.Kind] {
			continue
		}
		if !rateLimitStatuses[w.Status] || w.WindowMinutes < 0 || w.WindowMinutes > maxRateLimitWindowMins || len(w.Label) > maxRateLimitString {
			return false
		}
		if w.UsedPercent != nil {
			v := *w.UsedPercent
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > maxRateLimitPercent {
				return false
			}
		}
		if w.ResetsAt != nil {
			reset := w.ResetsAt.UTC()
			w.ResetsAt = &reset
		}
		windows = append(windows, w)
	}
	s.Windows = windows
	return true
}

// publishRuntimeRateLimitsUpdated routes a rate-limit refresh signal strictly
// to members permitted to view rt (matching service.RuntimeAllowsUser):
//   - public runtimes fan out to the workspace scope
//   - private (or non-public) runtimes route only to rt.OwnerID and rt.SharedWith
//     via MemberPrivateUserID so private runtime IDs and timestamps never reach
//     unauthorized workspace members over WebSocket
//   - ownerless runtimes fail closed and drop the broadcast
func (h *Handler) publishRuntimeRateLimitsUpdated(rt db.AgentRuntime) {
	if !rt.OwnerID.Valid {
		return
	}
	wsID := uuidToString(rt.WorkspaceID)
	payload := map[string]any{
		"runtime_id": uuidToString(rt.ID),
	}
	if rt.Visibility == "public" {
		h.publish(protocol.EventRuntimeRateLimitsUpdated, wsID, "system", "", payload)
		return
	}
	seen := make(map[string]struct{}, 1+len(rt.SharedWith))
	send := func(id pgtype.UUID) {
		if !id.Valid {
			return
		}
		uid := uuidToString(id)
		if uid == "" {
			return
		}
		if _, dup := seen[uid]; dup {
			return
		}
		seen[uid] = struct{}{}
		h.Bus.Publish(events.Event{
			Type:                protocol.EventRuntimeRateLimitsUpdated,
			WorkspaceID:         wsID,
			ActorType:           "system",
			Payload:             payload,
			MemberPrivateUserID: uid,
		})
	}
	send(rt.OwnerID)
	for _, recipient := range rt.SharedWith {
		send(recipient)
	}
}

func (h *Handler) storeRuntimeRateLimits(w http.ResponseWriter, r *http.Request, rt db.AgentRuntime, logAttrKey, logAttrVal string) {
	// The daemon may still have the visibility from registration.
	if rt.Provider == "dsh" && !privateDSHRuntime(rt) {
		writeError(w, http.StatusForbidden, "DSH balance requires a private, unshared runtime")
		return
	}
	var req struct {
		RateLimits *runtimeRateLimitSnapshot `json:"rate_limits"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.RateLimits == nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !req.RateLimits.normalize(time.Now()) {
		writeError(w, http.StatusBadRequest, "invalid rate limits")
		return
	}
	stored, err := json.Marshal(req.RateLimits)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode rate limits")
		return
	}
	if err := h.Queries.UpsertRuntimeRateLimit(r.Context(), db.UpsertRuntimeRateLimitParams{
		RuntimeID:   rt.ID,
		WorkspaceID: rt.WorkspaceID,
		Snapshot:    stored,
		ObservedAt:  pgtype.Timestamptz{Time: req.RateLimits.ObservedAt, Valid: true},
	}); err != nil {
		slog.Warn("store runtime rate limits failed", logAttrKey, logAttrVal, "runtime_id", uuidToString(rt.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to store rate limits")
		return
	}
	h.publishRuntimeRateLimitsUpdated(rt)
	w.WriteHeader(http.StatusNoContent)
}

// ReportTaskRateLimits stores the rate-limit snapshot the daemon observed
// while running a task, as the latest state of that task's runtime.
func (h *Handler) ReportTaskRateLimits(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRateLimitBodyBytes)
	task, workspaceID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	if !task.RuntimeID.Valid {
		writeError(w, http.StatusConflict, "task has no runtime")
		return
	}
	rt, err := h.getAgentRuntime(r.Context(), obsmetrics.RuntimeLookupSourceDaemonAPI, task.RuntimeID)
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "runtime not found")
			return
		}
		slog.Warn("load runtime for task rate limits failed", "task_id", uuidToString(task.ID), "runtime_id", uuidToString(task.RuntimeID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to load runtime")
		return
	}
	if uuidToString(rt.WorkspaceID) != workspaceID {
		writeError(w, http.StatusNotFound, "runtime not found")
		return
	}
	h.storeRuntimeRateLimits(w, r, rt, "task_id", uuidToString(task.ID))
}

// ReportRuntimeRateLimits stores a rate-limit snapshot probed directly by the
// daemon for a registered runtime (even when no task is currently running).
func (h *Handler) ReportRuntimeRateLimits(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRateLimitBodyBytes)
	rt, ok := h.requireDaemonRuntimeAccess(w, r, chi.URLParam(r, "runtimeId"))
	if !ok {
		return
	}
	h.storeRuntimeRateLimits(w, r, rt, "daemon_id", rt.DaemonID.String)
}

func privateDSHRuntime(rt db.AgentRuntime) bool {
	return rt.Visibility == "private" && len(rt.SharedWith) == 0 && rt.OwnerID.Valid
}

// Recheck sharing at read time. A runtime may have been shared since the
// daemon registered it, or gone offline while a wallet sample was current.
func visibleRuntimeQuota(rt db.AgentRuntime, member db.Member, observedAt, now time.Time) bool {
	if rt.Provider != "dsh" {
		return true
	}
	return privateDSHRuntime(rt) && rt.OwnerID == member.UserID && agent.FreshDSHBalance(observedAt, now)
}

// ListRuntimeRateLimits returns the latest rate-limit snapshots for every
// runtime in the workspace that the caller is permitted to read. This serves
// the bottom-bar quota popover and runtime list in a single request without
// N+1 polling, while enforcing the exact same per-runtime access gate as
// GetRuntimeRateLimits.
func (h *Handler) ListRuntimeRateLimits(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	member, ok := h.requireWorkspaceMember(w, r, workspaceID, "workspace not found")
	if !ok {
		return
	}
	wsUUID := parseUUID(workspaceID)
	runtimes, err := h.Queries.ListVisibleAgentRuntimes(r.Context(), db.ListVisibleAgentRuntimesParams{
		WorkspaceID: wsUUID,
		OwnerID:     parseUUID(userID),
	})
	if err != nil {
		if writeQueryCancellation(w, r, err) {
			return
		}
		slog.Warn("list runtimes for rate limits failed", "workspace_id", workspaceID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to load rate limits")
		return
	}
	allowed := make(map[string]*db.AgentRuntime, len(runtimes))
	for i := range runtimes {
		rt := &runtimes[i]
		if h.canUseRuntimeForAgent(r, member, *rt) {
			allowed[uuidToString(rt.ID)] = rt
		}
	}
	if len(allowed) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"rate_limits": map[string]json.RawMessage{}})
		return
	}
	rows, err := h.Queries.ListWorkspaceRuntimeRateLimits(r.Context(), wsUUID)
	if err != nil {
		if writeQueryCancellation(w, r, err) {
			return
		}
		slog.Warn("list workspace runtime rate limits failed", "workspace_id", workspaceID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to load rate limits")
		return
	}
	result := make(map[string]json.RawMessage, len(rows))
	now := time.Now()
	for _, row := range rows {
		rid := uuidToString(row.RuntimeID)
		if rt, ok := allowed[rid]; ok && visibleRuntimeQuota(*rt, member, row.ObservedAt.Time, now) {
			result[rid] = json.RawMessage(row.Snapshot)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rate_limits": result})
}

// GetRuntimeRateLimits returns a runtime's latest rate-limit snapshot to a
// member who may read the runtime. A runtime that has not reported one (no
// task yet, an older daemon, an API-key account, or a CLI that reports no
// limits) answers 200 with null so the page can say so without an error.
func (h *Handler) GetRuntimeRateLimits(w http.ResponseWriter, r *http.Request) {
	rt, member, ok := h.requireRuntimeReadAccess(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, chi.URLParam(r, "runtimeId"))
	if !ok {
		return
	}
	row, err := h.Queries.GetRuntimeRateLimit(r.Context(), rt.ID)
	if err != nil {
		if isNotFound(err) {
			writeJSON(w, http.StatusOK, map[string]any{"rate_limits": nil})
			return
		}
		if writeQueryCancellation(w, r, err) {
			return
		}
		slog.Warn("load runtime rate limits failed", "runtime_id", uuidToString(rt.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to load rate limits")
		return
	}
	if !visibleRuntimeQuota(rt, member, row.ObservedAt.Time, time.Now()) {
		writeJSON(w, http.StatusOK, map[string]any{"rate_limits": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": rt.Provider, "rate_limits": json.RawMessage(row.Snapshot)})
}
