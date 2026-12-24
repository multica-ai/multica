package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/securityaudit"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// PATRenewThreshold is the remaining-lifetime window at which a PAT becomes
// eligible for an in-place renewal. The daemon polls every ~3 days, so a 7-day
// threshold guarantees at least one renewal attempt while the token still has
// ≥ 4 days of validity left — enough margin to absorb a transient network
// failure before the user actually has to re-run `multica login`.
const PATRenewThreshold = 7 * 24 * time.Hour

// PATRenewExtension is how far into the future a renewed PAT's expires_at is
// pushed. Matches the initial issuance window in CreatePersonalAccessToken
// (90 days) so renewed tokens converge on the same lifetime as freshly minted
// ones — no second-class renewed tokens.
const PATRenewExtension = 90 * 24 * time.Hour

type PersonalAccessTokenResponse struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Prefix        string   `json:"token_prefix"`
	Scopes        []string `json:"scopes"`
	WorkspaceID   *string  `json:"workspace_id"`
	WorkspaceSlug *string  `json:"workspace_slug,omitempty"`
	WorkspaceName *string  `json:"workspace_name,omitempty"`
	ExpiresAt     *string  `json:"expires_at"`
	LastUsedAt    *string  `json:"last_used_at"`
	CreatedAt     string   `json:"created_at"`
}

type CreatePATResponse struct {
	PersonalAccessTokenResponse
	Token string `json:"token"`
}

type patWorkspaceMeta struct {
	Slug string
	Name string
}

func patToResponse(pat db.PersonalAccessToken, wsByID map[string]patWorkspaceMeta) PersonalAccessTokenResponse {
	resp := PersonalAccessTokenResponse{
		ID:          uuidToString(pat.ID),
		Name:        pat.Name,
		Prefix:      pat.TokenPrefix,
		Scopes:      auth.EffectivePATScopes(pat.Scopes),
		WorkspaceID: uuidToPtr(pat.WorkspaceID),
		ExpiresAt:   timestampToPtr(pat.ExpiresAt),
		LastUsedAt:  timestampToPtr(pat.LastUsedAt),
		CreatedAt:   timestampToString(pat.CreatedAt),
	}
	if resp.WorkspaceID != nil {
		if ws, ok := wsByID[*resp.WorkspaceID]; ok {
			slug := ws.Slug
			name := ws.Name
			resp.WorkspaceSlug = &slug
			resp.WorkspaceName = &name
		}
	}
	return resp
}

type CreatePATRequest struct {
	Name          string   `json:"name"`
	ExpiresInDays *int     `json:"expires_in_days"`
	Scopes        []string `json:"scopes,omitempty"`
	WorkspaceID   *string  `json:"workspace_id,omitempty"`
}

// CreatePersonalAccessToken mints a PAT for the caller. Machine credentials
// are refused here as a backstop to the router guard (MUL-8154): a PAT may be
// non-expiring, so minting one from an agent task token would escalate a
// 24-hour scoped credential into permanent account access.
func (h *Handler) CreatePersonalAccessToken(w http.ResponseWriter, r *http.Request) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, humanActorOnlyMessage)
		return
	}
	if pat, ok := middleware.PersonalAccessTokenFromContext(r.Context()); ok && pat.WorkspaceID != "" {
		writeError(w, http.StatusForbidden, "workspace-scoped tokens cannot create new personal access tokens")
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	var req CreatePATRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}

	scopes, err := auth.NormalizePATScopes(req.Scopes)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var boundWorkspaceID pgtype.UUID
	wsByID := map[string]patWorkspaceMeta{}
	if req.WorkspaceID != nil && strings.TrimSpace(*req.WorkspaceID) != "" {
		wsUUID, ok := parseUUIDOrBadRequest(w, strings.TrimSpace(*req.WorkspaceID), "workspace_id")
		if !ok {
			return
		}
		if _, err := h.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
			UserID:      parseUUID(userID),
			WorkspaceID: wsUUID,
		}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusForbidden, "you are not a member of the requested workspace")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to verify workspace membership")
			return
		}
		if ws, err := h.Queries.GetWorkspace(r.Context(), wsUUID); err == nil {
			wsByID[uuidToString(ws.ID)] = patWorkspaceMeta{Slug: ws.Slug, Name: ws.Name}
		}
		boundWorkspaceID = wsUUID
	}

	rawToken, err := auth.GeneratePATToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}

	var expiresAt pgtype.Timestamptz
	if req.ExpiresInDays != nil && *req.ExpiresInDays > 0 {
		expiresAt = pgtype.Timestamptz{
			Time:  time.Now().Add(time.Duration(*req.ExpiresInDays) * 24 * time.Hour),
			Valid: true,
		}
	}

	prefix := rawToken
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}

	pat, err := h.Queries.CreatePersonalAccessToken(r.Context(), db.CreatePersonalAccessTokenParams{
		UserID:      parseUUID(userID),
		Name:        req.Name,
		TokenHash:   auth.HashToken(rawToken),
		TokenPrefix: prefix,
		ExpiresAt:   expiresAt,
		Scopes:      scopes,
		WorkspaceID: boundWorkspaceID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create token")
		return
	}

	securityaudit.RecordBestEffort(r.Context(), h.Queries, patAuditEvent(securityaudit.ActionPATCreated, pat))
	writeJSON(w, http.StatusCreated, CreatePATResponse{
		PersonalAccessTokenResponse: patToResponse(pat, wsByID),
		Token:                       rawToken,
	})
}

