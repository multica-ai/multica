package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/logger"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	// Password failures get the same shape of lockout as verification codes:
	// 10 consecutive failures lock the email for 15 minutes. The two budgets
	// are separate rows so neither sign-in method can exhaust the other's.
	defaultPasswordLoginLockoutThreshold = 10
	defaultPasswordLoginLockoutDuration  = 15 * time.Minute

	passwordLoginInvalidCredentials = "invalid email or password"
)

type PasswordLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type RegisterViaShareLinkRequest struct {
	Code     string `json:"code"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

type SetPasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	Password        string `json:"password"`
}

func (h *Handler) passwordAuthEnabled() bool {
	return h.cfg.PasswordAuthEnabled
}

func (h *Handler) passwordLoginLockoutPolicy() (int32, time.Duration) {
	return defaultPasswordLoginLockoutThreshold, defaultPasswordLoginLockoutDuration
}

func (h *Handler) recordPasswordLoginFailure(ctx context.Context, email string, threshold int32, duration time.Duration) {
	if _, err := h.Queries.RecordPasswordLoginFailure(ctx, db.RecordPasswordLoginFailureParams{
		Email:            email,
		LockoutThreshold: threshold,
		LockoutSeconds:   duration.Seconds(),
	}); err != nil {
		slog.Warn("failed to record password sign-in failure", "email", email, "error", err)
	}
}

// PasswordLogin signs in an existing account with its local password.
// POST /auth/password/login
//
// Unknown emails, accounts without a password, and wrong passwords all answer
// the same 401 so the endpoint cannot be used to enumerate accounts.
func (h *Handler) PasswordLogin(w http.ResponseWriter, r *http.Request) {
	if !h.passwordAuthEnabled() {
		writeError(w, http.StatusNotFound, "password authentication is not enabled on this instance")
		return
	}

	var req PasswordLoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "email and password are required")
		return
	}
	if auth.IsTemporarilyDisabledUserEmail(email) {
		writeError(w, http.StatusForbidden, auth.TemporarilyDisabledUserError)
		return
	}
	if !auth.IsEmailAccessAllowed(email) {
		writeError(w, http.StatusForbidden, ErrEmailNotAllowed.Error())
		return
	}

	threshold, duration := h.passwordLoginLockoutPolicy()
	lockout, err := h.Queries.GetPasswordLoginLockout(r.Context(), email)
	if err != nil && !isNotFound(err) {
		writeError(w, http.StatusInternalServerError, "failed to sign in")
		return
	}
	if err == nil && lockout.LockedUntil.Valid && lockout.LockedUntil.Time.After(time.Now()) {
		retryAfter := int(math.Ceil(time.Until(lockout.LockedUntil.Time).Seconds()))
		if retryAfter < 1 {
			retryAfter = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeError(w, http.StatusTooManyRequests, "too many failed sign-in attempts, please try again later")
		return
	}

	user, err := h.Queries.GetUserByEmail(r.Context(), email)
	if err != nil {
		if !isNotFound(err) {
			writeError(w, http.StatusInternalServerError, "failed to sign in")
			return
		}
		auth.BurnPasswordComparison(req.Password)
		h.recordPasswordLoginFailure(r.Context(), email, threshold, duration)
		writeError(w, http.StatusUnauthorized, passwordLoginInvalidCredentials)
		return
	}
	if !user.PasswordHash.Valid || !auth.VerifyPassword(user.PasswordHash.String, req.Password) {
		h.recordPasswordLoginFailure(r.Context(), email, threshold, duration)
		writeError(w, http.StatusUnauthorized, passwordLoginInvalidCredentials)
		return
	}
	if auth.IsTemporarilyDisabledUser(uuidToString(user.ID), user.Email) {
		writeError(w, http.StatusForbidden, auth.TemporarilyDisabledUserError)
		return
	}

	if err := h.Queries.ResetPasswordLoginLockout(r.Context(), email); err != nil {
		slog.Warn("failed to reset password sign-in lockout", "email", email, "error", err)
	}
	_ = h.Queries.DeleteExpiredPasswordLoginLockouts(r.Context())

	tokenString, ok := h.establishSession(w, r, user)
	if !ok {
		return
	}

	slog.Info("user logged in with password", append(logger.RequestAttrs(r), "user_id", uuidToString(user.ID), "email", user.Email)...)
	writeJSON(w, http.StatusOK, LoginResponse{
		Token: tokenString,
		User:  h.userToResponse(user),
	})
}

// RegisterViaShareLink creates a local-password account and joins the link's
// workspace in one transaction, then signs the new account in.
// POST /api/share-links/register
//
// A live workspace share link is the signup allowance for this account, like
// a pending invitation is for email-code signup. ACCESS_ALLOWED_EMAILS still
// applies. Existing accounts always answer 409: the link may not be used to
// attach a password (and thus take over) an account created another way.
func (h *Handler) RegisterViaShareLink(w http.ResponseWriter, r *http.Request) {
	if !h.passwordAuthEnabled() {
		writeError(w, http.StatusNotFound, "password authentication is not enabled on this instance")
		return
	}

	var req RegisterViaShareLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		writeError(w, http.StatusBadRequest, "code is required")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if !isUsableEmail(email) {
		writeError(w, http.StatusBadRequest, "a valid email is required")
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if auth.IsTemporarilyDisabledUserEmail(email) {
		writeError(w, http.StatusForbidden, auth.TemporarilyDisabledUserError)
		return
	}
	if !auth.IsEmailAccessAllowed(email) {
		writeError(w, http.StatusForbidden, ErrEmailNotAllowed.Error())
		return
	}

	if _, err := h.Queries.GetUserByEmail(r.Context(), email); err == nil {
		writeError(w, http.StatusConflict, "an account with this email already exists; sign in to join this workspace")
		return
	} else if !isNotFound(err) {
		writeError(w, http.StatusInternalServerError, "failed to create account")
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = defaultUserName(email)
	}

	// Reserve the identity before the join transaction so seat capacity can
	// reference it; the row itself is inserted inside that transaction.
	userID := uuid.New()
	plan, ok := h.prepareShareJoin(w, r, uuidToPG(userID), email, code)
	if !ok {
		return
	}

	// Hash outside the transaction: bcrypt is deliberately slow and must not
	// extend the admission lock's lifetime.
	passwordHash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	result, ok := h.completeShareJoin(w, r, plan, uuidToPG(userID), email, func(ctx context.Context, qtx *db.Queries) (db.User, error) {
		created, err := qtx.CreateUserWithPassword(ctx, db.CreateUserWithPasswordParams{
			ID:           uuidToPG(userID),
			Name:         name,
			Email:        email,
			PasswordHash: pgtype.Text{String: passwordHash, Valid: true},
		})
		if err != nil {
			if isUniqueViolation(err) {
				return db.User{}, errShareJoinEmailTaken
			}
			return db.User{}, err
		}
		return created, nil
	})
	if !ok {
		return
	}

	obsmetrics.RecordEvent(h.Analytics, h.Metrics, analytics.Signup(uuidToString(result.user.ID), result.user.Email, signupSourceFromRequest(r)))
	slog.Info("user registered via share link", "user_id", uuidToString(result.user.ID), "workspace_id", uuidToString(result.link.WorkspaceID))

	tokenString, ok := h.establishSession(w, r, result.user)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"token":          tokenString,
		"user":           h.userToResponse(result.user),
		"workspace_slug": result.workspaceSlug,
	})
}

// SetMyPassword sets or changes the caller's local password. When a password is
// already set, the current one is required so a borrowed session cannot rotate
// the credential.
// PATCH /api/me/password
func (h *Handler) SetMyPassword(w http.ResponseWriter, r *http.Request) {
	if !h.passwordAuthEnabled() {
		writeError(w, http.StatusNotFound, "password authentication is not enabled on this instance")
		return
	}

	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	var req SetPasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	user, err := h.Queries.GetUser(r.Context(), parseUUID(userID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load user")
		return
	}
	if user.PasswordHash.Valid && !auth.VerifyPassword(user.PasswordHash.String, req.CurrentPassword) {
		writeError(w, http.StatusForbidden, "current password is incorrect")
		return
	}

	passwordHash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to set password")
		return
	}
	updated, err := h.Queries.SetUserPassword(r.Context(), db.SetUserPasswordParams{
		PasswordHash: pgtype.Text{String: passwordHash, Valid: true},
		ID:           user.ID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to set password")
		return
	}
	if err := h.Queries.ResetPasswordLoginLockout(r.Context(), user.Email); err != nil {
		slog.Warn("failed to reset password sign-in lockout", "email", user.Email, "error", err)
	}

	writeJSON(w, http.StatusOK, h.userToResponse(updated))
}

type SetupRequest struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

// SetupInstance creates the first account on an empty instance and grants it
// platform-administrator rights. It is the self-hosted first-run flow and keeps
// no administrator credential in environment variables, so the password is only
// ever sent by the operator's browser and stored as a bcrypt hash.
// POST /auth/setup
//
// The endpoint only succeeds while the user table is empty. Once any account
// exists it answers 409; completing setup before exposing the instance to an
// untrusted network is the operator's responsibility.
func (h *Handler) SetupInstance(w http.ResponseWriter, r *http.Request) {
	if !h.passwordAuthEnabled() {
		writeError(w, http.StatusNotFound, "password authentication is not enabled on this instance")
		return
	}

	var req SetupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if !isUsableEmail(email) {
		writeError(w, http.StatusBadRequest, "a valid email is required")
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if auth.IsTemporarilyDisabledUserEmail(email) {
		writeError(w, http.StatusForbidden, auth.TemporarilyDisabledUserError)
		return
	}
	if !auth.IsEmailAccessAllowed(email) {
		writeError(w, http.StatusForbidden, ErrEmailNotAllowed.Error())
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = defaultUserName(email)
	}

	passwordHash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create account")
		return
	}
	user, err := h.Queries.CreateFirstUserWithPassword(r.Context(), db.CreateFirstUserWithPasswordParams{
		ID:           uuidToPG(uuid.New()),
		Name:         name,
		Email:        email,
		PasswordHash: pgtype.Text{String: passwordHash, Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "this instance is already set up")
		return
	}
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "this instance is already set up")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create account")
		return
	}

	obsmetrics.RecordEvent(h.Analytics, h.Metrics, analytics.Signup(uuidToString(user.ID), user.Email, signupSourceFromRequest(r)))
	slog.Info("platform administrator account created", "user_id", uuidToString(user.ID))

	tokenString, ok := h.establishSession(w, r, user)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, LoginResponse{
		Token: tokenString,
		User:  h.userToResponse(user),
	})
}

// establishSession issues the JWT and writes the auth cookies for a caller that
// just passed an interactive sign-in. It returns false after writing the error.
func (h *Handler) establishSession(w http.ResponseWriter, r *http.Request, user db.User) (string, bool) {
	tokenString, err := h.issueJWT(user)
	if err != nil {
		if errors.Is(err, auth.ErrTemporarilyDisabledUser) {
			writeError(w, http.StatusForbidden, auth.TemporarilyDisabledUserError)
			return "", false
		}
		slog.Warn("failed to issue session token", append(logger.RequestAttrs(r), "error", err, "user_id", uuidToString(user.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return "", false
	}
	if err := auth.SetAuthCookies(w, tokenString); err != nil {
		slog.Warn("failed to set auth cookies", "error", err)
	}
	if h.CFSigner != nil {
		for _, cookie := range h.CFSigner.SignedCookies(time.Now().Add(auth.AuthTokenTTL())) {
			http.SetCookie(w, cookie)
		}
	}
	return tokenString, true
}

// isUsableEmail is the lightweight shape check used by local registration and
// first-run setup. It rejects values the UI cannot correct (missing local part,
// whitespace) without attempting full RFC parsing.
func isUsableEmail(email string) bool {
	at := strings.Index(email, "@")
	return at > 0 && at < len(email)-1 && !strings.ContainsAny(email, " \t\r\n")
}
