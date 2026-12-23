package handler

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/twofactor"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Two-step verification (MUL-11964).
//
// An account with two-step verification on needs a second factor after its
// email code or Google sign-in: a code from an authenticator app (TOTP), or
// one of its recovery codes. The flows are:
//
// Turning it on (a signed-in session only, never a token):
//
//  1. POST /api/me/two-factor/email-code — a code is emailed, under its own
//     purpose. Asking for the email again stops a stolen session from binding
//     someone else's authenticator to the account.
//  2. POST /api/me/two-factor/totp/setup — the email code is redeemed and a
//     new authenticator secret is returned. Nothing is on yet.
//  3. POST /api/me/two-factor/totp/confirm — a code from the authenticator
//     proves it holds the secret. Two-step verification turns on and the
//     recovery codes are returned, once.
//
// Signing in:
//
//  1. POST /auth/verify-code or /auth/google passes the first factor. Instead
//     of a session the response is a 403 with code two_factor_required and an
//     opaque challenge. Clients that predate this feature show the message.
//  2. POST /auth/two-factor exchanges the challenge and a second factor for
//     the session.
//
// The challenge is a random string whose digest is stored, not a signed
// token: the auth middleware accepts any JWT signed with the session key that
// carries a subject, so a signed "pending" token could be mistaken for a
// session by a replica that has not been upgraded.
//
// Changing it (new recovery codes, turning it off) takes a second factor in
// the same request.
//
// Every failed second factor counts toward one per-account lockout, whichever
// method was tried and whichever flow it was tried in.

const (
	twoFactorRequiredCode         = "two_factor_required"
	twoFactorInvalidCode          = "invalid_code"
	twoFactorChallengeExpiredCode = "two_factor_challenge_expired"
	twoFactorLockedCode           = "two_factor_locked"
	twoFactorNotAvailableCode     = "two_factor_not_available"
	twoFactorAlreadyEnabledCode   = "two_factor_already_enabled"
	twoFactorNotEnabledCode       = "two_factor_not_enabled"
	twoFactorSetupExpiredCode     = "two_factor_setup_expired"

	twoFactorMethodTOTP         = "totp"
	twoFactorMethodRecoveryCode = "recovery_code"

	firstFactorEmail  = "email"
	firstFactorGoogle = "google"

	// loginChallengeTTL is how long a sign-in waits for its second factor.
	loginChallengeTTL = 10 * time.Minute
	// loginChallengeMaxAttempts caps second-factor attempts on one challenge;
	// after that the person signs in again from the first factor.
	loginChallengeMaxAttempts = 5
	loginChallengeBytes       = 32

	// totpSetupTTL is how long a started authenticator setup can be confirmed.
	totpSetupTTL = 15 * time.Minute

	twoFactorSetupCodeTTL      = 10 * time.Minute
	twoFactorSetupCodeInterval = 60 * time.Second

	twoFactorSessionOnlyMessage = "two-step verification can only be managed from a signed-in session"
	// twoFactorRequiredMessage is what a client that predates two-step
	// verification shows, so it says how to get in.
	twoFactorRequiredMessage     = "This account uses two-step verification. Update Multica, or sign in from your browser."
	twoFactorNotAvailableMessage = "two-step verification is not available on this server"
)

var errTwoFactorSetupChanged = errors.New("authenticator setup changed")

type TwoFactorStatusResponse struct {
	// Available is false when the server has two-step verification switched
	// off or has no key to seal authenticator secrets with.
	Available              bool    `json:"available"`
	Enabled                bool    `json:"enabled"`
	EnabledAt              *string `json:"enabled_at"`
	RecoveryCodesRemaining int64   `json:"recovery_codes_remaining"`
}

type TOTPSetupRequest struct {
	EmailCode string `json:"email_code"`
}

type TOTPSetupResponse struct {
	Secret     string `json:"secret"`
	OtpauthURL string `json:"otpauth_url"`
	ExpiresIn  int    `json:"expires_in"`
}

type TOTPConfirmRequest struct {
	Code string `json:"code"`
}

