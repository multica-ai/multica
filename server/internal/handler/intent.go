package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Intents are the outcomes a workspace works toward. Each issue belongs to at
// most one intent, and a sub-issue with no intent of its own inherits its
// nearest ancestor's. The war table (intent_war_table.go) reads them back as
// one live map of where every outcome stands. Everything here sits behind the
// intents_v1 feature flag.

const (
	maxIntentTitleLen   = 200
	maxIntentMeasureLen = 2000
)

var validIntentStatuses = map[string]bool{
	"on_track": true,
	"at_risk":  true,
	"stuck":    true,
	"met":      true,
	"paused":   true,
}

type IntentResponse struct {
	ID              string  `json:"id"`
	WorkspaceID     string  `json:"workspace_id"`
	Title           string  `json:"title"`
	Measure         string  `json:"measure"`
	Status          string  `json:"status"`
	StatusChangedAt string  `json:"status_changed_at"`
	OwnerID         *string `json:"owner_id"`
	TargetDate      *string `json:"target_date"`
	ParentIntentID  *string `json:"parent_intent_id"`
	Position        float64 `json:"position"`
	CreatedByType   string  `json:"created_by_type"`
	CreatedByID     string  `json:"created_by_id"`
	CreatedAt       string  `json:"created_at"`
	UpdatedAt       string  `json:"updated_at"`
}

func intentToResponse(i db.Intent) IntentResponse {
	return IntentResponse{
		ID:              uuidToString(i.ID),
		WorkspaceID:     uuidToString(i.WorkspaceID),
		Title:           i.Title,
		Measure:         i.Measure,
		Status:          i.Status,
		StatusChangedAt: timestampToString(i.StatusChangedAt),
		OwnerID:         uuidToPtr(i.OwnerID),
		TargetDate:      dateToPtr(i.TargetDate),
		ParentIntentID:  uuidToPtr(i.ParentIntentID),
		Position:        i.Position,
		CreatedByType:   i.CreatedByType,
		CreatedByID:     uuidToString(i.CreatedByID),
		CreatedAt:       timestampToString(i.CreatedAt),
		UpdatedAt:       timestampToString(i.UpdatedAt),
	}
}

type IssueIntentResponse struct {
	IntentID             *string `json:"intent_id"`
	Explicit             bool    `json:"explicit"`
	InheritedFromIssueID *string `json:"inherited_from_issue_id"`
}

func (h *Handler) requireIntentsV1(w http.ResponseWriter, r *http.Request) bool {
	if featureflags.IntentsV1Enabled(r.Context(), h.FeatureFlags) {
		return true
	}
	// A hidden feature looks like a missing route, so clients that probe it
	// see the same answer as on a server that predates it.
	writeError(w, http.StatusNotFound, "not found")
	return false
}

// requireIntentWriter refuses guests: they see shared projects, not the
// workspace's outcomes.
func requireIntentWriter(w http.ResponseWriter, r *http.Request) bool {
	if m, ok := ctxMember(r.Context()); ok && projectaccess.IsGuestRole(m.Role) {
		writeError(w, http.StatusForbidden, "guests cannot change intents")
		return false
	}
	return true
}

func validateIntentTitle(raw string) (string, error) {
	title := strings.TrimSpace(sanitizeNullBytes(raw))
	if title == "" {
		return "", errors.New("title is required")
	}
	if strings.ContainsAny(title, "\r\n") {
		return "", errors.New("title must be one line")
	}
	if utf8.RuneCountInString(title) > maxIntentTitleLen {
		return "", errors.New("title must be 200 characters or fewer")
	}
	return title, nil
}

func validateIntentMeasure(raw string) (string, error) {
	measure := strings.TrimSpace(sanitizeNullBytes(raw))
	if utf8.RuneCountInString(measure) > maxIntentMeasureLen {
		return "", errors.New("measure must be 2000 characters or fewer")
	}
	return measure, nil
}

func validateIntentStatus(raw string) (string, error) {
	status := strings.TrimSpace(raw)
	if !validIntentStatuses[status] {
		return "", errors.New("status must be one of on_track, at_risk, stuck, met, paused")
	}
	return status, nil
}

// intentOwner checks that an owner id names a member of the workspace.
func (h *Handler) intentOwner(r *http.Request, workspaceID pgtype.UUID, raw string) (pgtype.UUID, int, string) {
	id, err := util.ParseUUID(strings.TrimSpace(raw))
	if err != nil {
		return pgtype.UUID{}, http.StatusBadRequest, "owner_id must be a UUID"
	}
	if _, err := h.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID: id, WorkspaceID: workspaceID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, http.StatusBadRequest, "owner_id does not refer to a member of this workspace"
		}
		return pgtype.UUID{}, http.StatusInternalServerError, "failed to check the owner"
	}
	return id, 0, ""
}

