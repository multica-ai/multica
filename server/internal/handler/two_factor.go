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
// email code or Google sign-in: a passkey, a code from an authenticator app
// (TOTP), or one of its recovery codes. Passkeys are in
// two_factor_passkey.go. The flows are:
//
// Turning it on (a signed-in session only, never a token):
//
//  1. POST /api/me/two-factor/email-code — a code is emailed, under its own
//     purpose. Asking for the email again stops a stolen session from binding
//     someone else's authenticator or passkey to the account.
//  2. The email code is redeemed to start setting up one method: an
//     authenticator app (POST /api/me/two-factor/totp/setup) or a passkey
//     (POST /api/me/two-factor/passkeys/register/begin). Nothing is on yet.
//  3. The method proves itself: a code from the authenticator
//     (POST .../totp/confirm) or the new passkey's signature
//     (POST .../passkeys/register/finish). Two-step verification turns on
//     and the recovery codes are returned, once.
//
// Signing in:
//
//  1. POST /auth/verify-code or /auth/google passes the first factor. Instead
//     of a session the response is a 403 with code two_factor_required and an
//     opaque challenge. Clients that predate this feature show the message.
//  2. POST /auth/two-factor exchanges the challenge and a second factor for
//     the session.
//
// Or with a passkey alone (POST /auth/passkey/begin, then /finish), which
// takes no second step: see two_factor_passkey.go.
//
// The challenge is a random string whose digest is stored, not a signed
// token: the auth middleware accepts any JWT signed with the session key that
// carries a subject, so a signed "pending" token could be mistaken for a
// session by a replica that has not been upgraded.
//
// Changing it (another method, removing one, new recovery codes, turning it
// off) takes a second factor in the same request.
//
// A wrong code counts toward one per-account lockout, whichever kind of code
// it was and whichever flow it was tried in. A passkey cannot be guessed, so
// it neither counts toward that lockout nor is held back by it.
//
// Every transaction that changes what an account can pass the second step
// with takes the account's lock (LockUserTwoFactor) before anything else:
// starting to add a method, finishing it (takeTwoFactor), removing one
// (removeMethod), replacing the recovery codes, and turning it off, resetting
// it or deleting the account (twofactor.Remove). They therefore run one after
// another, each seeing what the one before it left. The lock is not a row, so
// it also holds while two-step verification is off and the first method is
// being added.
//
// What authorizes a change is checked before the lock is taken: the emailed
// code while two-step verification is off, a second factor while it is on.
// That check belongs to one period (twoFactorPeriod): off, or one stretch of
// it being on. Once the lock is held the change goes ahead only if the
// account is still in that period (lockTwoFactorPeriod). A reset that lands
// between the check and the lock therefore ends the request, whether it is
// about to store a setup, finish one, or change what is there. Turning it
// off, and turning it on, also delete the setups still in progress, so one
// that was stored cannot be finished in another period either.
//
// Checking a factor writes too, outside the lock: the count of failed
// attempts, the step of an accepted authenticator code, the recovery code or
// passkey that was used. Each of those writes names what the factor was
// checked against (the period, the secret, the row itself), so it changes
// nothing once that is gone.
//
// A method counts only where it works. An authenticator app whose secret
// this server cannot open, because the key that sealed it is missing or was
// replaced, stays on the account and is shown in settings, but it is not
// offered at sign-in and is not what keeps the account's last passkey from
// being removed.

const (
	twoFactorRequiredCode         = "two_factor_required"
	twoFactorInvalidCode          = "invalid_code"
	twoFactorChallengeExpiredCode = "two_factor_challenge_expired"
	twoFactorLockedCode           = "two_factor_locked"
	twoFactorNotAvailableCode     = "two_factor_not_available"
	twoFactorAlreadyEnabledCode   = "two_factor_already_enabled"
	twoFactorNotEnabledCode       = "two_factor_not_enabled"
	twoFactorSetupExpiredCode     = "two_factor_setup_expired"
	twoFactorLastMethodCode       = "two_factor_last_method"

	twoFactorMethodPasskey      = "passkey"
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
	totpNotAvailableMessage      = "authenticator apps are not available on this server"
	twoFactorLastMethodMessage   = "this is the only way left to pass the second step; turn two-step verification off instead"
)

var (
	// errTwoFactorSetupChanged: the account is no longer as the request found
	// it when it checked what authorizes its change.
	errTwoFactorSetupChanged = errors.New("two-step verification changed since the request was authorized")
	errTwoFactorLastMethod   = errors.New("last second-factor method")
	errTwoFactorMethodGone   = errors.New("second-factor method not found")
)

type TwoFactorStatusResponse struct {
	// Available is false when the server has two-step verification switched
	// off, or when the account has it off and the server can set up neither
	// method.
	Available              bool    `json:"available"`
	Enabled                bool    `json:"enabled"`
	EnabledAt              *string `json:"enabled_at"`
	RecoveryCodesRemaining int64   `json:"recovery_codes_remaining"`
	// TOTPAvailable is false when the server cannot check authenticator codes
	// for this account: it has no key to seal their secrets with, or the key
	// it has does not open the secret the account set up. Such an account
	// still has TOTPEnabled, and cannot use it.
	TOTPAvailable bool    `json:"totp_available"`
	TOTPEnabled   bool    `json:"totp_enabled"`
	TOTPEnabledAt *string `json:"totp_enabled_at"`
	// PasskeysAvailable is false when the app is not served from an address
	// passkeys work on.
	PasskeysAvailable bool              `json:"passkeys_available"`
	Passkeys          []PasskeyResponse `json:"passkeys"`
}