type RecoveryCodesResponse struct {
	RecoveryCodes []string `json:"recovery_codes"`
}

// SecondFactorRequest carries a second factor: a code and which method it
// belongs to.
type SecondFactorRequest struct {
	Method string `json:"method"`
	Code   string `json:"code"`
}

type TwoFactorLoginRequest struct {
	Challenge string `json:"challenge"`
	Method    string `json:"method"`
	Code      string `json:"code"`
}

// requireTwoFactorSession admits only a person signed in through a session.
// A personal access token is refused: it sits in a file on a machine, so it
// must not be able to change the factor that is meant to protect against a
// stolen file.
func requireTwoFactorSession(w http.ResponseWriter, r *http.Request) (string, bool) {
	if isMachineCredentialActor(r) || middleware.IsPersonalAccessToken(r.Context()) {
		writeError(w, http.StatusForbidden, twoFactorSessionOnlyMessage)
		return "", false
	}
	return requireUserID(w, r)
}

func (h *Handler) twoFactorSwitchedOn(ctx context.Context) bool {
	return featureflags.TwoFactorAuthEnabled(ctx, h.FeatureFlags)
}

// twoFactorAvailable reports whether two-step verification can be set up
// here: switched on, and with a key to seal authenticator secrets.
func (h *Handler) twoFactorAvailable(ctx context.Context) bool {
	return h.twoFactorSwitchedOn(ctx) && h.TwoFactorSecretBox != nil
}

func (h *Handler) requireTwoFactorAvailable(w http.ResponseWriter, r *http.Request) bool {
	if h.twoFactorAvailable(r.Context()) {
		return true
	}
	writeFeatureDisabled(w, twoFactorNotAvailableCode, twoFactorNotAvailableMessage)
	return false
}

func (h *Handler) twoFactorStatus(ctx context.Context, userID pgtype.UUID) (TwoFactorStatusResponse, error) {
	if !h.twoFactorSwitchedOn(ctx) {
		return TwoFactorStatusResponse{}, nil
	}
	status := TwoFactorStatusResponse{Available: h.TwoFactorSecretBox != nil}
	row, err := h.Queries.GetUserTwoFactor(ctx, userID)
	if isNotFound(err) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	remaining, err := h.Queries.CountUnusedUserRecoveryCodes(ctx, userID)
	if err != nil {
		return status, err
	}
	status.Enabled = true
	status.EnabledAt = timestampToPtr(row.EnabledAt)
	status.RecoveryCodesRemaining = remaining
	return status, nil
}