func (h *Handler) ListPersonalAccessTokens(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	pats, err := h.Queries.ListPersonalAccessTokensByUser(r.Context(), parseUUID(userID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list tokens")
		return
	}

	wsByID := map[string]patWorkspaceMeta{}
	hasBoundWS := false
	for _, pat := range pats {
		if pat.WorkspaceID.Valid {
			hasBoundWS = true
			break
		}
	}
	if hasBoundWS {
		if workspaces, err := h.Queries.ListWorkspaces(r.Context(), parseUUID(userID)); err == nil {
			for _, ws := range workspaces {
				wsByID[uuidToString(ws.ID)] = patWorkspaceMeta{Slug: ws.Slug, Name: ws.Name}
			}
		}
	}

	resp := make([]PersonalAccessTokenResponse, len(pats))
	for i, pat := range pats {
		resp[i] = patToResponse(pat, wsByID)
	}
	writeJSON(w, http.StatusOK, resp)
}

// RenewPATResponse is the body returned by RenewCurrentPersonalAccessToken.
//
// Renewed=false is a no-op, not an error — it just means the caller polled
// before the token entered the renewal window. Callers should always read
// ExpiresAt for the authoritative expiry rather than assuming the old value
// is still current.
type RenewPATResponse struct {
	ExpiresAt string `json:"expires_at"`
	Renewed   bool   `json:"renewed"`
}

// RenewCurrentPersonalAccessToken extends the expires_at of the PAT used to
// authenticate this request, in-place, when it is inside the renewal window.
//
// The endpoint deliberately does NOT mint a new token — that would require
// either rotating the raw secret (breaks the CLI/daemon multi-process model,
// where a single PAT is shared by every process started from the same CLI
// config) or returning the raw token over the wire on every poll (a needless
// exposure since the daemon already holds it). Instead we extend the row's
// expires_at atomically; the cached PAT entry's TTL is short enough
// (auth.AuthCacheTTL ≤ 10m) that the cache catches up to the new expiry on
// the next cache miss without an explicit invalidation.
//
// Only mul_ PATs may be renewed: a cookie/JWT session has no PAT row to
// extend, and an mat_ task token is single-purpose and short-lived.
func (h *Handler) RenewCurrentPersonalAccessToken(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	// Re-read the raw token from the Authorization header — the upstream Auth
	// middleware resolves it to a userID but doesn't pass the hash forward,
	// and we need the row, not just the user.
	authHeader := r.Header.Get("Authorization")
	rawToken := strings.TrimPrefix(authHeader, "Bearer ")
	if rawToken == "" || rawToken == authHeader || !strings.HasPrefix(rawToken, "mul_") {
		writeError(w, http.StatusBadRequest, "only personal access tokens can be renewed")
		return
	}

	hash := auth.HashToken(rawToken)
	pat, err := h.Queries.GetPersonalAccessTokenByHash(r.Context(), hash)
	if err != nil {
		// The Auth middleware already validated the token, so reaching here
		// with no row means the PAT was revoked or expired in the gap between
		// the middleware's cache hit and this DB read. Surface a 401 so the
		// daemon's 401 branch fires the same "please re-login" message it
		// would for any other auth failure, instead of a generic 500.
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "token is no longer valid")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to look up token")
		return
	}

	// Defense in depth: the middleware already set X-User-ID from the same
	// PAT row, so this mismatch should be impossible. If it ever fires, it
	// means a header was forged past the middleware and we MUST refuse to
	// renew on someone else's behalf — fail loudly.
	if uuidToString(pat.UserID) != userID {
		writeError(w, http.StatusUnauthorized, "token does not belong to caller")
		return
	}

	// PATs minted before this code existed may have a NULL expires_at (the
	// "never expires" case). There is nothing to extend — return the current
	// (absent) expiry and let the caller treat this as a permanent token.
	if !pat.ExpiresAt.Valid {
		writeJSON(w, http.StatusOK, RenewPATResponse{ExpiresAt: "", Renewed: false})
		return
	}

	now := time.Now()
	remaining := pat.ExpiresAt.Time.Sub(now)
	if remaining > PATRenewThreshold {
		writeJSON(w, http.StatusOK, RenewPATResponse{
			ExpiresAt: timestampToString(pat.ExpiresAt),
			Renewed:   false,
		})
		return
	}

	newExpiresAt := pgtype.Timestamptz{Time: now.Add(PATRenewExtension), Valid: true}
	// Pass the renewal threshold as the CAS predicate: only update if the
	// row's existing expires_at is still inside this window. After the
	// first writer succeeds the row sits at now+90d, which is well past
	// now+7d, so any concurrent renewer hits the WHERE and sees ErrNoRows.
	renewThreshold := pgtype.Timestamptz{Time: now.Add(PATRenewThreshold), Valid: true}
	updated, err := h.Queries.ExtendPersonalAccessTokenExpiry(r.Context(), db.ExtendPersonalAccessTokenExpiryParams{
		ID:               pat.ID,
		NewExpiresAt:     newExpiresAt,
		RenewThresholdAt: renewThreshold,
	})
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, RenewPATResponse{
			ExpiresAt: timestampToString(updated),
			Renewed:   true,
		})
	case errors.Is(err, pgx.ErrNoRows):
		// A concurrent renew (or revoke) won the race. Re-read the current
		// row and report what's there now — the daemon's only correctness
		// guarantee is "after a successful call, expires_at is fresh enough
		// to last until the next poll", and a parallel writer already
		// satisfied that, so this is success from the caller's POV.
		current, getErr := h.Queries.GetPersonalAccessTokenByHash(r.Context(), hash)
		if getErr != nil {
			writeError(w, http.StatusUnauthorized, "token is no longer valid")
			return
		}
		writeJSON(w, http.StatusOK, RenewPATResponse{
			ExpiresAt: timestampToString(current.ExpiresAt),
			Renewed:   false,
		})
	default:
		writeError(w, http.StatusInternalServerError, "failed to renew token")
	}
}

