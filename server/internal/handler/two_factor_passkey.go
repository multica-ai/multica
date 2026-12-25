package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Passkeys (MUL-11964): a second factor next to authenticator codes, and a
// way to sign in on their own. See two_factor.go for the flows they take part
// in.
//
// A passkey signs a challenge the server hands out, so everything it does
// takes two requests, a ceremony:
//
//   - "begin" stores what the WebAuthn library needs to check the answer
//     (user_passkey_ceremony) and returns the options for the browser.
//   - The request that carries the browser's answer names the ceremony. The
//     ceremony is deleted as it is read, so a challenge is answered once.
//
// A ceremony belongs to one purpose and cannot be answered for another:
//
//   - register: adding a passkey (BeginPasskeyRegistration,
//     FinishPasskeyRegistration).
//   - verify: a signed-in account proving a second factor for a change to its
//     own two-step verification (BeginPasskeyVerification, then any request
//     that takes a second factor).
//   - sign_in: the second step of one pending sign-in
//     (BeginPasskeySignIn, then CompleteTwoFactorLogin).
//   - direct_sign_in: a sign-in the passkey answers on its own
//     (BeginDirectPasskeySignIn, CompleteDirectPasskeySignIn). It is the one
//     ceremony started before any account is known.
//
// Every ceremony asks for user verification: the device checks a fingerprint,
// a face or a PIN before it signs. That is why a passkey can stand in for
// both steps of a sign-in: the device is something the person has, and what
// unlocks it is something they are or know.

const (
	passkeyFailedCode            = "passkey_failed"
	passkeysNotAvailableCode     = "passkeys_not_available"
	passkeyLimitReachedCode      = "passkey_limit_reached"
	passkeyAlreadyRegisteredCode = "passkey_already_registered"
	passkeyNotRegisteredCode     = "passkey_not_registered"

	passkeyCeremonyRegister = "register"
	passkeyCeremonyVerify   = "verify"
	passkeyCeremonySignIn   = "sign_in"
	// passkeyCeremonyDirectSignIn has no passkeyCeremonyScope: it belongs to
	// no account, and has its own queries.
	passkeyCeremonyDirectSignIn = "direct_sign_in"

	// maxPasskeysPerAccount bounds what one account stores and what a sign-in
	// lists for the browser to choose from.
	maxPasskeysPerAccount = 10
	passkeyNameMaxLength  = 64
	defaultPasskeyName    = "Passkey"

	passkeysNotAvailableMessage = "passkeys are not available on this server"
)

var (
	errPasskeyLimitReached      = errors.New("passkey limit reached")
	errPasskeyAlreadyRegistered = errors.New("passkey already registered")
	errPasskeyAccountUnknown    = errors.New("no account for this passkey")
)

type PasskeyResponse struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	CreatedAt  string  `json:"created_at"`
	LastUsedAt *string `json:"last_used_at"`
}

// PasskeyCeremonyResponse starts a ceremony. Options goes to the browser's
// WebAuthn call as it is; Ceremony comes back with the browser's answer.
type PasskeyCeremonyResponse struct {
	Ceremony  string `json:"ceremony"`
	Options   any    `json:"options"`
	ExpiresIn int    `json:"expires_in"`
}

type PasskeyRegistrationFinishRequest struct {
	Ceremony   string          `json:"ceremony"`
	Credential json.RawMessage `json:"credential"`
	Name       string          `json:"name"`
}

type PasskeyRegistrationResponse struct {
	Passkey PasskeyResponse `json:"passkey"`
	// RecoveryCodes is not empty only when this passkey turned two-step
	// verification on.
	RecoveryCodes []string `json:"recovery_codes"`
}

type PasskeyRenameRequest struct {
	Name string `json:"name"`
}

type PasskeySignInBeginRequest struct {
	Challenge string `json:"challenge"`
}

// DirectPasskeySignInRequest is a passkey's answer to a ceremony started from
// the sign-in page.
type DirectPasskeySignInRequest struct {
	Ceremony   string          `json:"ceremony"`
	Credential json.RawMessage `json:"credential"`
}

// passkeyCeremonyScope is what a ceremony was started for. A sign_in ceremony
// also belongs to one pending sign-in, named by the digest of its challenge.
type passkeyCeremonyScope struct {
	purpose        string
	loginTokenHash string
}

