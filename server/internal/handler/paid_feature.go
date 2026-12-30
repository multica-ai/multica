package handler

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/service"
)

// Paid features (MUL-9482).
//
// A paid feature is restricted for a workspace whose plan does not include
// it. The rule is the same for every feature:
//
//   - Existing configuration keeps working. Reads, access checks and anything
//     that runs on the configuration never consult the restriction.
//   - Reducing or removing configuration is never restricted: removing a
//     person, making something public again, deleting.
//   - Adding to it is restricted: creating, adding a person, widening.
//   - Edits that leave the feature's configuration unchanged (renaming, a
//     same-value write-back) are not restricted.
//
// Each feature classifies its own writes and calls requireFeatureAddition
// only for the ones that add. The restriction is commercial, not
// authorization: callers run their normal permission checks first, so a
// caller who could not make the change anyway gets the ordinary 403.
//
// The decision comes from h.Features. Nil, as on a self-hosted deployment
// without Cloud, leaves every feature usable.

const featureLockedCode = "feature_locked"

// featureAdmission is a decided addition to a paid feature. After an admitted
// one, call admitted once the write has committed; it records the attempt and is
// a no-op when nothing needs recording.
type featureAdmission struct {
	attempts service.EntitlementFeatureAttempts
	attempt  service.FeatureAttempt
	record   bool
}

func (a featureAdmission) admitted(ctx context.Context) {
	if a.record {
		a.attempts.Record(ctx, a.attempt)
	}
}

// rejected records an addition that decide refused. The record outlives the
// refused write and uses its own connection, so end any transaction first.
func (a featureAdmission) rejected(ctx context.Context) {
	a.attempts.Record(ctx, a.attempt)
}

// requireFeatureAddition decides whether the caller may add to feature's
// configuration in workspaceID. operation names the addition for the attempt
// record, e.g. "create" or "add_members". Under enforce it records the
// rejection and answers 403 feature_locked; under observe it admits the
// addition and returns an admission to record after the write commits.
func (h *Handler) requireFeatureAddition(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID, feature entitlement.FeatureName, operation string) (featureAdmission, bool) {
	admission, ok := h.paidFeature(r.Context(), workspaceID, feature).addition(r.Context(), operation)
	if !ok {
		writeFeatureLocked(w, feature)
	}
	return admission, ok
}

// paidFeature is one paid feature's decision for one workspace, read ahead of
// the write. A handler that decides whether its write adds only while holding
// row locks reads it first, so it never waits on Cloud under a lock, then
// calls decide on the locked state.
type paidFeature struct {
	attempts service.EntitlementFeatureAttempts
	attempt  service.FeatureAttempt
	// active is false when the feature is off or there is no provider, as on
	// a self-hosted deployment: nothing is restricted or recorded.
	active bool
}

func (h *Handler) paidFeature(ctx context.Context, workspaceID pgtype.UUID, feature entitlement.FeatureName) paidFeature {
	if h.Features == nil || !workspaceID.Valid {
		return paidFeature{}
	}
	decision := h.Features.Feature(ctx, uuid.UUID(workspaceID.Bytes), feature)
	if decision.Action == entitlement.ActionOff {
		return paidFeature{}
	}
	return paidFeature{
		attempts: service.EntitlementFeatureAttempts{Queries: h.Queries, RecordTimeout: h.featureAttemptRecordTimeout},
		attempt:  service.FeatureAttempt{WorkspaceID: workspaceID, Feature: feature, Decision: decision},
		active:   true,
	}
}

// decide judges one write that adds to the feature. ok=false means the addition
// is refused: the caller ends its transaction, calls rejected on the returned
// admission and answers feature_locked. Otherwise the admission records an
// observed addition once the write commits.
func (f paidFeature) decide(operation string) (featureAdmission, bool) {
	if !f.active {
		return featureAdmission{}, true
	}
	admission := featureAdmission{attempts: f.attempts, attempt: f.attempt}
	admission.attempt.Operation = operation
	if admission.attempt.Decision.Restricted() {
		return admission, false
	}
	admission.record = true
	return admission, true
}

// addition is decide for a caller without a transaction: a rejection is already
// recorded.
func (f paidFeature) addition(ctx context.Context, operation string) (featureAdmission, bool) {
	admission, ok := f.decide(operation)
	if !ok {
		admission.rejected(ctx)
		return featureAdmission{}, false
	}
	return admission, true
}

func writeFeatureLocked(w http.ResponseWriter, feature entitlement.FeatureName) {
	writeJSON(w, http.StatusForbidden, map[string]string{
		"error":   "This feature is not included in the workspace's plan. Existing settings keep working; upgrade to add more.",
		"code":    featureLockedCode,
		"feature": string(feature),
	})
}

// WorkspaceFeatureState is what a client may do with one paid feature.
// available covers off and observe, so an observed rollout is invisible to
// users; locked is enforce.
type WorkspaceFeatureState struct {
	State string `json:"state"`
}

const (
	workspaceFeatureAvailable = "available"
	workspaceFeatureLocked    = "locked"
)

type WorkspaceFeaturesResponse struct {
	Features map[string]WorkspaceFeatureState `json:"features"`
	Limits   WorkspaceFeatureLimits           `json:"limits"`
}

// WorkspaceFeatureLimits are numeric plan limits clients render ahead of the
// server applying them. Each is null unless enforced, so an observed rollout
// stays invisible to users.
type WorkspaceFeatureLimits struct {
	// DashboardHistoryDays is how many calendar days back the dashboard can
	// read (dashboard_history.go).
	DashboardHistoryDays *int `json:"dashboard_history_days"`
}

// GetWorkspaceFeatures — GET /api/workspaces/{id}/features
//
// Member-readable: every member sees the same restriction on the shared
// workspace. The response carries only the evaluated state per feature, never
// plan, subscription or policy details. Clients use it to show read-only and
// upgrade states; the server enforces on every write regardless.
func (h *Handler) GetWorkspaceFeatures(w http.ResponseWriter, r *http.Request) {
	wsID := workspaceIDFromURL(r, "id")
	if _, ok := h.requireWorkspaceMember(w, r, wsID, "workspace not found"); !ok {
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, wsID, "workspace id")
	if !ok {
		return
	}
	features := entitlement.Features()
	resp := WorkspaceFeaturesResponse{Features: make(map[string]WorkspaceFeatureState, len(features))}
	for _, feature := range features {
		state := workspaceFeatureAvailable
		if h.Features != nil && h.Features.Feature(r.Context(), uuid.UUID(workspaceID.Bytes), feature).Restricted() {
			state = workspaceFeatureLocked
		}
		resp.Features[string(feature)] = WorkspaceFeatureState{State: state}
	}
	resp.Limits.DashboardHistoryDays = h.dashboardHistoryLimitForClient(r.Context(), wsID)
	writeJSON(w, http.StatusOK, resp)
}