// GetTwoFactorStatus — GET /api/me/two-factor
func (h *Handler) GetTwoFactorStatus(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return
	}
	status, err := h.twoFactorStatus(r.Context(), user.ID)
	if err != nil {
		slog.Warn("two-step verification status failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load two-step verification")
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// twoFactorEnabled reports whether the account has two-step verification on,
// writing the response and returning ok=false when that cannot be read.
func (h *Handler) twoFactorEnabled(w http.ResponseWriter, r *http.Request, userID pgtype.UUID) (enabled, ok bool) {
	_, err := h.Queries.GetUserTwoFactor(r.Context(), userID)
	if isNotFound(err) {
		return false, true
	}
	if err != nil {
		slog.Warn("two-step verification lookup failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load two-step verification")
		return false, false
	}
	return true, true
}

// SendTwoFactorEmailCode — POST /api/me/two-factor/email-code
//
// The code is separate from sign-in codes: it is stored, rate-limited and
// redeemed under the two_factor purpose and keyed with its own digest key.
func (h *Handler) SendTwoFactorEmailCode(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return
	}
	if !h.requireTwoFactorAvailable(w, r) {
		return
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return
	}
	enabled, ok := h.twoFactorEnabled(w, r, user.ID)
	if !ok {
		return
	}
	if enabled {
		writeErrorCode(w, http.StatusConflict, twoFactorAlreadyEnabledCode, "two-step verification is already on")
		return
	}
	email := normalizeEmail(user.Email)

	latest, err := h.Queries.GetLatestCodeByEmail(r.Context(), db.GetLatestCodeByEmailParams{
		Email: email, Purpose: auth.VerificationPurposeTwoFactor,
	})
	if err == nil && time.Since(latest.CreatedAt.Time) < twoFactorSetupCodeInterval {
		writeError(w, http.StatusTooManyRequests, "please wait before requesting another code")
		return
	}

	code, err := generateCode()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate code")
		return
	}
	if err := h.Queries.InvalidateActiveVerificationCodes(r.Context(), db.InvalidateActiveVerificationCodesParams{
		Email: email, Purpose: auth.VerificationPurposeTwoFactor,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store verification code")
		return
	}
	if _, err := h.Queries.CreateVerificationCode(r.Context(), db.CreateVerificationCodeParams{
		Email:     email,
		CodeHash:  auth.HashVerificationCodeFor(auth.VerificationPurposeTwoFactor, email, code),
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(twoFactorSetupCodeTTL), Valid: true},
		Purpose:   auth.VerificationPurposeTwoFactor,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store verification code")
		return
	}
	if err := h.EmailService.SendTwoFactorSetupCode(service.TwoFactorCodeEmail{
		To:        email,
		Code:      code,
		Language:  user.Language.String,
		ExpiresIn: twoFactorSetupCodeTTL,
	}); err != nil {
		slog.Error("failed to send two-step verification setup code", "user_id", userID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to send verification code")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "Verification code sent"})
}

// redeemTwoFactorEmailCode checks and uses up the emailed setup code. It
// shares the per-email lockout with sign-in: failed attempts across every
// kind of emailed code count together.
func (h *Handler) redeemTwoFactorEmailCode(w http.ResponseWriter, r *http.Request, email, code string) bool {
	lockout, err := h.Queries.GetVerificationCodeLockout(r.Context(), email)
	if err != nil && !isNotFound(err) {
		writeError(w, http.StatusInternalServerError, "failed to verify code")
		return false
	}
	if err == nil && lockout.LockedUntil.Valid && lockout.LockedUntil.Time.After(time.Now()) {
		writeRetryAfter(w, time.Until(lockout.LockedUntil.Time))
		writeError(w, http.StatusTooManyRequests, "too many failed attempts, please try again later")
		return false
	}

	dbCode, err := h.Queries.ConsumeVerificationCodeAttempt(r.Context(), db.ConsumeVerificationCodeAttemptParams{
		Email: email, Purpose: auth.VerificationPurposeTwoFactor,
	})
	if err != nil {
		if isNotFound(err) {
			writeErrorCode(w, http.StatusBadRequest, twoFactorInvalidCode, "invalid or expired code")
			return false
		}
		writeError(w, http.StatusInternalServerError, "failed to verify code")
		return false
	}
	matched := isDevVerificationCode(code) ||
		auth.VerifyVerificationCodeHashFor(auth.VerificationPurposeTwoFactor, email, code, dbCode.CodeHash)
	if !matched {
		h.recordVerificationFailure(r.Context(), email)
		writeErrorCode(w, http.StatusBadRequest, twoFactorInvalidCode, "invalid or expired code")
		return false
	}
	used, err := h.Queries.MarkVerificationCodeUsed(r.Context(), dbCode.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to verify code")
		return false
	}
	if used == 0 {
		writeErrorCode(w, http.StatusBadRequest, twoFactorInvalidCode, "invalid or expired code")
		return false
	}
	if err := h.Queries.ResetVerificationCodeLockout(r.Context(), email); err != nil {
		slog.Warn("failed to reset verification code lockout", "error", err)
	}
	return true
}

// StartTOTPSetup — POST /api/me/two-factor/totp/setup
//
// Redeems the emailed code and returns a new authenticator secret. The secret
// is stored unconfirmed: two-step verification stays off until
// ConfirmTOTPSetup sees a code generated from it.
func (h *Handler) StartTOTPSetup(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return
	}
	if !h.requireTwoFactorAvailable(w, r) {
		return
	}
	var req TOTPSetupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	emailCode := strings.TrimSpace(req.EmailCode)
	if emailCode == "" {
		writeError(w, http.StatusBadRequest, "email_code is required")
		return
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return
	}
	enabled, ok := h.twoFactorEnabled(w, r, user.ID)
	if !ok {
		return
	}
	if enabled {
		writeErrorCode(w, http.StatusConflict, twoFactorAlreadyEnabledCode, "two-step verification is already on")
		return
	}
	email := normalizeEmail(user.Email)
	if !h.redeemTwoFactorEmailCode(w, r, email, emailCode) {
		return
	}

	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start setup")
		return
	}
	sealed, err := h.TwoFactorSecretBox.Seal([]byte(secret))
	if err != nil {
		slog.Error("two-step verification: seal authenticator secret failed", "user_id", userID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to start setup")
		return
	}
	stored, err := h.Queries.UpsertPendingUserTOTP(r.Context(), db.UpsertPendingUserTOTPParams{
		UserID: user.ID, SecretSealed: sealed,
	})
	if err != nil {
		slog.Warn("two-step verification: store authenticator secret failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start setup")
		return
	}
	if stored == 0 {
		// A confirmed secret appeared since the check above.
		writeErrorCode(w, http.StatusConflict, twoFactorAlreadyEnabledCode, "two-step verification is already on")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, TOTPSetupResponse{
		Secret:     secret,
		OtpauthURL: auth.TOTPURL(user.Email, secret),
		ExpiresIn:  int(totpSetupTTL / time.Second),
	})
}

// ConfirmTOTPSetup — POST /api/me/two-factor/totp/confirm
//
// A code from the authenticator proves it holds the secret. One transaction
// then confirms the secret, turns two-step verification on and stores a fresh
// set of recovery codes, which are returned here and nowhere else.
func (h *Handler) ConfirmTOTPSetup(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return
	}
	if !h.requireTwoFactorAvailable(w, r) {
		return
	}
	var req TOTPConfirmRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		writeError(w, http.StatusBadRequest, "code is required")
		return
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return
	}

	pending, err := h.Queries.GetUserTOTP(r.Context(), user.ID)
	if err != nil && !isNotFound(err) {
		writeError(w, http.StatusInternalServerError, "failed to confirm setup")
		return
	}
	if err == nil && pending.ConfirmedAt.Valid {
		writeErrorCode(w, http.StatusConflict, twoFactorAlreadyEnabledCode, "two-step verification is already on")
		return
	}
	if err != nil || time.Since(pending.CreatedAt.Time) > totpSetupTTL {
		writeErrorCode(w, http.StatusBadRequest, twoFactorSetupExpiredCode, "setup expired; start again")
		return
	}
	secret, err := h.TwoFactorSecretBox.Open(pending.SecretSealed)
	if err != nil {
		slog.Error("two-step verification: open authenticator secret failed", "user_id", userID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to confirm setup")
		return
	}
	step, matched, err := auth.MatchTOTP(string(secret), code, time.Now())
	if err != nil {
		slog.Error("two-step verification: stored authenticator secret is invalid", "user_id", userID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to confirm setup")
		return
	}
	if !matched {
		writeErrorCode(w, http.StatusBadRequest, twoFactorInvalidCode, "invalid code")
		return
	}

	codes, err := auth.GenerateRecoveryCodes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to confirm setup")
		return
	}
	if err := h.enableTwoFactor(r.Context(), user.ID, pending.SecretSealed, step, codes); err != nil {
		if errors.Is(err, errTwoFactorSetupChanged) {
			writeErrorCode(w, http.StatusBadRequest, twoFactorSetupExpiredCode, "setup expired; start again")
			return
		}
		slog.Warn("two-step verification: enable failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to confirm setup")
		return
	}

	slog.Info("two-step verification enabled", append(logger.RequestAttrs(r), "user_id", userID)...)
	h.notifyTwoFactor(user, service.TwoFactorEnabled, 0)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, RecoveryCodesResponse{RecoveryCodes: codes})
}