func (s passkeyCeremonyScope) loginToken() pgtype.Text {
	return pgtype.Text{String: s.loginTokenHash, Valid: s.loginTokenHash != ""}
}

// storedPasskey is a passkey row with its credential record decoded.
type storedPasskey struct {
	row        db.UserPasskey
	credential webauthn.Credential
}

// passkeyUser is an account as the WebAuthn library sees it.
type passkeyUser struct {
	id          []byte
	name        string
	displayName string
	credentials []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return u.id }
func (u passkeyUser) WebAuthnName() string                       { return u.name }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.displayName }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

// newPasskeyUser describes an account to the library. The user handle is the
// account ID: it is stable, says nothing about the person, and is what a
// passkey hands back to name its account.
func newPasskeyUser(userID pgtype.UUID, email, name string, passkeys []storedPasskey) passkeyUser {
	if strings.TrimSpace(name) == "" {
		name = email
	}
	credentials := make([]webauthn.Credential, 0, len(passkeys))
	for _, passkey := range passkeys {
		credentials = append(credentials, passkey.credential)
	}
	return passkeyUser{id: userID.Bytes[:], name: email, displayName: name, credentials: credentials}
}

func passkeyToResponse(row db.UserPasskey) PasskeyResponse {
	return PasskeyResponse{
		ID:         uuidToString(row.ID),
		Name:       row.Name,
		CreatedAt:  timestampToString(row.CreatedAt),
		LastUsedAt: timestampToPtr(row.LastUsedAt),
	}
}

func (h *Handler) requirePasskeysAvailable(w http.ResponseWriter, r *http.Request) bool {
	if !h.requireTwoFactorSwitchedOn(w, r) {
		return false
	}
	if h.Passkeys == nil {
		writeFeatureDisabled(w, passkeysNotAvailableCode, passkeysNotAvailableMessage)
		return false
	}
	return true
}

// listPasskeys returns the passkeys an account can use here, oldest first:
// none when the server cannot do passkeys, and only those registered for its
// current relying party ID.
func (h *Handler) listPasskeys(ctx context.Context, userID pgtype.UUID) ([]storedPasskey, error) {
	return h.listPasskeysWith(ctx, h.Queries, userID)
}

func (h *Handler) listPasskeysWith(ctx context.Context, q *db.Queries, userID pgtype.UUID) ([]storedPasskey, error) {
	if h.Passkeys == nil {
		return nil, nil
	}
	rows, err := q.ListUserPasskeys(ctx, db.ListUserPasskeysParams{UserID: userID, RpID: h.Passkeys.Config.RPID})
	if err != nil {
		return nil, err
	}
	passkeys := make([]storedPasskey, 0, len(rows))
	for _, row := range rows {
		var credential webauthn.Credential
		if err := json.Unmarshal(row.Credential, &credential); err != nil {
			// Left out rather than failing the account: one unreadable
			// record must not take the other methods down with it.
			slog.Error("two-step verification: stored passkey is unreadable", "passkey_id", uuidToString(row.ID), "error", err)
			continue
		}
		passkeys = append(passkeys, storedPasskey{row: row, credential: credential})
	}
	return passkeys, nil
}

// startPasskeyCeremony stores a ceremony and returns its ID. It replaces the
// account's earlier ceremony of the same scope, so only the latest challenge
// can be answered.
func (h *Handler) startPasskeyCeremony(ctx context.Context, userID pgtype.UUID, scope passkeyCeremonyScope, session *webauthn.SessionData) (string, error) {
	h.sweepPasskeyCeremonies(ctx)
	return storePasskeyCeremony(ctx, h.Queries, userID, scope, session)
}

// startPasskeyRegistration stores the ceremony of a passkey setup that was
// just authorized, if the account is still in the period seen that the
// authorization was checked against. It fails with errTwoFactorSetupChanged
// when it is not.
func (h *Handler) startPasskeyRegistration(ctx context.Context, userID pgtype.UUID, session *webauthn.SessionData, seen twoFactorPeriod) (string, error) {
	h.sweepPasskeyCeremonies(ctx)
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	if err := lockTwoFactorPeriod(ctx, qtx, userID, seen); err != nil {
		return "", err
	}
	ceremony, err := storePasskeyCeremony(ctx, qtx, userID, passkeyCeremonyScope{purpose: passkeyCeremonyRegister}, session)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return ceremony, nil
}