// intentParent checks that a parent id names an intent of the workspace and,
// when self is valid, that the parent is neither self nor below it.
func (h *Handler) intentParent(r *http.Request, workspaceID pgtype.UUID, self pgtype.UUID, raw string) (pgtype.UUID, int, string) {
	id, err := util.ParseUUID(strings.TrimSpace(raw))
	if err != nil {
		return pgtype.UUID{}, http.StatusBadRequest, "parent_intent_id must be a UUID"
	}
	if self.Valid && id == self {
		return pgtype.UUID{}, http.StatusBadRequest, "an intent cannot be its own parent"
	}
	if _, err := h.Queries.GetIntent(r.Context(), db.GetIntentParams{ID: id, WorkspaceID: workspaceID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, http.StatusBadRequest, "parent intent not found"
		}
		return pgtype.UUID{}, http.StatusInternalServerError, "failed to check the parent intent"
	}
	if self.Valid {
		ancestors, err := h.Queries.ListIntentAncestorIDs(r.Context(), db.ListIntentAncestorIDsParams{ID: id, WorkspaceID: workspaceID})
		if err != nil {
			return pgtype.UUID{}, http.StatusInternalServerError, "failed to check the parent intent"
		}
		for _, a := range ancestors {
			if a == self {
				return pgtype.UUID{}, http.StatusBadRequest, "that parent would put the intent inside itself"
			}
		}
	}
	return id, 0, ""
}

func (h *Handler) loadIntent(w http.ResponseWriter, r *http.Request, workspaceID string) (db.Intent, bool) {
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "intent id")
	if !ok {
		return db.Intent{}, false
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return db.Intent{}, false
	}
	intent, err := h.Queries.GetIntent(r.Context(), db.GetIntentParams{ID: id, WorkspaceID: wsUUID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "intent not found")
			return db.Intent{}, false
		}
		slog.Warn("GetIntent failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to get intent")
		return db.Intent{}, false
	}
	return intent, true
}

func (h *Handler) ListIntents(w http.ResponseWriter, r *http.Request) {
	if !h.requireIntentsV1(w, r) {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, h.resolveWorkspaceID(r), "workspace id")
	if !ok {
		return
	}
	intents, err := h.Queries.ListIntents(r.Context(), wsUUID)
	if err != nil {
		slog.Warn("ListIntents failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to list intents")
		return
	}
	resp := make([]IntentResponse, len(intents))
	for i, it := range intents {
		resp[i] = intentToResponse(it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"intents": resp, "total": len(resp)})
}

func (h *Handler) GetIntent(w http.ResponseWriter, r *http.Request) {
	if !h.requireIntentsV1(w, r) {
		return
	}
	intent, ok := h.loadIntent(w, r, h.resolveWorkspaceID(r))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, intentToResponse(intent))
}

type CreateIntentRequest struct {
	Title          string  `json:"title"`
	Measure        string  `json:"measure"`
	Status         string  `json:"status"`
	OwnerID        *string `json:"owner_id"`
	TargetDate     *string `json:"target_date"`
	ParentIntentID *string `json:"parent_intent_id"`
}