func (h *Handler) enableTwoFactor(ctx context.Context, userID pgtype.UUID, sealed []byte, step int64, codes []string) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	confirmed, err := qtx.ConfirmUserTOTP(ctx, db.ConfirmUserTOTPParams{
		Step: step, UserID: userID, SecretSealed: sealed,
	})
	if err != nil {
		return err
	}
	if confirmed == 0 {
		return errTwoFactorSetupChanged
	}
	if err := qtx.CreateUserTwoFactor(ctx, userID); err != nil {
		return err
	}
	if err := replaceRecoveryCodes(ctx, qtx, userID, codes); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func replaceRecoveryCodes(ctx context.Context, q *db.Queries, userID pgtype.UUID, codes []string) error {
	hashes := make([]string, 0, len(codes))
	for _, code := range codes {
		hashes = append(hashes, auth.HashRecoveryCode(code))
	}
	if err := q.DeleteUserRecoveryCodes(ctx, userID); err != nil {
		return err
	}
	return q.CreateUserRecoveryCodes(ctx, db.CreateUserRecoveryCodesParams{UserID: userID, CodeHashes: hashes})
}

type secondFactorOutcome int

const (
	secondFactorAccepted secondFactorOutcome = iota
	secondFactorRejected
	secondFactorLocked
	secondFactorNotEnabled
)