// sweepPasskeyCeremonies is best effort: a failed sweep only leaves rows that
// can no longer be used.
func (h *Handler) sweepPasskeyCeremonies(ctx context.Context) {
	if err := h.Queries.DeleteExpiredPasskeyCeremonies(ctx); err != nil {
		slog.Warn("two-step verification: failed to sweep expired passkey ceremonies", "error", err)
	}
}

// storePasskeyCeremony replaces the account's ceremony of this scope with a
// new one and returns its ID.
func storePasskeyCeremony(ctx context.Context, q *db.Queries, userID pgtype.UUID, scope passkeyCeremonyScope, session *webauthn.SessionData) (string, error) {
	raw, err := json.Marshal(session)
	if err != nil {
		return "", err
	}
	if err := q.ReplacePasskeyCeremonies(ctx, db.ReplacePasskeyCeremoniesParams{
		UserID: userID, Purpose: scope.purpose, LoginTokenHash: scope.loginToken(),
	}); err != nil {
		return "", err
	}
	id, err := q.CreatePasskeyCeremony(ctx, db.CreatePasskeyCeremonyParams{
		UserID:         userID,
		Purpose:        scope.purpose,
		LoginTokenHash: scope.loginToken(),
		Session:        raw,
		TtlSeconds:     auth.PasskeyCeremonyTTL.Seconds(),
	})
	if err != nil {
		return "", err
	}
	return uuidToString(id), nil
}

// takePasskeyCeremony reads a ceremony and deletes it, so its challenge is
// answered once. It returns nil when there is no live ceremony with that ID
// for this account and scope.
func (h *Handler) takePasskeyCeremony(ctx context.Context, userID pgtype.UUID, scope passkeyCeremonyScope, ceremonyID string) (*webauthn.SessionData, error) {
	id, err := util.ParseUUID(strings.TrimSpace(ceremonyID))
	if err != nil {
		return nil, nil
	}
	row, err := h.Queries.TakePasskeyCeremony(ctx, db.TakePasskeyCeremonyParams{
		ID: id, UserID: userID, Purpose: scope.purpose, LoginTokenHash: scope.loginToken(),
	})
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var session webauthn.SessionData
	if err := json.Unmarshal(row.Session, &session); err != nil {
		return nil, err
	}
	return &session, nil
}

func writePasskeyCeremony(w http.ResponseWriter, ceremony string, options any) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, PasskeyCeremonyResponse{
		Ceremony:  ceremony,
		Options:   options,
		ExpiresIn: int(auth.PasskeyCeremonyTTL / time.Second),
	})
}

// passkeyErrorAttrs adds what the library says about a rejected ceremony to a
// log line. None of it is returned to the client.
func passkeyErrorAttrs(err error) []any {
	attrs := []any{"error", err}
	var detailed *protocol.Error
	if errors.As(err, &detailed) {
		attrs = append(attrs, "details", detailed.Details, "info", detailed.DevInfo)
	}
	return attrs
}

// passkeyName cleans a name a person gave a passkey. An empty name gets the
// default; ok is false when the name is too long.
func passkeyName(raw string) (name string, ok bool) {
	name = strings.TrimSpace(raw)
	if name == "" {
		return defaultPasskeyName, true
	}
	return name, utf8.RuneCountInString(name) <= passkeyNameMaxLength
}

