package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/keyset"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const securityAuditDefaultPage = 50

// SecurityAuditEventResponse is one audit row on the wire.
type SecurityAuditEventResponse struct {
	ID             string         `json:"id"`
	OccurredAt     string         `json:"occurred_at"`
	WorkspaceID    *string        `json:"workspace_id"`
	ActorType      string         `json:"actor_type"`
	ActorID        *string        `json:"actor_id"`
	ActorEmail     *string        `json:"actor_email"`
	CredentialType *string        `json:"credential_type"`
	CredentialRef  *string        `json:"credential_ref"`
	Action         string         `json:"action"`
	TargetType     *string        `json:"target_type"`
	TargetID       *string        `json:"target_id"`
	TargetLabel    *string        `json:"target_label"`
	Outcome        string         `json:"outcome"`
	Severity       string         `json:"severity"`
	ClientIP       *string        `json:"client_ip"`
	UserAgent      *string        `json:"user_agent"`
	ClientPlatform *string        `json:"client_platform"`
	ClientVersion  *string        `json:"client_version"`
	RequestID      *string        `json:"request_id"`
	Details        map[string]any `json:"details"`
}

// SecurityAuditListResponse is a page of audit rows, newest first.
type SecurityAuditListResponse struct {
	Events     []SecurityAuditEventResponse `json:"events"`
	NextCursor string                       `json:"next_cursor,omitempty"`
}

// requireInteractiveSession admits only a browser session issued by a
// sign-in (verification code or Google) and sent as the auth cookie.
//
// Everything else is refused: personal access tokens, MCP OAuth tokens and
// machine credentials, and also every session that is handed to a process
// outside the browser, even when replayed as a cookie: the token a sign-in
// returns in its response body (client "login_token", kept by Desktop or
// forwarded to a CLI callback) and sessions minted for the CLI or a Desktop
// deep link (client "cli_code" / "handoff"). Sessions issued
// before the client claim existed carry none and are refused too; signing in
// again issues one. A stolen token must not be able to read the record of
// what it did.
func requireInteractiveSession(w http.ResponseWriter, r *http.Request) bool {
	p, ok := middleware.PrincipalFromContext(r.Context())
	if ok && p.CredentialType == middleware.CredentialSessionCookie && p.Client == auth.SessionClientLogin {
		return true
	}
	writeError(w, http.StatusForbidden, "the security audit log is only available in a browser session; sign in again in the web app")
	return false
}

// ListMySecurityEvents serves GET /api/me/security-events: the signed-in
// person's account-level events (sign-ins, personal credentials).
func (h *Handler) ListMySecurityEvents(w http.ResponseWriter, r *http.Request) {
	if !requireInteractiveSession(w, r) {
		return
	}
	userID, ok := parseUUIDOrBadRequest(w, requestUserID(r), "user id")
	if !ok {
		return
	}
	params := db.ListAccountSecurityAuditEventsParams{UserID: userID, PageLimit: securityAuditDefaultPage + 1}
	if raw := r.URL.Query().Get("cursor"); raw != "" {
		at, id, ok := keyset.Decode(raw)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid cursor")
			return
		}
		params.CursorAt, params.CursorID = at, id
	}
	rows, err := h.Queries.ListAccountSecurityAuditEvents(r.Context(), params)
	if err != nil {
		slog.Error("list account security events failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to list security events")
		return
	}
	writeJSON(w, http.StatusOK, securityAuditPage(rows, securityAuditDefaultPage))
}

func securityAuditPage(rows []db.SecurityAuditEvent, limit int) SecurityAuditListResponse {
	resp := SecurityAuditListResponse{Events: make([]SecurityAuditEventResponse, 0, min(len(rows), limit))}
	for i, row := range rows {
		if i == limit {
			last := rows[limit-1]
			resp.NextCursor = keyset.Encode(last.OccurredAt.Time, last.ID)
			break
		}
		resp.Events = append(resp.Events, securityAuditEventToResponse(row))
	}
	return resp
}

func securityAuditEventToResponse(e db.SecurityAuditEvent) SecurityAuditEventResponse {
	details := map[string]any{}
	if len(e.Details) > 0 {
		_ = json.Unmarshal(e.Details, &details)
	}
	var clientIP *string
	if e.ClientIp != nil {
		s := e.ClientIp.String()
		clientIP = &s
	}
	return SecurityAuditEventResponse{
		ID:             uuidToString(e.ID),
		OccurredAt:     timestampToString(e.OccurredAt),
		WorkspaceID:    uuidToPtr(e.WorkspaceID),
		ActorType:      e.ActorType,
		ActorID:        uuidToPtr(e.ActorID),
		ActorEmail:     textToPtr(e.ActorEmail),
		CredentialType: textToPtr(e.CredentialType),
		CredentialRef:  textToPtr(e.CredentialRef),
		Action:         e.Action,
		TargetType:     textToPtr(e.TargetType),
		TargetID:       textToPtr(e.TargetID),
		TargetLabel:    textToPtr(e.TargetLabel),
		Outcome:        e.Outcome,
		Severity:       e.Severity,
		ClientIP:       clientIP,
		UserAgent:      textToPtr(e.UserAgent),
		ClientPlatform: textToPtr(e.ClientPlatform),
		ClientVersion:  textToPtr(e.ClientVersion),
		RequestID:      textToPtr(e.RequestID),
		Details:        details,
	}
}