// MethodSetupRequest starts adding a method. While two-step verification is
// off it carries the emailed code; once it is on, a second factor.
type MethodSetupRequest struct {
	EmailCode string `json:"email_code"`
	SecondFactorRequest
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

// SecondFactorRequest carries a second factor: a code and the kind of code it
// is, or a passkey's answer (credential) to the challenge of a ceremony that
// a "begin" request started.
type SecondFactorRequest struct {
	Method     string          `json:"method"`
	Code       string          `json:"code"`
	Ceremony   string          `json:"ceremony"`
	Credential json.RawMessage `json:"credential"`
}

// complete reports whether the request names a method and carries what that
// method needs.
func (p SecondFactorRequest) complete() bool {
	switch p.Method {
	case twoFactorMethodTOTP, twoFactorMethodRecoveryCode:
		return strings.TrimSpace(p.Code) != ""
	case twoFactorMethodPasskey:
		return strings.TrimSpace(p.Ceremony) != "" && len(p.Credential) > 0
	}
	return false
}

type TwoFactorLoginRequest struct {
	Challenge string `json:"challenge"`
	SecondFactorRequest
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

// requireTwoFactorSwitchedOn refuses the request when the server has two-step
// verification switched off.
func (h *Handler) requireTwoFactorSwitchedOn(w http.ResponseWriter, r *http.Request) bool {
	if h.twoFactorSwitchedOn(r.Context()) {
		return true
	}
	writeFeatureDisabled(w, twoFactorNotAvailableCode, twoFactorNotAvailableMessage)
	return false
}

// requireTOTPAvailable refuses the request unless authenticator apps can be
// set up here: switched on, and with a key to seal their secrets.
func (h *Handler) requireTOTPAvailable(w http.ResponseWriter, r *http.Request) bool {
	if !h.requireTwoFactorSwitchedOn(w, r) {
		return false
	}
	if h.TwoFactorSecretBox == nil {
		writeFeatureDisabled(w, twoFactorNotAvailableCode, totpNotAvailableMessage)
		return false
	}
	return true
}

// twoFactorOffStatus is the status of an account with two-step verification
// off: only what the server offers.
func (h *Handler) twoFactorOffStatus(ctx context.Context) TwoFactorStatusResponse {
	status := TwoFactorStatusResponse{Passkeys: []PasskeyResponse{}}
	if !h.twoFactorSwitchedOn(ctx) {
		return status
	}
	status.TOTPAvailable = h.TwoFactorSecretBox != nil
	status.PasskeysAvailable = h.Passkeys != nil
	status.Available = status.TOTPAvailable || status.PasskeysAvailable
	return status
}

func (h *Handler) twoFactorStatus(ctx context.Context, userID pgtype.UUID) (TwoFactorStatusResponse, error) {
	status := h.twoFactorOffStatus(ctx)
	if !h.twoFactorSwitchedOn(ctx) {
		return status, nil
	}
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
	methods, err := h.accountMethods(ctx, h.Queries, userID)
	if err != nil {
		return status, err
	}
	// An account that has it on always sees its settings, so it can turn it
	// off with a recovery code on a server that can no longer set it up.
	status.Available = true
	status.Enabled = true
	status.EnabledAt = timestampToPtr(row.EnabledAt)
	status.RecoveryCodesRemaining = remaining
	// The authenticator app is reported for as long as it is set up.
	// TOTPAvailable says whether its codes can be checked here.
	if methods.totp != nil {
		status.TOTPEnabled = true
		status.TOTPEnabledAt = timestampToPtr(methods.totp.ConfirmedAt)
		status.TOTPAvailable = methods.totpUsable
	}
	for _, passkey := range methods.passkeys {
		status.Passkeys = append(status.Passkeys, passkeyToResponse(passkey.row))
	}
	return status, nil
}

// confirmedTOTP returns the account's authenticator app, or nil when it has
// none or only a setup that was never confirmed.
func (h *Handler) confirmedTOTP(ctx context.Context, userID pgtype.UUID) (*db.UserTotp, error) {
	row, err := h.Queries.GetUserTOTP(ctx, userID)
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !row.ConfirmedAt.Valid {
		return nil, nil
	}
	return &row, nil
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
	if !h.twoFactorOffStatus(r.Context()).Available {
		writeFeatureDisabled(w, twoFactorNotAvailableCode, twoFactorNotAvailableMessage)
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

// authorizeMethodSetup decides who may start adding a method. While two-step
// verification is off that is whoever can read the account's mailbox right
// now, shown by the emailed code. Once it is on, it is whoever holds one of
// the account's factors: the mailbox alone must not be enough to add one.
//
// It returns the period that was checked against. The setup may be stored
// only while the account is still in it.
func (h *Handler) authorizeMethodSetup(w http.ResponseWriter, r *http.Request, user db.User, req MethodSetupRequest) (twoFactorPeriod, bool) {
	enabled, ok := h.twoFactorEnabled(w, r, user.ID)
	if !ok {
		return twoFactorPeriod{}, false
	}
	if enabled {
		if !req.SecondFactorRequest.complete() {
			writeError(w, http.StatusBadRequest, "a second factor is required")
			return twoFactorPeriod{}, false
		}
		return h.checkSecondFactor(w, r, user, req.SecondFactorRequest)
	}
	emailCode := strings.TrimSpace(req.EmailCode)
	if emailCode == "" {
		writeError(w, http.StatusBadRequest, "email_code is required")
		return twoFactorPeriod{}, false
	}
	// Off, as read above, before the code is spent.
	return twoFactorPeriod{}, h.redeemTwoFactorEmailCode(w, r, normalizeEmail(user.Email), emailCode)
}

// StartTOTPSetup — POST /api/me/two-factor/totp/setup
//
// Returns a new authenticator secret. The secret is stored unconfirmed: it
// counts for nothing until ConfirmTOTPSetup sees a code generated from it.
func (h *Handler) StartTOTPSetup(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return
	}
	if !h.requireTOTPAvailable(w, r) {
		return
	}
	var req MethodSetupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return
	}
	// Checked before the code or factor is spent on a request that cannot
	// succeed.
	existing, err := h.confirmedTOTP(r.Context(), user.ID)
	if err != nil {
		slog.Warn("two-step verification lookup failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start setup")
		return
	}
	if existing != nil {
		writeErrorCode(w, http.StatusConflict, twoFactorAlreadyEnabledCode, "an authenticator app is already set up")
		return
	}
	seen, ok := h.authorizeMethodSetup(w, r, user, req)
	if !ok {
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
	stored, err := h.storePendingTOTP(r.Context(), user.ID, sealed, seen)
	if errors.Is(err, errTwoFactorSetupChanged) {
		writeErrorCode(w, http.StatusBadRequest, twoFactorSetupExpiredCode, "setup expired; start again")
		return
	}
	if err != nil {
		slog.Warn("two-step verification: store authenticator secret failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start setup")
		return
	}
	if !stored {
		// A confirmed secret appeared since the check above.
		writeErrorCode(w, http.StatusConflict, twoFactorAlreadyEnabledCode, "an authenticator app is already set up")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, TOTPSetupResponse{
		Secret:     secret,
		OtpauthURL: auth.TOTPURL(user.Email, secret),
		ExpiresIn:  int(totpSetupTTL / time.Second),
	})
}

// storePendingTOTP stores the secret of a setup that was just authorized, if
// the account is still in the period seen that the authorization was checked
// against. stored is false when a confirmed secret is in the way.
func (h *Handler) storePendingTOTP(ctx context.Context, userID pgtype.UUID, sealed []byte, seen twoFactorPeriod) (stored bool, err error) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	if err := lockTwoFactorPeriod(ctx, qtx, userID, seen); err != nil {
		return false, err
	}
	rows, err := qtx.UpsertPendingUserTOTP(ctx, db.UpsertPendingUserTOTPParams{UserID: userID, SecretSealed: sealed})
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return rows == 1, nil
}

// ConfirmTOTPSetup — POST /api/me/two-factor/totp/confirm
//
// A code from the authenticator proves it holds the secret. One transaction
// then confirms the secret and, when this is the account's first method,
// turns two-step verification on and stores a fresh set of recovery codes,
// which are returned here and nowhere else. For a method added later the list
// is empty.
func (h *Handler) ConfirmTOTPSetup(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return
	}
	if !h.requireTOTPAvailable(w, r) {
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

	// Read before the setup is: confirmTOTP confirms it only in this period.
	seen, err := readTwoFactorPeriod(r.Context(), h.Queries, user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to confirm setup")
		return
	}
	pending, err := h.Queries.GetUserTOTP(r.Context(), user.ID)
	if err != nil && !isNotFound(err) {
		writeError(w, http.StatusInternalServerError, "failed to confirm setup")
		return
	}
	if err == nil && pending.ConfirmedAt.Valid {
		writeErrorCode(w, http.StatusConflict, twoFactorAlreadyEnabledCode, "an authenticator app is already set up")
		return
	}
	if err != nil || time.Since(pending.CreatedAt.Time) > totpSetupTTL {
		writeErrorCode(w, http.StatusBadRequest, twoFactorSetupExpiredCode, "setup expired; start again")
		return
	}
	secret, err := h.openTOTPSecret(pending)
	if err != nil {
		// Sealed with a key this server no longer has. A new setup is sealed
		// with the one it has now.
		writeErrorCode(w, http.StatusBadRequest, twoFactorSetupExpiredCode, "setup expired; start again")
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

	codes, err := h.confirmTOTP(r.Context(), user.ID, pending.SecretSealed, step, seen)
	if err != nil {
		if errors.Is(err, errTwoFactorSetupChanged) {
			writeErrorCode(w, http.StatusBadRequest, twoFactorSetupExpiredCode, "setup expired; start again")
			return
		}
		slog.Warn("two-step verification: confirm authenticator failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to confirm setup")
		return
	}

	if len(codes) > 0 {
		slog.Info("two-step verification enabled", append(logger.RequestAttrs(r), "user_id", userID, "method", twoFactorMethodTOTP)...)
		h.notifyTwoFactor(r.Context(), user, service.TwoFactorEnabled, 0)
	} else {
		slog.Info("two-step verification authenticator added", append(logger.RequestAttrs(r), "user_id", userID)...)
		h.notifyTwoFactor(r.Context(), user, service.TwoFactorAuthenticatorAdded, 0)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, RecoveryCodesResponse{RecoveryCodes: codes})
}

// confirmTOTP confirms the authenticator setup and turns two-step
// verification on when it was off. It returns the recovery codes of an
// account that was just turned on, and an empty list otherwise. seen is the
// period the request read the setup in.
func (h *Handler) confirmTOTP(ctx context.Context, userID pgtype.UUID, sealed []byte, step int64, seen twoFactorPeriod) ([]string, error) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	turnedOn, err := takeTwoFactor(ctx, qtx, userID, seen)
	if err != nil {
		return nil, err
	}
	confirmed, err := qtx.ConfirmUserTOTP(ctx, db.ConfirmUserTOTPParams{
		Step: step, UserID: userID, SecretSealed: sealed,
	})
	if err != nil {
		return nil, err
	}
	if confirmed == 0 {
		return nil, errTwoFactorSetupChanged
	}
	codes, err := firstRecoveryCodes(ctx, qtx, userID, turnedOn)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return codes, nil
}

// twoFactorPeriod is where an account's two-step verification stands: off
// (the zero value), or one stretch of it being on. Turning it off and on
// again starts another stretch, with another id.
//
// A request reads the period before it checks what authorizes its change, and
// passes it to lockTwoFactorPeriod when it comes to make the change. On and
// off alone would not do: an account that was reset and set up again is on in
// both, with none of the factors the request was checked against.
//
// Off is one period however often the account was on in between. What
// authorizes a change while it is off is a code sent to the account's email,
// and that proves the same thing before and after.
type twoFactorPeriod struct {
	id pgtype.UUID
}

func (p twoFactorPeriod) on() bool { return p.id.Valid }

// readTwoFactorPeriod reports the period the account is in.
func readTwoFactorPeriod(ctx context.Context, q *db.Queries, userID pgtype.UUID) (twoFactorPeriod, error) {
	state, err := q.GetUserTwoFactor(ctx, userID)
	if isNotFound(err) {
		return twoFactorPeriod{}, nil
	}
	if err != nil {
		return twoFactorPeriod{}, err
	}
	return twoFactorPeriod{id: state.PeriodID}, nil
}

// lockTwoFactorPeriod opens a transaction that changes an account's two-step
// verification: it takes the account's lock, then requires the account to be
// in the period seen, the one the request was authorized in. It returns
// errTwoFactorSetupChanged when it is not.
//
// The account may also have been deleted while this waited for the lock.
// Deletion removes everything stored here and has to be the last word, so a
// change that would land after it is refused the same way.
func lockTwoFactorPeriod(ctx context.Context, qtx *db.Queries, userID pgtype.UUID, seen twoFactorPeriod) error {
	if err := qtx.LockUserTwoFactor(ctx, userID); err != nil {
		return err
	}
	deletedAt, err := qtx.GetUserDeletedAt(ctx, userID)
	if err != nil && !isNotFound(err) {
		return err
	}
	if err != nil || deletedAt.Valid {
		return errTwoFactorSetupChanged
	}
	current, err := readTwoFactorPeriod(ctx, qtx, userID)
	if err != nil {
		return err
	}
	if current != seen {
		return errTwoFactorSetupChanged
	}
	return nil
}

// takeTwoFactor opens a transaction that adds a method: lockTwoFactorPeriod,
// and then it turns two-step verification on when the period is the one in
// which it is off, and reports that it did.
func takeTwoFactor(ctx context.Context, qtx *db.Queries, userID pgtype.UUID, seen twoFactorPeriod) (turnedOn bool, err error) {
	if err := lockTwoFactorPeriod(ctx, qtx, userID, seen); err != nil {
		return false, err
	}
	if seen.on() {
		return false, nil
	}
	created, err := qtx.CreateUserTwoFactor(ctx, userID)
	if err != nil {
		return false, err
	}
	if created != 1 {
		return false, errTwoFactorSetupChanged
	}
	return true, nil
}

// firstRecoveryCodes runs after a method was stored, in the same transaction.
// For the method that turned two-step verification on it returns the
// account's new recovery codes; for a later one it changes nothing and
// returns an empty list.
//
// Turning it on also drops every other setup still in progress. Those were
// started with the emailed code alone, and from here on adding a method takes
// a second factor.
func firstRecoveryCodes(ctx context.Context, qtx *db.Queries, userID pgtype.UUID, turnedOn bool) ([]string, error) {
	if !turnedOn {
		return []string{}, nil
	}
	if err := qtx.DeletePendingUserTOTP(ctx, userID); err != nil {
		return nil, err
	}
	if err := qtx.DeletePasskeyCeremoniesByPurpose(ctx, db.DeletePasskeyCeremoniesByPurposeParams{
		UserID: userID, Purpose: passkeyCeremonyRegister,
	}); err != nil {
		return nil, err
	}
	codes, err := auth.GenerateRecoveryCodes()
	if err != nil {
		return nil, err
	}
	if err := replaceRecoveryCodes(ctx, qtx, userID, codes); err != nil {
		return nil, err
	}
	return codes, nil
}

// replaceRecoveryCodes swaps the account's whole set for codes. The caller
// holds the account's lock: without it two replacements that overlap would
// each delete the old set and each leave their own.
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
	secondFactorPasskeyRejected
	secondFactorLocked
	secondFactorNotEnabled
	// secondFactorMethodUnavailable: the server cannot check this kind of
	// factor, so nothing was checked.
	secondFactorMethodUnavailable
)

type secondFactorResult struct {
	outcome secondFactorOutcome
	// retryAfter is set when the outcome is secondFactorLocked.
	retryAfter time.Duration
	// period is the one the factor was checked in, set when the outcome is
	// secondFactorAccepted. It was read before the factor was looked at.
	period twoFactorPeriod
}

// verifySecondFactor checks one second factor for an account. scope says
// which passkey ceremony the request may answer.
//
// For a code it also keeps the per-account lockout: a rejected code is
// counted, an accepted one clears the count, and during a lockout no code is
// checked, so the lock cannot be used to test codes. A passkey stays outside
// the lockout in both directions; see the file comment.
//
// An accepted recovery code is spent whatever becomes of the request it came
// with, so the account's owner is told here and not by the caller: a setup
// that is abandoned, or a sign-in that fails a step later, has still used it.
func (h *Handler) verifySecondFactor(ctx context.Context, user db.User, proof SecondFactorRequest, scope passkeyCeremonyScope) (secondFactorResult, error) {
	userID := user.ID
	state, err := h.Queries.GetUserTwoFactor(ctx, userID)
	if isNotFound(err) {
		return secondFactorResult{outcome: secondFactorNotEnabled}, nil
	}
	if err != nil {
		return secondFactorResult{}, err
	}
	accepted := secondFactorResult{outcome: secondFactorAccepted, period: twoFactorPeriod{id: state.PeriodID}}
	if proof.Method == twoFactorMethodPasskey {
		ok, err := h.acceptPasskey(ctx, userID, scope, proof)
		if err != nil {
			return secondFactorResult{}, err
		}
		if !ok {
			return secondFactorResult{outcome: secondFactorPasskeyRejected}, nil
		}
		return accepted, nil
	}
	if proof.Method == twoFactorMethodTOTP && h.TwoFactorSecretBox == nil {
		// Not a wrong code: nothing here can tell.
		return secondFactorResult{outcome: secondFactorMethodUnavailable}, nil
	}
	if state.LockedUntil.Valid && state.LockedUntil.Time.After(time.Now()) {
		return secondFactorResult{outcome: secondFactorLocked, retryAfter: time.Until(state.LockedUntil.Time)}, nil
	}

	code := strings.TrimSpace(proof.Code)
	var matched bool
	switch proof.Method {
	case twoFactorMethodTOTP:
		matched, err = h.acceptTOTP(ctx, userID, code)
		if errors.Is(err, errTOTPUnreadable) {
			// Not a wrong code either: this server cannot open the secret.
			return secondFactorResult{outcome: secondFactorMethodUnavailable}, nil
		}
	case twoFactorMethodRecoveryCode:
		matched, err = h.redeemRecoveryCode(ctx, userID, code)
	}
	if err != nil {
		return secondFactorResult{}, err
	}
	if !matched {
		threshold, duration := h.verificationLockoutPolicy()
		if err := h.Queries.RecordSecondFactorFailure(ctx, db.RecordSecondFactorFailureParams{
			LockoutThreshold: threshold,
			LockoutSeconds:   duration.Seconds(),
			UserID:           userID,
			PeriodID:         state.PeriodID,
		}); err != nil {
			slog.Warn("failed to record second factor failure", "error", err)
		}
		return secondFactorResult{outcome: secondFactorRejected}, nil
	}
	if err := h.Queries.ResetSecondFactorFailures(ctx, db.ResetSecondFactorFailuresParams{
		UserID: userID, PeriodID: state.PeriodID,
	}); err != nil {
		slog.Warn("failed to reset second factor failures", "error", err)
	}
	if proof.Method == twoFactorMethodRecoveryCode {
		h.notifyRecoveryCodeUsed(ctx, user, state.PeriodID)
	}
	return accepted, nil
}

// errTOTPUnreadable: the account has an authenticator app, and this server
// cannot open its secret.
var errTOTPUnreadable = errors.New("authenticator secret cannot be opened")

// openTOTPSecret opens the secret of an authenticator app. It fails with
// errTOTPUnreadable when the server has no key, or has one that did not seal
// this secret: the key was replaced without re-sealing what the old one
// sealed (rekey_secrets).
func (h *Handler) openTOTPSecret(row db.UserTotp) ([]byte, error) {
	if h.TwoFactorSecretBox == nil {
		return nil, errTOTPUnreadable
	}
	secret, err := h.TwoFactorSecretBox.Open(row.SecretSealed)
	if err != nil {
		slog.Warn("two-step verification: an authenticator secret does not open with "+auth.TwoFactorSecretKeyEnv,
			"user_id", uuidToString(row.UserID), "error", err)
		return nil, errTOTPUnreadable
	}
	return secret, nil
}

// acceptTOTP accepts an authenticator code once: a code for a step that was
// already used, or an earlier one, is refused even though it still matches.
// It fails with errTOTPUnreadable when the code cannot be checked here.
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
	secret, err := h.openTOTPSecret(row)
	if err != nil {
		return false, err
	}
	step, matched, err := auth.MatchTOTP(string(secret), code, time.Now())
	if err != nil || !matched {
		return false, err
	}
	advanced, err := h.Queries.AdvanceUserTOTPStep(ctx, db.AdvanceUserTOTPStepParams{
		Step: step, UserID: userID, SecretSealed: row.SecretSealed,
	})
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
	case secondFactorPasskeyRejected:
		writeErrorCode(w, http.StatusBadRequest, passkeyFailedCode, "the passkey could not be verified")
	case secondFactorMethodUnavailable:
		writeFeatureDisabled(w, twoFactorNotAvailableCode, totpNotAvailableMessage)
	default:
		writeErrorCode(w, http.StatusBadRequest, twoFactorInvalidCode, "invalid code")
	}
}