// BeginPasskeyRegistration — POST /api/me/two-factor/passkeys/register/begin
//
// Starts adding a passkey: for an account with two-step verification off this
// redeems the emailed code, otherwise it takes a second factor.
func (h *Handler) BeginPasskeyRegistration(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return
	}
	if !h.requirePasskeysAvailable(w, r) {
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
	// succeed, and again when the passkey is stored.
	passkeys, err := h.listPasskeys(r.Context(), user.ID)
	if err != nil {
		slog.Warn("two-step verification lookup failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start passkey setup")
		return
	}
	if len(passkeys) >= maxPasskeysPerAccount {
		writeErrorCode(w, http.StatusConflict, passkeyLimitReachedCode, "this account has the most passkeys it can have")
		return
	}
	seen, ok := h.authorizeMethodSetup(w, r, user, req)
	if !ok {
		return
	}

	account := newPasskeyUser(user.ID, user.Email, user.Name, passkeys)
	// Listing the account's passkeys stops an authenticator that already
	// holds one from creating a second.
	creation, session, err := h.Passkeys.BeginRegistration(account,
		webauthn.WithExclusions(webauthn.Credentials(account.credentials).CredentialDescriptors()))
	if err != nil {
		slog.Error("two-step verification: begin passkey registration failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start passkey setup")
		return
	}
	ceremony, err := h.startPasskeyRegistration(r.Context(), user.ID, session, seen)
	if errors.Is(err, errTwoFactorSetupChanged) {
		writeErrorCode(w, http.StatusBadRequest, twoFactorSetupExpiredCode, "setup expired; start again")
		return
	}
	if err != nil {
		slog.Warn("two-step verification: store passkey ceremony failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start passkey setup")
		return
	}
	writePasskeyCeremony(w, ceremony, creation.Response)
}

// FinishPasskeyRegistration — POST /api/me/two-factor/passkeys/register/finish
//
// The new passkey's answer proves it holds the key. One transaction stores it
// and, when this is the account's first method, turns two-step verification
// on and stores a fresh set of recovery codes, which are returned here and
// nowhere else.
func (h *Handler) FinishPasskeyRegistration(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return
	}
	if !h.requirePasskeysAvailable(w, r) {
		return
	}
	var req PasskeyRegistrationFinishRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.Ceremony) == "" || len(req.Credential) == 0 {
		writeError(w, http.StatusBadRequest, "ceremony and credential are required")
		return
	}
	name, ok := passkeyName(req.Name)
	if !ok {
		writeError(w, http.StatusBadRequest, "name is too long")
		return
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return
	}

	// Read before the ceremony is taken: storePasskey stores the passkey only
	// in this period.
	seen, err := readTwoFactorPeriod(r.Context(), h.Queries, user.ID)
	if err != nil {
		slog.Warn("two-step verification lookup failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to add the passkey")
		return
	}
	session, err := h.takePasskeyCeremony(r.Context(), user.ID, passkeyCeremonyScope{purpose: passkeyCeremonyRegister}, req.Ceremony)
	if err != nil {
		slog.Warn("two-step verification: read passkey ceremony failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to add the passkey")
		return
	}
	if session == nil {
		writeErrorCode(w, http.StatusBadRequest, twoFactorSetupExpiredCode, "setup expired; start again")
		return
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(req.Credential)
	if err != nil {
		slog.Info("two-step verification: passkey registration could not be read", append(logger.RequestAttrs(r), passkeyErrorAttrs(err)...)...)
		writeErrorCode(w, http.StatusBadRequest, passkeyFailedCode, "the passkey could not be verified")
		return
	}
	account := newPasskeyUser(user.ID, user.Email, user.Name, nil)
	credential, err := h.Passkeys.CreateCredential(account, *session, parsed)
	if err != nil {
		slog.Info("two-step verification: passkey registration rejected", append(logger.RequestAttrs(r), passkeyErrorAttrs(err)...)...)
		writeErrorCode(w, http.StatusBadRequest, passkeyFailedCode, "the passkey could not be verified")
		return
	}

	row, codes, err := h.storePasskey(r.Context(), user.ID, credential, name, seen)
	switch {
	case errors.Is(err, errPasskeyLimitReached):
		writeErrorCode(w, http.StatusConflict, passkeyLimitReachedCode, "this account has the most passkeys it can have")
		return
	case errors.Is(err, errPasskeyAlreadyRegistered):
		writeErrorCode(w, http.StatusConflict, passkeyAlreadyRegisteredCode, "this passkey is already registered")
		return
	case errors.Is(err, errTwoFactorSetupChanged):
		writeErrorCode(w, http.StatusBadRequest, twoFactorSetupExpiredCode, "setup expired; start again")
		return
	case err != nil:
		slog.Warn("two-step verification: store passkey failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to add the passkey")
		return
	}

	if len(codes) > 0 {
		slog.Info("two-step verification enabled", append(logger.RequestAttrs(r), "user_id", userID, "method", twoFactorMethodPasskey)...)
		h.notifyTwoFactor(r.Context(), user, service.TwoFactorEnabled, 0)
	} else {
		slog.Info("two-step verification passkey added", append(logger.RequestAttrs(r), "user_id", userID)...)
		h.notifyTwoFactor(r.Context(), user, service.TwoFactorPasskeyAdded, 0)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, PasskeyRegistrationResponse{Passkey: passkeyToResponse(row), RecoveryCodes: codes})
}