func (h *Handler) CreateIntent(w http.ResponseWriter, r *http.Request) {
	if !h.requireIntentsV1(w, r) || !requireIntentWriter(w, r) {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	var req CreateIntentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	title, err := validateIntentTitle(req.Title)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	measure, err := validateIntentMeasure(req.Measure)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	status := "on_track"
	if strings.TrimSpace(req.Status) != "" {
		if status, err = validateIntentStatus(req.Status); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	params := db.CreateIntentParams{WorkspaceID: wsUUID, Title: title, Measure: measure, Status: status}
	if req.OwnerID != nil && strings.TrimSpace(*req.OwnerID) != "" {
		owner, code, msg := h.intentOwner(r, wsUUID, *req.OwnerID)
		if code != 0 {
			writeError(w, code, msg)
			return
		}
		params.OwnerID = owner
	}
	if req.TargetDate != nil && strings.TrimSpace(*req.TargetDate) != "" {
		d, err := util.ParseCalendarDate(strings.TrimSpace(*req.TargetDate))
		if err != nil {
			writeError(w, http.StatusBadRequest, "target_date must be a date like 2026-03-31")
			return
		}
		params.TargetDate = d
	}
	if req.ParentIntentID != nil && strings.TrimSpace(*req.ParentIntentID) != "" {
		parent, code, msg := h.intentParent(r, wsUUID, pgtype.UUID{}, *req.ParentIntentID)
		if code != 0 {
			writeError(w, code, msg)
			return
		}
		params.ParentIntentID = parent
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	actorUUID, err := util.ParseUUID(actorID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "user not authenticated")
		return
	}
	params.CreatedByType = actorType
	params.CreatedByID = actorUUID

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create intent")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)
	intent, err := qtx.CreateIntent(r.Context(), params)
	if err != nil {
		slog.Warn("CreateIntent failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to create intent")
		return
	}
	if err := qtx.InsertIntentEvent(r.Context(), db.InsertIntentEventParams{
		IntentID: intent.ID, WorkspaceID: wsUUID, Kind: "created",
		ToStatus: strToText(intent.Status), ActorType: actorType, ActorID: actorUUID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create intent")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create intent")
		return
	}
	resp := intentToResponse(intent)
	h.publish(protocol.EventIntentCreated, workspaceID, actorType, actorID, map[string]any{"intent": resp})
	writeJSON(w, http.StatusCreated, resp)
}

// UpdateIntent takes any subset of the create fields. owner_id, target_date
// and parent_intent_id may be null to clear them, so the body is read as raw
// fields to tell null from absent.
func (h *Handler) UpdateIntent(w http.ResponseWriter, r *http.Request) {
	if !h.requireIntentsV1(w, r) || !requireIntentWriter(w, r) {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	current, ok := h.loadIntent(w, r, workspaceID)
	if !ok {
		return
	}
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	params := db.UpdateIntentParams{ID: current.ID, WorkspaceID: current.WorkspaceID}
	for key, value := range raw {
		isNull := string(value) == "null"
		var s string
		if !isNull && key != "position" {
			if err := json.Unmarshal(value, &s); err != nil {
				writeError(w, http.StatusBadRequest, key+" must be a string")
				return
			}
		}
		switch key {
		case "title":
			title, err := validateIntentTitle(s)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			params.Title = strToText(title)
		case "measure":
			measure, err := validateIntentMeasure(s)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			params.Measure = pgtype.Text{String: measure, Valid: true}
		case "status":
			status, err := validateIntentStatus(s)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			params.Status = strToText(status)
		case "owner_id":
			params.SetOwner = true
			if !isNull && strings.TrimSpace(s) != "" {
				owner, code, msg := h.intentOwner(r, current.WorkspaceID, s)
				if code != 0 {
					writeError(w, code, msg)
					return
				}
				params.OwnerID = owner
			}
		case "target_date":
			params.SetTargetDate = true
			if !isNull && strings.TrimSpace(s) != "" {
				d, err := util.ParseCalendarDate(strings.TrimSpace(s))
				if err != nil {
					writeError(w, http.StatusBadRequest, "target_date must be a date like 2026-03-31")
					return
				}
				params.TargetDate = d
			}
		case "parent_intent_id":
			params.SetParent = true
			if !isNull && strings.TrimSpace(s) != "" {
				parent, code, msg := h.intentParent(r, current.WorkspaceID, current.ID, s)
				if code != 0 {
					writeError(w, code, msg)
					return
				}
				params.ParentIntentID = parent
			}
		case "position":
			var p float64
			if err := json.Unmarshal(value, &p); err != nil {
				writeError(w, http.StatusBadRequest, "position must be a number")
				return
			}
			params.Position = pgtype.Float8{Float64: p, Valid: true}
		default:
			writeError(w, http.StatusBadRequest, "unknown field "+key)
			return
		}
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	actorUUID, err := util.ParseUUID(actorID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "user not authenticated")
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update intent")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)
	updated, err := qtx.UpdateIntent(r.Context(), params)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "intent not found")
			return
		}
		slog.Warn("UpdateIntent failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to update intent")
		return
	}
	event := db.InsertIntentEventParams{
		IntentID: updated.ID, WorkspaceID: updated.WorkspaceID, Kind: "updated",
		ActorType: actorType, ActorID: actorUUID,
	}
	if updated.Status != current.Status {
		event.Kind = "status_changed"
		event.FromStatus = strToText(current.Status)
		event.ToStatus = strToText(updated.Status)
	}
	if err := qtx.InsertIntentEvent(r.Context(), event); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update intent")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update intent")
		return
	}
	resp := intentToResponse(updated)
	h.publish(protocol.EventIntentUpdated, workspaceID, actorType, actorID, map[string]any{"intent": resp})
	writeJSON(w, http.StatusOK, resp)
}

