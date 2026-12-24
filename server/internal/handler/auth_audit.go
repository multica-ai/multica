package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/securityaudit"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Sign-in methods recorded in details.method of auth.login.* audit events.
const (
	loginMethodEmailCode      = "email_code"
	loginMethodGoogle         = "google"
	loginMethodPasskey        = "passkey"
	loginMethodCLICode        = "cli_code"
	loginMethodSessionHandoff = "session_handoff"
)

// Reasons recorded in details.reason of auth.login.failed audit events.
const (
	loginFailureAccountDisabled  = "account_disabled"
	loginFailureAccountDeleted   = "account_deleted"
	loginFailureEmailNotAllowed  = "email_not_allowed"
	loginFailureSignupNotAllowed = "signup_not_allowed"
	loginFailureLockedOut        = "locked_out"
	loginFailureNoActiveCode     = "no_active_code"
	loginFailureInvalidCode      = "invalid_code"
	loginFailureInvalidOAuthCode = "invalid_oauth_code"
	loginFailureNoEmail          = "no_email"
	loginFailureUserNotFound     = "user_not_found"
	loginFailureSecondFactor     = "second_factor_rejected"
	loginFailurePasskeyRejected  = "passkey_rejected"
)

// loginFailureReason maps a sign-in error to its audit reason, or "" for
// errors that are server faults rather than a refused sign-in.
func loginFailureReason(err error) string {
	var signupErr SignupError
	switch {
	case errors.Is(err, auth.ErrTemporarilyDisabledUser):
		return loginFailureAccountDisabled
	case errors.Is(err, auth.ErrAccountDeleted):
		return loginFailureAccountDeleted
	case errors.Is(err, ErrEmailNotAllowed):
		return loginFailureEmailNotAllowed
	case errors.As(err, &signupErr):
		return loginFailureSignupNotAllowed
	}
	return ""
}

// firstFactorLoginMethod names a sign-in that needed a second factor by the
// first one it passed.
func firstFactorLoginMethod(firstFactor string) string {
	if firstFactor == firstFactorGoogle {
		return loginMethodGoogle
	}
	return loginMethodEmailCode
}

// auditTwoFactorChange records a change to the account's two-step
// verification. A recovery code spent while signing in is recorded before the
// request has a credential, so the actor is set explicitly.
func (h *Handler) auditTwoFactorChange(ctx context.Context, user db.User, event service.TwoFactorEvent) {
	action := securityaudit.ActionTwoFactorChanged
	details := map[string]any{}
	switch event {
	case service.TwoFactorEnabled:
		action = securityaudit.ActionTwoFactorEnabled
	case service.TwoFactorDisabled:
		action = securityaudit.ActionTwoFactorDisabled
	default:
		details["change"] = string(event)
	}
	userID := uuidToString(user.ID)
	securityaudit.RecordBestEffort(ctx, h.Queries, securityaudit.Event{
		ActorType:  securityaudit.ActorMember,
		ActorID:    userID,
		ActorEmail: user.Email,
		Action:     action,
		TargetType: "user",
		TargetID:   userID,
		Details:    details,
	})
}

// auditLoginSucceeded records a completed sign-in. Sign-ins arrive without a
// credential, so the actor is set explicitly. An address the account has not
// used before (after the observer's cold start) is flagged as new_ip.
func (h *Handler) auditLoginSucceeded(r *http.Request, user db.User, method string, details map[string]any) {
	ctx := r.Context()
	userID := uuidToString(user.ID)
	ev := securityaudit.Event{
		ActorType:  securityaudit.ActorMember,
		ActorID:    userID,
		ActorEmail: user.Email,
		Action:     securityaudit.ActionLoginSucceeded,
		TargetType: "user",
		TargetID:   userID,
		Details:    map[string]any{"method": method},
	}
	for k, v := range details {
		ev.Details[k] = v
	}
	sighting, err := h.SecurityObserver.Observe(ctx, userID, securityaudit.AccountScope, middleware.ClientIPFromContext(ctx))
	if err != nil {
		slog.WarnContext(ctx, "security audit: observe sign-in address failed", "error", err)
	}
	if sighting.New {
		ev.Details["new_ip"] = true
		ev.Severity = securityaudit.SeverityMedium
	}
	securityaudit.RecordBestEffort(ctx, h.Queries, ev)
}

// auditLoginFailed records a refused sign-in. When email belongs to an
// existing account the row is attributed to it, so the account holder can see
// attempts against their account; otherwise it is anonymous and keeps the
// attempted address. email may be empty when the request named no account.
func (h *Handler) auditLoginFailed(r *http.Request, email, method, reason string) {
	ctx := r.Context()
	email = strings.ToLower(strings.TrimSpace(email))
	ev := securityaudit.Event{
		ActorType:  securityaudit.ActorAnonymous,
		ActorEmail: email,
		Action:     securityaudit.ActionLoginFailed,
		Outcome:    securityaudit.OutcomeFailure,
		Details:    map[string]any{"method": method, "reason": reason},
	}
	if email != "" && h.Queries != nil {
		if user, err := h.Queries.GetUserByEmail(ctx, email); err == nil {
			ev.ActorType = securityaudit.ActorMember
			ev.ActorID = uuidToString(user.ID)
			ev.TargetType = "user"
			ev.TargetID = ev.ActorID
		}
	}
	securityaudit.RecordBestEffort(ctx, h.Queries, ev)
}

// auditLoginFailedForUser records a refused sign-in for a known account.
func (h *Handler) auditLoginFailedForUser(r *http.Request, user db.User, method, reason string) {
	userID := uuidToString(user.ID)
	securityaudit.RecordBestEffort(r.Context(), h.Queries, securityaudit.Event{
		ActorType:  securityaudit.ActorMember,
		ActorID:    userID,
		ActorEmail: user.Email,
		Action:     securityaudit.ActionLoginFailed,
		TargetType: "user",
		TargetID:   userID,
		Outcome:    securityaudit.OutcomeFailure,
		Details:    map[string]any{"method": method, "reason": reason},
	})
}

// sessionUserFromRequest returns the user and issuance channel of the login
// session the request carries (cookie first, then a bearer JWT), or "" when
// it carries no valid session. Logout is a public route, so no auth
// middleware has resolved this.
func sessionUserFromRequest(r *http.Request) (userID, client string) {
	var token string
	if c, err := r.Cookie(auth.AuthCookieName); err == nil {
		token = c.Value
	}
	if token == "" {
		if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
			token = strings.TrimPrefix(h, "Bearer ")
		}
	}
	if token == "" {
		return "", ""
	}
	claims, err := auth.ParseSessionToken(token)
	if err != nil {
		return "", ""
	}
	userID, _ = claims["sub"].(string)
	client, _ = claims[auth.SessionClientClaim].(string)
	return userID, client
}