// storePasskey stores a verified passkey and turns two-step verification on
// when it was off. It returns the recovery codes of an account that was just
// turned on, and an empty list otherwise.
//
// seen is the period the account was in before the request took its
// ceremony. Turning two-step verification on or off drops the ceremonies
// started before, because what authorized them (the emailed code while it is
// off, a second factor while it is on) no longer fits. A ceremony taken just
// before such a change escapes that, so the change is caught here instead:
// the passkey is stored only if the account is still in that period.
func (h *Handler) storePasskey(ctx context.Context, userID pgtype.UUID, credential *webauthn.Credential, name string, seen twoFactorPeriod) (db.UserPasskey, []string, error) {
	raw, err := json.Marshal(credential)
	if err != nil {
		return db.UserPasskey{}, nil, err
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.UserPasskey{}, nil, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	turnedOn, err := takeTwoFactor(ctx, qtx, userID, seen)
	if err != nil {
		return db.UserPasskey{}, nil, err
	}
	rpID := h.Passkeys.Config.RPID
	existing, err := qtx.ListUserPasskeys(ctx, db.ListUserPasskeysParams{UserID: userID, RpID: rpID})
	if err != nil {
		return db.UserPasskey{}, nil, err
	}
	if len(existing) >= maxPasskeysPerAccount {
		return db.UserPasskey{}, nil, errPasskeyLimitReached
	}
	row, err := qtx.CreateUserPasskey(ctx, db.CreateUserPasskeyParams{
		UserID:       userID,
		RpID:         rpID,
		CredentialID: credential.ID,
		Credential:   raw,
		Name:         name,
	})
	if isNotFound(err) {
		return db.UserPasskey{}, nil, errPasskeyAlreadyRegistered
	}
	if err != nil {
		return db.UserPasskey{}, nil, err
	}
	codes, err := firstRecoveryCodes(ctx, qtx, userID, turnedOn)
	if err != nil {
		return db.UserPasskey{}, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return db.UserPasskey{}, nil, err
	}
	return row, codes, nil
}

// beginPasskeyAssertion starts a ceremony in which one of the account's
// passkeys signs a challenge. It answers the request itself when the account
// has no passkey or the ceremony cannot be started.
func (h *Handler) beginPasskeyAssertion(w http.ResponseWriter, r *http.Request, user db.User, scope passkeyCeremonyScope) {
	passkeys, err := h.listPasskeys(r.Context(), user.ID)
	if err != nil {
		slog.Warn("two-step verification lookup failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start passkey verification")
		return
	}
	if len(passkeys) == 0 {
		writeErrorCode(w, http.StatusConflict, passkeyNotRegisteredCode, "this account has no passkey")
		return
	}
	assertion, session, err := h.Passkeys.BeginLogin(newPasskeyUser(user.ID, user.Email, user.Name, passkeys))
	if err != nil {
		slog.Error("two-step verification: begin passkey assertion failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start passkey verification")
		return
	}
	ceremony, err := h.startPasskeyCeremony(r.Context(), user.ID, scope, session)
	if err != nil {
		slog.Warn("two-step verification: store passkey ceremony failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start passkey verification")
		return
	}
	writePasskeyCeremony(w, ceremony, assertion.Response)
}

// BeginPasskeyVerification — POST /api/me/two-factor/passkeys/verify/begin
//
// Starts the ceremony whose answer a signed-in account sends as its second
// factor with a change to its two-step verification.
func (h *Handler) BeginPasskeyVerification(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return
	}
	if !h.requirePasskeysAvailable(w, r) {
		return
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return
	}
	h.beginPasskeyAssertion(w, r, user, passkeyCeremonyScope{purpose: passkeyCeremonyVerify})
}