type secondFactorResult struct {
	outcome secondFactorOutcome
	// retryAfter is set when the outcome is secondFactorLocked.
	retryAfter time.Duration
	// usedRecoveryCode is set when a recovery code was accepted.
	usedRecoveryCode bool
}

// verifySecondFactor checks one second factor for an account and keeps the
// per-account lockout. A rejected attempt is counted; an accepted one clears
// the count. During a lockout nothing is checked, so the lock cannot be used
// to test codes.
func (h *Handler) verifySecondFactor(ctx context.Context, userID pgtype.UUID, method, code string) (secondFactorResult, error) {
	state, err := h.Queries.GetUserTwoFactor(ctx, userID)
	if isNotFound(err) {
		return secondFactorResult{outcome: secondFactorNotEnabled}, nil
	}
	if err != nil {
		return secondFactorResult{}, err
	}
	if state.LockedUntil.Valid && state.LockedUntil.Time.After(time.Now()) {
		return secondFactorResult{outcome: secondFactorLocked, retryAfter: time.Until(state.LockedUntil.Time)}, nil
	}

	var accepted bool
	switch method {
	case twoFactorMethodTOTP:
		accepted, err = h.acceptTOTP(ctx, userID, code)
	case twoFactorMethodRecoveryCode:
		accepted, err = h.redeemRecoveryCode(ctx, userID, code)
	}
	if err != nil {
		return secondFactorResult{}, err
	}
	if !accepted {
		threshold, duration := h.verificationLockoutPolicy()
		if err := h.Queries.RecordSecondFactorFailure(ctx, db.RecordSecondFactorFailureParams{
			LockoutThreshold: threshold,
			LockoutSeconds:   duration.Seconds(),
			UserID:           userID,
		}); err != nil {
			slog.Warn("failed to record second factor failure", "error", err)
		}
		return secondFactorResult{outcome: secondFactorRejected}, nil
	}
	if err := h.Queries.ResetSecondFactorFailures(ctx, userID); err != nil {
		slog.Warn("failed to reset second factor failures", "error", err)
	}
	return secondFactorResult{
		outcome:          secondFactorAccepted,
		usedRecoveryCode: method == twoFactorMethodRecoveryCode,
	}, nil
}