// confirmSecondFactor reads a second factor from the request body and checks
// it for the signed-in account. It is the gate in front of every change to
// two-step verification whose request carries nothing else. It returns the
// period the factor was checked in.
func (h *Handler) confirmSecondFactor(w http.ResponseWriter, r *http.Request) (db.User, twoFactorPeriod, bool) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return db.User{}, twoFactorPeriod{}, false
	}
	if !h.requireTwoFactorSwitchedOn(w, r) {
		return db.User{}, twoFactorPeriod{}, false
	}
	var req SecondFactorRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return db.User{}, twoFactorPeriod{}, false
	}
	if !req.complete() {
		writeError(w, http.StatusBadRequest, "a second factor is required")
		return db.User{}, twoFactorPeriod{}, false
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return db.User{}, twoFactorPeriod{}, false
	}
	seen, ok := h.checkSecondFactor(w, r, user, req)
	if !ok {
		return db.User{}, twoFactorPeriod{}, false
	}
	return user, seen, true
}

// checkSecondFactor checks a second factor for a change the signed-in account
// is making to its own two-step verification, and answers the request when
// the factor is not accepted. It returns the period the factor was checked
// in: the change it authorizes is for that period only.
func (h *Handler) checkSecondFactor(w http.ResponseWriter, r *http.Request, user db.User, proof SecondFactorRequest) (twoFactorPeriod, bool) {
	result, err := h.verifySecondFactor(r.Context(), user, proof, passkeyCeremonyScope{purpose: passkeyCeremonyVerify})
	if err != nil {
		slog.Error("two-step verification: second factor check failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to verify the second factor")
		return twoFactorPeriod{}, false
	}
	if result.outcome != secondFactorAccepted {
		writeSecondFactorFailure(w, result)
		return twoFactorPeriod{}, false
	}
	return result.period, true
}