// BeginPasskeySignIn — POST /auth/two-factor/passkey
//
// Starts the ceremony whose answer finishes a pending sign-in. It takes the
// challenge of that sign-in and does not use up one of its attempts: only an
// answer does.
func (h *Handler) BeginPasskeySignIn(w http.ResponseWriter, r *http.Request) {
	var req PasskeySignInBeginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	challenge := strings.TrimSpace(req.Challenge)
	if challenge == "" {
		writeError(w, http.StatusBadRequest, "challenge is required")
		return
	}
	if !h.twoFactorSwitchedOn(r.Context()) {
		writeLoginChallengeExpired(w)
		return
	}
	if h.Passkeys == nil {
		writeFeatureDisabled(w, passkeysNotAvailableCode, passkeysNotAvailableMessage)
		return
	}

	tokenHash := auth.HashToken(challenge)
	pending, err := h.Queries.GetLiveLoginChallenge(r.Context(), db.GetLiveLoginChallengeParams{
		TokenHash: tokenHash, MaxAttempts: loginChallengeMaxAttempts,
	})
	if err != nil {
		if isNotFound(err) {
			writeLoginChallengeExpired(w)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to start passkey verification")
		return
	}
	user, err := h.Queries.GetUser(r.Context(), pending.UserID)
	if err != nil {
		if isNotFound(err) {
			writeLoginChallengeExpired(w)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to start passkey verification")
		return
	}
	if user.DeletedAt.Valid {
		writeLoginChallengeExpired(w)
		return
	}
	h.beginPasskeyAssertion(w, r, user, passkeyCeremonyScope{purpose: passkeyCeremonySignIn, loginTokenHash: tokenHash})
}

// acceptPasskey checks a passkey's answer to the challenge of a ceremony
// started for scope. Anything short of a valid signature from one of the
// account's passkeys, with user verification, is a plain "no": the reason is
// logged, not returned.
func (h *Handler) acceptPasskey(ctx context.Context, userID pgtype.UUID, scope passkeyCeremonyScope, proof SecondFactorRequest) (bool, error) {
	if h.Passkeys == nil {
		return false, nil
	}
	session, err := h.takePasskeyCeremony(ctx, userID, scope, proof.Ceremony)
	if err != nil {
		return false, err
	}
	if session == nil {
		return false, nil
	}
	passkeys, err := h.listPasskeys(ctx, userID)
	if err != nil {
		return false, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(proof.Credential)
	if err != nil {
		slog.Info("two-step verification: passkey answer could not be read", append([]any{"user_id", uuidToString(userID)}, passkeyErrorAttrs(err)...)...)
		return false, nil
	}
	credential, err := h.Passkeys.ValidateLogin(newPasskeyUser(userID, "", "", passkeys), *session, parsed)
	if err != nil {
		slog.Info("two-step verification: passkey answer rejected", append([]any{"user_id", uuidToString(userID)}, passkeyErrorAttrs(err)...)...)
		return false, nil
	}
	return h.recordPasskeyUse(ctx, userID, passkeys, credential)
}

// recordPasskeyUse is the last check on an answer the library accepted, and
// stores what the answer changed: the signature counter and when the passkey
// was last used. It returns false when the answer is refused after all: the
// counter went backwards, or the passkey is no longer the account's.
func (h *Handler) recordPasskeyUse(ctx context.Context, userID pgtype.UUID, passkeys []storedPasskey, credential *webauthn.Credential) (bool, error) {
	if credential.Authenticator.CloneWarning {
		// The signature counter went backwards: two devices may be using a
		// copy of the same key.
		slog.Warn("two-step verification: passkey signature counter went backwards", "user_id", uuidToString(userID))
		return false, nil
	}

	for _, passkey := range passkeys {
		if !bytes.Equal(passkey.credential.ID, credential.ID) {
			continue
		}
		raw, err := json.Marshal(credential)
		if err != nil {
			return false, err
		}
		recorded, err := h.Queries.RecordUserPasskeyUse(ctx, db.RecordUserPasskeyUseParams{
			Credential: raw, ID: passkey.row.ID, UserID: userID,
		})
		if err != nil {
			return false, err
		}
		// The passkey was read before its answer was checked. If it has been
		// removed since, or two-step verification was turned off or reset,
		// there is no row left to record the use on and the answer counts
		// for nothing.
		return recorded == 1, nil
	}
	return false, nil
}

// passkeySignInAvailable reports whether this server lets a passkey sign in
// on its own.
func (h *Handler) passkeySignInAvailable(ctx context.Context) bool {
	return h.Passkeys != nil && h.twoFactorSwitchedOn(ctx)
}

// BeginDirectPasskeySignIn — POST /auth/passkey/begin
//
// Starts a sign-in that a passkey answers on its own. Nothing names an
// account yet, so the options list no passkeys: the browser offers the ones
// the device holds for this site, and the one that signs names its account.
func (h *Handler) BeginDirectPasskeySignIn(w http.ResponseWriter, r *http.Request) {
	if !h.passkeySignInAvailable(r.Context()) {
		writeFeatureDisabled(w, passkeysNotAvailableCode, passkeysNotAvailableMessage)
		return
	}
	assertion, session, err := h.Passkeys.BeginDiscoverableLogin()
	if err != nil {
		slog.Error("passkey sign-in: begin failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start passkey sign-in")
		return
	}
	raw, err := json.Marshal(session)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start passkey sign-in")
		return
	}
	// Best effort: a failed sweep only leaves rows that can no longer be used.
	if err := h.Queries.DeleteExpiredDirectSignInPasskeyCeremonies(r.Context()); err != nil {
		slog.Warn("passkey sign-in: failed to sweep expired ceremonies", append(logger.RequestAttrs(r), "error", err)...)
	}
	id, err := h.Queries.CreatePasskeyCeremony(r.Context(), db.CreatePasskeyCeremonyParams{
		Purpose:    passkeyCeremonyDirectSignIn,
		Session:    raw,
		TtlSeconds: auth.PasskeyCeremonyTTL.Seconds(),
	})
	if err != nil {
		slog.Warn("passkey sign-in: store ceremony failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to start passkey sign-in")
		return
	}
	writePasskeyCeremony(w, uuidToString(id), assertion.Response)
}

// CompleteDirectPasskeySignIn — POST /auth/passkey/finish
//
// Signs in the account a passkey belongs to. The passkey was added by that
// account after it proved a factor it already had, and it signs only after
// the device verified its user, so this takes no second step.
//
// Every refusal is the same answer, whether the passkey is unknown, was
// removed, or belongs to an account that is gone.
func (h *Handler) CompleteDirectPasskeySignIn(w http.ResponseWriter, r *http.Request) {
	var req DirectPasskeySignInRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.Ceremony) == "" || len(req.Credential) == 0 {
		writeError(w, http.StatusBadRequest, "ceremony and credential are required")
		return
	}
	if !h.passkeySignInAvailable(r.Context()) {
		writeFeatureDisabled(w, passkeysNotAvailableCode, passkeysNotAvailableMessage)
		return
	}

	user, ok, err := h.acceptDirectPasskeySignIn(r, req)
	if err != nil {
		slog.Error("passkey sign-in: check failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to sign in")
		return
	}
	if !ok {
		h.auditLoginFailed(r, "", loginMethodPasskey, loginFailurePasskeyRejected)
		writeErrorCode(w, http.StatusBadRequest, passkeyFailedCode, "the passkey could not be verified")
		return
	}
	// The other sign-ins check this at their first step.
	if !auth.IsEmailAccessAllowed(user.Email) {
		h.auditLoginFailedForUser(r, user, loginMethodPasskey, loginFailureEmailNotAllowed)
		writeError(w, http.StatusForbidden, ErrEmailNotAllowed.Error())
		return
	}
	if !h.writeSession(w, r, user, loginMethodPasskey, nil) {
		return
	}
	slog.Info("user logged in with passkey", append(logger.RequestAttrs(r), "user_id", uuidToString(user.ID))...)
}

// acceptDirectPasskeySignIn checks a passkey's answer to a ceremony started
// from the sign-in page and returns the account it signs in. ok is false for
// anything short of a valid signature, with user verification, from a passkey
// a live account has here; the reason is logged, not returned.
func (h *Handler) acceptDirectPasskeySignIn(r *http.Request, req DirectPasskeySignInRequest) (user db.User, ok bool, err error) {
	ctx := r.Context()
	ceremonyID, err := util.ParseUUID(strings.TrimSpace(req.Ceremony))
	if err != nil {
		return db.User{}, false, nil
	}
	row, err := h.Queries.TakeDirectSignInPasskeyCeremony(ctx, ceremonyID)
	if isNotFound(err) {
		return db.User{}, false, nil
	}
	if err != nil {
		return db.User{}, false, err
	}
	var session webauthn.SessionData
	if err := json.Unmarshal(row.Session, &session); err != nil {
		return db.User{}, false, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(req.Credential)
	if err != nil {
		slog.Info("passkey sign-in: answer could not be read", append(logger.RequestAttrs(r), passkeyErrorAttrs(err)...)...)
		return db.User{}, false, nil
	}

	var (
		passkeys  []storedPasskey
		lookupErr error
	)
	// The library hands over the user handle the passkey returned, which is
	// the ID of the account it was registered to, and then checks the answer
	// against that account's passkeys.
	_, credential, err := h.Passkeys.ValidatePasskeyLogin(func(_, userHandle []byte) (webauthn.User, error) {
		var userID pgtype.UUID
		if len(userHandle) != len(userID.Bytes) {
			return nil, errPasskeyAccountUnknown
		}
		copy(userID.Bytes[:], userHandle)
		userID.Valid = true

		found, err := h.Queries.GetUser(ctx, userID)
		if isNotFound(err) || (err == nil && found.DeletedAt.Valid) {
			return nil, errPasskeyAccountUnknown
		}
		if err != nil {
			lookupErr = err
			return nil, err
		}
		if passkeys, err = h.listPasskeys(ctx, found.ID); err != nil {
			lookupErr = err
			return nil, err
		}
		user = found
		return newPasskeyUser(found.ID, found.Email, found.Name, passkeys), nil
	}, session, parsed)
	if lookupErr != nil {
		return db.User{}, false, lookupErr
	}
	if err != nil {
		slog.Info("passkey sign-in: answer rejected", append(logger.RequestAttrs(r), passkeyErrorAttrs(err)...)...)
		return db.User{}, false, nil
	}
	ok, err = h.recordPasskeyUse(ctx, user.ID, passkeys, credential)
	if err != nil || !ok {
		return db.User{}, false, err
	}
	return user, true, nil
}

// RenamePasskey — PATCH /api/me/two-factor/passkeys/{id}
func (h *Handler) RenamePasskey(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return
	}
	if !h.requireTwoFactorSwitchedOn(w, r) {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	var req PasskeyRenameRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	name, ok := passkeyName(req.Name)
	if !ok {
		writeError(w, http.StatusBadRequest, "name is too long")
		return
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return
	}
	row, err := h.Queries.RenameUserPasskey(r.Context(), db.RenameUserPasskeyParams{Name: name, ID: id, UserID: user.ID})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "passkey not found")
			return
		}
		slog.Warn("two-step verification: rename passkey failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to rename the passkey")
		return
	}
	writeJSON(w, http.StatusOK, passkeyToResponse(row))
}