// acceptTOTP accepts an authenticator code once: a code for a step that was
// already used, or an earlier one, is refused even though it still matches.
func (h *Handler) acceptTOTP(ctx context.Context, userID pgtype.UUID, code string) (bool, error) {
	row, err := h.Queries.GetUserTOTP(ctx, userID)
	if isNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !row.ConfirmedAt.Valid {
		return false, nil
	}
	if h.TwoFactorSecretBox == nil {
		return false, errors.New("two-step verification: " + auth.TwoFactorSecretKeyEnv + " is not configured, cannot check authenticator codes")
	}
	secret, err := h.TwoFactorSecretBox.Open(row.SecretSealed)
	if err != nil {
		return false, err
	}
	step, matched, err := auth.MatchTOTP(string(secret), code, time.Now())
	if err != nil || !matched {
		return false, err
	}
	advanced, err := h.Queries.AdvanceUserTOTPStep(ctx, db.AdvanceUserTOTPStepParams{Step: step, UserID: userID})
	if err != nil {
		return false, err
	}
	return advanced == 1, nil
}

func (h *Handler) redeemRecoveryCode(ctx context.Context, userID pgtype.UUID, code string) (bool, error) {
	hash := auth.HashRecoveryCode(code)
	if hash == "" {
		return false, nil
	}
	redeemed, err := h.Queries.RedeemUserRecoveryCode(ctx, db.RedeemUserRecoveryCodeParams{UserID: userID, CodeHash: hash})
	if err != nil {
		return false, err
	}
	return redeemed == 1, nil
}

func validSecondFactorMethod(method string) bool {
	return method == twoFactorMethodTOTP || method == twoFactorMethodRecoveryCode
}

func writeRetryAfter(w http.ResponseWriter, wait time.Duration) {
	seconds := int(math.Ceil(wait.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
}

// writeSecondFactorFailure answers every outcome except an accepted factor.
func writeSecondFactorFailure(w http.ResponseWriter, result secondFactorResult) {
	switch result.outcome {
	case secondFactorLocked:
		writeRetryAfter(w, result.retryAfter)
		writeErrorCode(w, http.StatusTooManyRequests, twoFactorLockedCode, "too many failed attempts, please try again later")
	case secondFactorNotEnabled:
		writeErrorCode(w, http.StatusConflict, twoFactorNotEnabledCode, "two-step verification is not on")
	default:
		writeErrorCode(w, http.StatusBadRequest, twoFactorInvalidCode, "invalid code")
	}
}

// confirmSecondFactor reads a second factor from the request body and checks
// it for the signed-in account. It is the gate in front of every change to
// two-step verification.
func (h *Handler) confirmSecondFactor(w http.ResponseWriter, r *http.Request) (db.User, bool) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return db.User{}, false
	}
	if !h.twoFactorSwitchedOn(r.Context()) {
		writeFeatureDisabled(w, twoFactorNotAvailableCode, twoFactorNotAvailableMessage)
		return db.User{}, false
	}
	var req SecondFactorRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return db.User{}, false
	}
	code := strings.TrimSpace(req.Code)
	if !validSecondFactorMethod(req.Method) || code == "" {
		writeError(w, http.StatusBadRequest, "method and code are required")
		return db.User{}, false
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return db.User{}, false
	}
	result, err := h.verifySecondFactor(r.Context(), user.ID, req.Method, code)
	if err != nil {
		slog.Error("two-step verification: second factor check failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to verify code")
		return db.User{}, false
	}
	if result.outcome != secondFactorAccepted {
		writeSecondFactorFailure(w, result)
		return db.User{}, false
	}
	// A recovery code spent here gets no notice of its own: the change it
	// authorizes sends one, and that change replaces or removes the codes.
	return user, true
}

// RegenerateRecoveryCodes — POST /api/me/two-factor/recovery-codes
func (h *Handler) RegenerateRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	user, ok := h.confirmSecondFactor(w, r)
	if !ok {
		return
	}
	codes, err := auth.GenerateRecoveryCodes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate recovery codes")
		return
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate recovery codes")
		return
	}
	defer tx.Rollback(r.Context())
	if err := replaceRecoveryCodes(r.Context(), h.Queries.WithTx(tx), user.ID, codes); err != nil {
		slog.Warn("two-step verification: replace recovery codes failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to generate recovery codes")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate recovery codes")
		return
	}

	slog.Info("two-step verification recovery codes regenerated", append(logger.RequestAttrs(r), "user_id", uuidToString(user.ID))...)
	h.notifyTwoFactor(user, service.TwoFactorRecoveryCodesRenewed, 0)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, RecoveryCodesResponse{RecoveryCodes: codes})
}