// DeleteIntent removes the intent and, in the same transaction, the issue
// links and history that point at it. Its issues fall back to an ancestor's
// intent or none; its child intents move to the top level.
func (h *Handler) DeleteIntent(w http.ResponseWriter, r *http.Request) {
	if !h.requireIntentsV1(w, r) || !requireIntentWriter(w, r) {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	intent, ok := h.loadIntent(w, r, workspaceID)
	if !ok {
		return
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete intent")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)
	for _, cleanup := range []func() error{
		func() error {
			return qtx.DeleteIssueIntentsByIntent(r.Context(), db.DeleteIssueIntentsByIntentParams{IntentID: intent.ID, WorkspaceID: intent.WorkspaceID})
		},
		func() error {
			return qtx.DeleteIntentEventsByIntent(r.Context(), db.DeleteIntentEventsByIntentParams{IntentID: intent.ID, WorkspaceID: intent.WorkspaceID})
		},
		func() error {
			return qtx.ClearIntentParent(r.Context(), db.ClearIntentParentParams{ParentIntentID: intent.ID, WorkspaceID: intent.WorkspaceID})
		},
	} {
		if err := cleanup(); err != nil {
			slog.Warn("DeleteIntent cleanup failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to delete intent")
			return
		}
	}
	if _, err := qtx.DeleteIntent(r.Context(), db.DeleteIntentParams{ID: intent.ID, WorkspaceID: intent.WorkspaceID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "intent not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete intent")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete intent")
		return
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	h.publish(protocol.EventIntentDeleted, workspaceID, actorType, actorID, map[string]any{"intent_id": uuidToString(intent.ID)})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) issueIntentResponse(r *http.Request, issue db.Issue) (IssueIntentResponse, error) {
	row, err := h.Queries.ResolveIssueIntent(r.Context(), db.ResolveIssueIntentParams{IssueID: issue.ID, WorkspaceID: issue.WorkspaceID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return IssueIntentResponse{}, nil
		}
		return IssueIntentResponse{}, err
	}
	resp := IssueIntentResponse{IntentID: uuidToPtr(row.IntentID), Explicit: row.Depth == 0}
	if row.Depth > 0 {
		resp.InheritedFromIssueID = uuidToPtr(row.SourceIssueID)
	}
	return resp, nil
}

func (h *Handler) GetIssueIntent(w http.ResponseWriter, r *http.Request) {
	if !h.requireIntentsV1(w, r) {
		return
	}
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	resp, err := h.issueIntentResponse(r, issue)
	if err != nil {
		slog.Warn("ResolveIssueIntent failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to read the issue's intent")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

type SetIssueIntentRequest struct {
	IntentID *string `json:"intent_id"`
}

// SetIssueIntent sets or clears an issue's explicit intent. Its sub-issues
// without an intent of their own follow it.
func (h *Handler) SetIssueIntent(w http.ResponseWriter, r *http.Request) {
	if !h.requireIntentsV1(w, r) || !requireIntentWriter(w, r) {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	var req SetIssueIntentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	workspaceID := uuidToString(issue.WorkspaceID)
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	actorUUID, err := util.ParseUUID(actorID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "user not authenticated")
		return
	}
	var explicit *string
	if req.IntentID == nil || strings.TrimSpace(*req.IntentID) == "" {
		if err := h.Queries.DeleteIssueIntent(r.Context(), db.DeleteIssueIntentParams{IssueID: issue.ID, WorkspaceID: issue.WorkspaceID}); err != nil {
			slog.Warn("DeleteIssueIntent failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to clear the issue's intent")
			return
		}
	} else {
		intentID, ok := parseUUIDOrBadRequest(w, strings.TrimSpace(*req.IntentID), "intent_id")
		if !ok {
			return
		}
		if _, err := h.Queries.GetIntent(r.Context(), db.GetIntentParams{ID: intentID, WorkspaceID: issue.WorkspaceID}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusNotFound, "intent not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to set the issue's intent")
			return
		}
		if _, err := h.Queries.UpsertIssueIntent(r.Context(), db.UpsertIssueIntentParams{
			IssueID: issue.ID, IntentID: intentID, WorkspaceID: issue.WorkspaceID,
			SetByType: actorType, SetByID: actorUUID,
		}); err != nil {
			slog.Warn("UpsertIssueIntent failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to set the issue's intent")
			return
		}
		s := uuidToString(intentID)
		explicit = &s
	}
	resp, err := h.issueIntentResponse(r, issue)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read the issue's intent")
		return
	}
	h.publish(protocol.EventIssueIntentChanged, workspaceID, actorType, actorID, map[string]any{
		"issue_id":  uuidToString(issue.ID),
		"intent_id": explicit,
	})
	writeJSON(w, http.StatusOK, resp)
}