// RegenerateRecoveryCodes — POST /api/me/two-factor/recovery-codes
func (h *Handler) RegenerateRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	user, seen, ok := h.confirmSecondFactor(w, r)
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
	qtx := h.Queries.WithTx(tx)
	if err := lockTwoFactorPeriod(r.Context(), qtx, user.ID, seen); err != nil {
		if errors.Is(err, errTwoFactorSetupChanged) {
			// Turned off, or reset, since the second factor was checked.
			writeSecondFactorFailure(w, secondFactorResult{outcome: secondFactorNotEnabled})
			return
		}
		slog.Warn("two-step verification: replace recovery codes failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to generate recovery codes")
		return
	}
	if err := replaceRecoveryCodes(r.Context(), qtx, user.ID, codes); err != nil {
		slog.Warn("two-step verification: replace recovery codes failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to generate recovery codes")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate recovery codes")
		return
	}

	slog.Info("two-step verification recovery codes regenerated", append(logger.RequestAttrs(r), "user_id", uuidToString(user.ID))...)
	h.notifyTwoFactor(r.Context(), user, service.TwoFactorRecoveryCodesRenewed, 0)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, RecoveryCodesResponse{RecoveryCodes: codes})
}

// DisableTwoFactor — POST /api/me/two-factor/disable
func (h *Handler) DisableTwoFactor(w http.ResponseWriter, r *http.Request) {
	user, seen, ok := h.confirmSecondFactor(w, r)
	if !ok {
		return
	}
	if err := h.removeTwoFactor(r.Context(), user.ID, seen); err != nil {
		if errors.Is(err, errTwoFactorSetupChanged) {
			// Already turned off, or reset, since the second factor was
			// checked: what the request asked to turn off is gone.
			writeSecondFactorFailure(w, secondFactorResult{outcome: secondFactorNotEnabled})
			return
		}
		slog.Warn("two-step verification: disable failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to turn off two-step verification")
		return
	}
	slog.Info("two-step verification disabled", append(logger.RequestAttrs(r), "user_id", uuidToString(user.ID))...)
	h.notifyTwoFactor(r.Context(), user, service.TwoFactorDisabled, 0)

	status, err := h.twoFactorStatus(r.Context(), user.ID)
	if err != nil {
		// It is off; only the summary could not be read back.
		status = h.twoFactorOffStatus(r.Context())
	}
	writeJSON(w, http.StatusOK, status)
}