func (h *Handler) RevokePersonalAccessToken(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	id := chi.URLParam(r, "id")
	idUUID, ok := parseUUIDOrBadRequest(w, id, "token id")
	if !ok {
		return
	}
	// Read the active row first for the audit record: the revoke returns only
	// the hash and also matches an already revoked row, which must not be
	// audited again.
	var revoked *db.PersonalAccessToken
	pats, listErr := h.Queries.ListPersonalAccessTokensByUser(r.Context(), parseUUID(userID))
	for i := range pats {
		if pats[i].ID == idUUID {
			revoked = &pats[i]
			break
		}
	}
	hash, err := h.Queries.RevokePersonalAccessToken(r.Context(), db.RevokePersonalAccessTokenParams{
		ID:     idUUID,
		UserID: parseUUID(userID),
	})
	switch {
	case err == nil:
		// Drop the cache entry immediately so the revocation takes effect
		// before the TTL would otherwise expire the cached lookup.
		h.PATCache.Invalidate(r.Context(), hash)
		switch {
		case revoked != nil:
			securityaudit.RecordBestEffort(r.Context(), h.Queries, patAuditEvent(securityaudit.ActionPATRevoked, *revoked))
		case listErr != nil:
			// The token's state is unknown; record the revocation without
			// its metadata rather than drop it.
			securityaudit.RecordBestEffort(r.Context(), h.Queries, securityaudit.Event{
				Action:     securityaudit.ActionPATRevoked,
				TargetType: "personal_access_token",
				TargetID:   uuidToString(idUUID),
			})
		}
	case errors.Is(err, pgx.ErrNoRows):
		// Token doesn't exist or doesn't belong to this user. Preserve the
		// pre-existing idempotent 204 behavior — no cache entry to clear.
	default:
		writeError(w, http.StatusInternalServerError, "failed to revoke token")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// patAuditEvent describes a personal access token for the audit trail: its
// prefix and metadata, never the token. A workspace-bound token is recorded
// in that workspace.
func patAuditEvent(action string, pat db.PersonalAccessToken) securityaudit.Event {
	details := map[string]any{
		"token_prefix": pat.TokenPrefix,
		"name":         pat.Name,
		"scopes":       auth.EffectivePATScopes(pat.Scopes),
		"expires_at":   timestampToPtr(pat.ExpiresAt),
	}
	ev := securityaudit.Event{
		Action:      action,
		TargetType:  "personal_access_token",
		TargetID:    uuidToString(pat.ID),
		TargetLabel: pat.Name,
		Details:     details,
	}
	if pat.WorkspaceID.Valid {
		ev.WorkspaceID = uuidToString(pat.WorkspaceID)
		details["workspace_id"] = ev.WorkspaceID
	}
	return ev
}