// DisableTwoFactor — POST /api/me/two-factor/disable
func (h *Handler) DisableTwoFactor(w http.ResponseWriter, r *http.Request) {
	user, ok := h.confirmSecondFactor(w, r)
	if !ok {
		return
	}
	if err := h.removeTwoFactor(r.Context(), user.ID); err != nil {
		slog.Warn("two-step verification: disable failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to turn off two-step verification")
		return
	}
	slog.Info("two-step verification disabled", append(logger.RequestAttrs(r), "user_id", uuidToString(user.ID))...)
	h.notifyTwoFactor(user, service.TwoFactorDisabled, 0)

	status, err := h.twoFactorStatus(r.Context(), user.ID)
	if err != nil {
		// It is off; only the summary could not be read back.
		status = TwoFactorStatusResponse{Available: h.TwoFactorSecretBox != nil}
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *Handler) removeTwoFactor(ctx context.Context, userID pgtype.UUID) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := twofactor.Remove(ctx, h.Queries.WithTx(tx), userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// notifyTwoFactor emails the account owner about a change. It never fails the
// request: the change already happened, and the notice is how the owner hears
// about one they did not make.
func (h *Handler) notifyTwoFactor(user db.User, event service.TwoFactorEvent, recoveryCodesLeft int) {
	if err := h.EmailService.SendTwoFactorNotice(service.TwoFactorNoticeEmail{
		To:                user.Email,
		Language:          user.Language.String,
		Event:             event,
		At:                time.Now(),
		RecoveryCodesLeft: recoveryCodesLeft,
	}); err != nil {
		slog.Warn("failed to send two-step verification notice", "user_id", uuidToString(user.ID), "event", string(event), "error", err)
	}
}

func (h *Handler) notifyRecoveryCodeUsed(ctx context.Context, user db.User) {
	remaining, err := h.Queries.CountUnusedUserRecoveryCodes(ctx, user.ID)
	if err != nil {
		slog.Warn("failed to count recovery codes", "error", err)
	}
	h.notifyTwoFactor(user, service.TwoFactorRecoveryCodeUsed, int(remaining))
}

// requireSecondFactorForLogin is called by every sign-in once its first
// factor passed. For an account with two-step verification on it answers the
// request with a challenge instead of a session and returns true; the caller
// must then return without issuing anything.
//
// A failure to read the account's state is answered as an error, never as
// "no second factor needed".
func (h *Handler) requireSecondFactorForLogin(w http.ResponseWriter, r *http.Request, user db.User, firstFactor string) bool {
	if !h.twoFactorSwitchedOn(r.Context()) {
		return false
	}
	enabled, ok := h.twoFactorEnabled(w, r, user.ID)
	if !ok {
		return true
	}
	if !enabled {
		return false
	}

	raw := make([]byte, loginChallengeBytes)
	if _, err := rand.Read(raw); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start two-step verification")
		return true
	}
	challenge := base64.RawURLEncoding.EncodeToString(raw)

	// Best effort: a failed sweep only leaves rows that can no longer be used.
	if err := h.Queries.DeleteExpiredLoginChallenges(r.Context()); err != nil {
		slog.Warn("two-step verification: failed to sweep expired challenges", append(logger.RequestAttrs(r), "error", err)...)
	}
	if err := h.Queries.CreateLoginChallenge(r.Context(), db.CreateLoginChallengeParams{
		TokenHash:   auth.HashToken(challenge),
		UserID:      user.ID,
		FirstFactor: firstFactor,
		TtlSeconds:  loginChallengeTTL.Seconds(),
	}); err != nil {
		slog.Warn("two-step verification: failed to store challenge", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start two-step verification")
		return true
	}

	slog.Info("sign-in waiting for second factor", append(logger.RequestAttrs(r), "user_id", uuidToString(user.ID), "first_factor", firstFactor)...)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusForbidden, map[string]any{
		"error":      twoFactorRequiredMessage,
		"code":       twoFactorRequiredCode,
		"challenge":  challenge,
		"methods":    []string{twoFactorMethodTOTP, twoFactorMethodRecoveryCode},
		"expires_in": int(loginChallengeTTL / time.Second),
	})
	return true
}

func writeLoginChallengeExpired(w http.ResponseWriter) {
	writeErrorCode(w, http.StatusBadRequest, twoFactorChallengeExpiredCode, "sign-in expired; sign in again")
}

// CompleteTwoFactorLogin — POST /auth/two-factor
//
// Exchanges a challenge from the first step and a second factor for the
// session the first step withheld.
func (h *Handler) CompleteTwoFactorLogin(w http.ResponseWriter, r *http.Request) {
	var req TwoFactorLoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	challenge := strings.TrimSpace(req.Challenge)
	code := strings.TrimSpace(req.Code)
	if challenge == "" || code == "" || !validSecondFactorMethod(req.Method) {
		writeError(w, http.StatusBadRequest, "challenge, method and code are required")
		return
	}
	if !h.twoFactorSwitchedOn(r.Context()) {
		// Switched off since the first step: signing in again needs no second
		// factor.
		writeLoginChallengeExpired(w)
		return
	}

	tokenHash := auth.HashToken(challenge)
	pending, err := h.Queries.ConsumeLoginChallengeAttempt(r.Context(), db.ConsumeLoginChallengeAttemptParams{
		TokenHash: tokenHash, MaxAttempts: loginChallengeMaxAttempts,
	})
	if err != nil {
		if isNotFound(err) {
			writeLoginChallengeExpired(w)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to verify code")
		return
	}

	user, err := h.Queries.GetUser(r.Context(), pending.UserID)
	if err != nil {
		if isNotFound(err) {
			writeLoginChallengeExpired(w)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to verify code")
		return
	}
	// The first step checked these; the account may have changed since.
	if user.DeletedAt.Valid {
		writeLoginChallengeExpired(w)
		return
	}
	if !auth.IsEmailAccessAllowed(user.Email) {
		writeError(w, http.StatusForbidden, ErrEmailNotAllowed.Error())
		return
	}

	result, err := h.verifySecondFactor(r.Context(), user.ID, req.Method, code)
	if err != nil {
		slog.Error("two-step verification: second factor check failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to verify code")
		return
	}
	switch result.outcome {
	case secondFactorAccepted:
	case secondFactorNotEnabled:
		// Turned off since the first step; a fresh sign-in gets a session.
		writeLoginChallengeExpired(w)
		return
	default:
		writeSecondFactorFailure(w, result)
		return
	}

	completed, err := h.Queries.CompleteLoginChallenge(r.Context(), tokenHash)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to verify code")
		return
	}
	if completed == 0 {
		writeLoginChallengeExpired(w)
		return
	}
	if result.usedRecoveryCode {
		h.notifyRecoveryCodeUsed(r.Context(), user)
	}

	tokenString, err := h.issueJWT(user)
	if err != nil {
		if errors.Is(err, auth.ErrTemporarilyDisabledUser) {
			writeError(w, http.StatusForbidden, auth.TemporarilyDisabledUserError)
			return
		}
		slog.Warn("two-step sign-in failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}
	if err := auth.SetAuthCookies(w, tokenString); err != nil {
		slog.Warn("failed to set auth cookies", "error", err)
	}
	if h.CFSigner != nil {
		for _, cookie := range h.CFSigner.SignedCookies(time.Now().Add(auth.AuthTokenTTL())) {
			http.SetCookie(w, cookie)
		}
	}

	slog.Info("user logged in with second factor", append(logger.RequestAttrs(r),
		"user_id", uuidToString(user.ID), "first_factor", pending.FirstFactor, "second_factor", req.Method)...)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, LoginResponse{
		Token: tokenString,
		User:  h.userToResponse(user),
	})
}