// RemoveTOTP — POST /api/me/two-factor/totp/remove
//
// Removes the authenticator app from an account that keeps a passkey. The
// last method cannot be removed this way: that is turning two-step
// verification off, which also clears the recovery codes. An authenticator
// app this server can no longer check codes for can be removed like any
// other.
func (h *Handler) RemoveTOTP(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return
	}
	if !h.requireTwoFactorSwitchedOn(w, r) {
		return
	}
	var req SecondFactorRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !req.complete() {
		writeError(w, http.StatusBadRequest, "a second factor is required")
		return
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return
	}
	// decide refuses a removal that cannot go ahead. It runs before the
	// factor is spent, and again under the lock.
	decide := func(methods accountMethods) error {
		switch {
		case methods.totp == nil:
			return errTwoFactorMethodGone
		case len(methods.passkeys) == 0:
			return errTwoFactorLastMethod
		}
		return nil
	}
	current, err := h.accountMethods(r.Context(), h.Queries, user.ID)
	if err == nil {
		err = decide(current)
	}
	if !h.writeRemoveMethodError(w, r, err) {
		return
	}
	seen, ok := h.checkSecondFactor(w, r, user, req)
	if !ok {
		return
	}

	err = h.removeMethod(r.Context(), user.ID, seen, func(qtx *db.Queries, methods accountMethods) error {
		if err := decide(methods); err != nil {
			return err
		}
		return qtx.DeleteUserTOTP(r.Context(), user.ID)
	})
	if !h.writeRemoveMethodError(w, r, err) {
		return
	}
	slog.Info("two-step verification authenticator removed", append(logger.RequestAttrs(r), "user_id", userID)...)
	h.notifyTwoFactor(r.Context(), user, service.TwoFactorAuthenticatorRemoved, 0)
	h.writeTwoFactorStatus(w, r, user.ID)
}