// RemovePasskey — POST /api/me/two-factor/passkeys/{id}/remove
//
// Removes one passkey. The last method that works cannot be removed this way:
// that is turning two-step verification off, which also clears the recovery
// codes. An authenticator app this server cannot check codes for does not
// count as one that works.
func (h *Handler) RemovePasskey(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireTwoFactorSession(w, r)
	if !ok {
		return
	}
	if !h.requireTwoFactorSwitchedOn(w, r) {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "id")
	if !ok {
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
		found := false
		for _, passkey := range methods.passkeys {
			if passkey.row.ID == id {
				found = true
				break
			}
		}
		switch {
		case !found:
			return errTwoFactorMethodGone
		case len(methods.passkeys) == 1 && !methods.totpUsable:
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
		removed, err := qtx.DeleteUserPasskey(r.Context(), db.DeleteUserPasskeyParams{ID: id, UserID: user.ID})
		if err != nil {
			return err
		}
		if removed == 0 {
			return errTwoFactorMethodGone
		}
		return nil
	})
	if !h.writeRemoveMethodError(w, r, err) {
		return
	}
	slog.Info("two-step verification passkey removed", append(logger.RequestAttrs(r), "user_id", userID)...)
	h.notifyTwoFactor(r.Context(), user, service.TwoFactorPasskeyRemoved, 0)
	h.writeTwoFactorStatus(w, r, user.ID)
}