// accountMethods is what an account has to pass the second step with, apart
// from recovery codes. Removing a method, the methods a sign-in offers and
// the status settings show all read it, so they agree on what works.
type accountMethods struct {
	// totp is the authenticator app the account set up, nil when it has none.
	totp *db.UserTotp
	// totpUsable is false when there is no authenticator app, or when this
	// server cannot open its secret (openTOTPSecret) and so cannot check a
	// code.
	totpUsable bool
	// passkeys are the ones that work here: see listPasskeys.
	passkeys []storedPasskey
}

// removeMethod runs remove with the account's methods as they stand under
// the account's lock, so two removals cannot each count the other's method as
// the one that stays. seen is the period the request's second factor was
// checked in.
func (h *Handler) removeMethod(ctx context.Context, userID pgtype.UUID, seen twoFactorPeriod, remove func(qtx *db.Queries, methods accountMethods) error) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	if err := lockTwoFactorPeriod(ctx, qtx, userID, seen); err != nil {
		if errors.Is(err, errTwoFactorSetupChanged) {
			// Turned off, or reset, since the second factor was checked:
			// the method that was to be removed went with it.
			return errTwoFactorMethodGone
		}
		return err
	}
	methods, err := h.accountMethods(ctx, qtx, userID)
	if err != nil {
		return err
	}
	if err := remove(qtx, methods); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (h *Handler) accountMethods(ctx context.Context, q *db.Queries, userID pgtype.UUID) (accountMethods, error) {
	var methods accountMethods
	totp, err := q.GetUserTOTP(ctx, userID)
	if err != nil && !isNotFound(err) {
		return methods, err
	}
	// A setup that was never confirmed is not a method.
	if err == nil && totp.ConfirmedAt.Valid {
		methods.totp = &totp
		_, unreadable := h.openTOTPSecret(totp)
		methods.totpUsable = unreadable == nil
	}
	methods.passkeys, err = h.listPasskeysWith(ctx, q, userID)
	return methods, err
}

// writeRemoveMethodError answers a failed removal and reports whether the
// removal succeeded.
func (h *Handler) writeRemoveMethodError(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, errTwoFactorLastMethod):
		writeErrorCode(w, http.StatusConflict, twoFactorLastMethodCode, twoFactorLastMethodMessage)
	case errors.Is(err, errTwoFactorMethodGone):
		writeError(w, http.StatusNotFound, "not found")
	default:
		slog.Warn("two-step verification: remove method failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to remove")
	}
	return false
}

// writeTwoFactorStatus answers a change that already happened with the
// account's status after it.
func (h *Handler) writeTwoFactorStatus(w http.ResponseWriter, r *http.Request, userID pgtype.UUID) {
	status, err := h.twoFactorStatus(r.Context(), userID)
	if err != nil {
		slog.Warn("two-step verification status failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load two-step verification")
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// removeTwoFactor turns two-step verification off for the period seen, the
// one the request's second factor was checked in.
func (h *Handler) removeTwoFactor(ctx context.Context, userID pgtype.UUID, seen twoFactorPeriod) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if err := lockTwoFactorPeriod(ctx, qtx, userID, seen); err != nil {
		return err
	}
	if _, err := twofactor.Remove(ctx, qtx, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// notifyTwoFactor emails the account owner about a change. It never fails the
// request: the change already happened, and the notice is how the owner hears
// about one they did not make.
//
// Every change goes through here, so this is also where it enters the
// security audit trail.
func (h *Handler) notifyTwoFactor(ctx context.Context, user db.User, event service.TwoFactorEvent, recoveryCodesLeft int) {
	h.auditTwoFactorChange(ctx, user, event)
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

// notifyRecoveryCodeUsed tells the account's owner that one of their recovery
// codes was just spent, and how many the account has left. periodID is the
// period the code was accepted in: when the account has left it (it was reset
// meanwhile), the codes it has now belong to another period and the notice
// gives no count. Codes that were replaced within the period are counted as
// they stand, since that is what the account has.
func (h *Handler) notifyRecoveryCodeUsed(ctx context.Context, user db.User, periodID pgtype.UUID) {
	left := -1
	unused, err := h.Queries.CountUnusedUserRecoveryCodesInPeriod(ctx, db.CountUnusedUserRecoveryCodesInPeriodParams{
		UserID: user.ID, PeriodID: periodID,
	})
	switch {
	case err == nil:
		left = int(unused)
	case !isNotFound(err):
		slog.Warn("failed to count recovery codes", "error", err)
	}
	h.notifyTwoFactor(ctx, user, service.TwoFactorRecoveryCodeUsed, left)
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

	methods, err := h.signInMethods(r.Context(), user.ID)
	if err != nil {
		slog.Warn("two-step verification lookup failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start two-step verification")
		return true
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
		"methods":    methods,
		"expires_in": int(loginChallengeTTL / time.Second),
	})
	return true
}

// signInMethods lists what the account can pass the second step with here,
// the preferred method first. A recovery code always works.
func (h *Handler) signInMethods(ctx context.Context, userID pgtype.UUID) ([]string, error) {
	account, err := h.accountMethods(ctx, h.Queries, userID)
	if err != nil {
		return nil, err
	}
	methods := make([]string, 0, 3)
	if len(account.passkeys) > 0 {
		methods = append(methods, twoFactorMethodPasskey)
	}
	if account.totpUsable {
		methods = append(methods, twoFactorMethodTOTP)
	}
	return append(methods, twoFactorMethodRecoveryCode), nil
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
	if challenge == "" || !req.SecondFactorRequest.complete() {
		writeError(w, http.StatusBadRequest, "challenge and a second factor are required")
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
		h.auditLoginFailedForUser(r, user, firstFactorLoginMethod(pending.FirstFactor), loginFailureEmailNotAllowed)
		writeError(w, http.StatusForbidden, ErrEmailNotAllowed.Error())
		return
	}

	result, err := h.verifySecondFactor(r.Context(), user, req.SecondFactorRequest,
		passkeyCeremonyScope{purpose: passkeyCeremonySignIn, loginTokenHash: tokenHash})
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
		h.auditLoginFailedForUser(r, user, firstFactorLoginMethod(pending.FirstFactor), loginFailureSecondFactor)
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

	if !h.writeSession(w, r, user, firstFactorLoginMethod(pending.FirstFactor), map[string]any{"second_factor": req.Method}) {
		return
	}
	slog.Info("user logged in with second factor", append(logger.RequestAttrs(r),
		"user_id", uuidToString(user.ID), "first_factor", pending.FirstFactor, "second_factor", req.Method)...)
}

// writeSession answers a sign-in that has passed everything it needed with
// the account's session: the token, the auth cookies and the signed-in user.
// When the session cannot be issued it answers with the error instead and
// returns false. Either way the sign-in is audited as method, with details.
func (h *Handler) writeSession(w http.ResponseWriter, r *http.Request, user db.User, method string, details map[string]any) bool {
	cookieToken, tokenString, err := h.issueLoginSessions(user)
	if err != nil {
		if reason := loginFailureReason(err); reason != "" {
			h.auditLoginFailedForUser(r, user, method, reason)
		}
		if errors.Is(err, auth.ErrTemporarilyDisabledUser) {
			writeError(w, http.StatusForbidden, auth.TemporarilyDisabledUserError)
			return false
		}
		slog.Warn("sign-in failed to issue a token", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return false
	}
	if err := auth.SetAuthCookies(w, cookieToken); err != nil {
		slog.Warn("failed to set auth cookies", "error", err)
	}
	if h.CFSigner != nil {
		for _, cookie := range h.CFSigner.SignedCookies(time.Now().Add(auth.AuthTokenTTL())) {
			http.SetCookie(w, cookie)
		}
	}
	h.auditLoginSucceeded(r, user, method, details)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, LoginResponse{
		Token: tokenString,
		User:  h.userToResponse(user),
	})
	return true
}
