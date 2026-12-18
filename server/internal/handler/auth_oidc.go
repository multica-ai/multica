package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/logger"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/sso"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Single sign-on through one OpenID Connect provider per instance.
//
// The browser is sent to GET /auth/oidc/start, which redirects to the
// provider with state, nonce and a PKCE challenge. Those values travel in a
// sealed, short-lived cookie scoped to /auth/oidc. The provider returns to
// GET /auth/oidc/callback, which verifies the ID token, resolves the user,
// sets the same session cookies as the email code login and redirects back to
// /login with the parameters the login started with. The login page then
// finishes the flow it already knows: the desktop deep-link handoff, the CLI
// authorization, or the post-login destination.

const (
	oidcStateCookie   = "multica_oidc_state"
	oidcStateTTL      = 10 * time.Minute
	oidcCallbackPath  = "/auth/oidc/callback"
	defaultSSOScopes  = "openid email profile"
	loggedInCookie    = "multica_logged_in"
	ssoErrorParam     = "sso_error"
	emailLoginOffCode = "email_login_disabled"
)

// Codes the login page translates after a failed SSO round trip.
const (
	ssoErrUnavailable      = "sso_unavailable"
	ssoErrFailed           = "sso_failed"
	ssoErrEmailNotVerified = "email_not_verified"
	ssoErrNoEmail          = "email_missing"
)

// oidcReturnKeys are the login page parameters a login round trip preserves.
var oidcReturnKeys = []string{"next", "platform", "desktop_nonce", "cli_callback", "cli_state"}

type oidcLoginState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Issuer   string `json:"i"`
	Return   string `json:"r"`
	Expires  int64  `json:"e"`
}

func (h *Handler) isInstanceAdminEmail(email string) bool {
	return email != "" && contains(h.cfg.InstanceAdminEmails, strings.TrimSpace(email))
}

// loadSSOProvider returns the stored provider row; ok is false when none was
// ever saved.
func (h *Handler) loadSSOProvider(ctx context.Context) (db.InstanceSsoProvider, bool, error) {
	p, err := h.Queries.GetSSOProvider(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return db.InstanceSsoProvider{}, false, nil
	}
	if err != nil {
		return db.InstanceSsoProvider{}, false, err
	}
	return p, true, nil
}

// ssoUsable reports whether a login can run against p right now.
func (h *Handler) ssoUsable(p db.InstanceSsoProvider) bool {
	return p.Enabled && h.SSOSecretBox != nil && h.ssoCallbackURL() != "" &&
		p.IssuerUrl != "" && p.ClientID != "" && len(p.ClientSecretEncrypted) > 0
}

// ssoCallbackURL is the redirect URI registered at the provider. It is built
// from configuration, never from request headers, so a proxy cannot steer it.
func (h *Handler) ssoCallbackURL() string {
	base := h.cfg.AppURL
	if base == "" {
		base = h.cfg.PublicURL
	}
	if base == "" {
		return ""
	}
	return strings.TrimRight(base, "/") + oidcCallbackPath
}

// emailLoginAllowed is false when SSO is the only sign-in method and email is
// not an instance admin's.
func (h *Handler) emailLoginAllowed(ctx context.Context, email string) (bool, error) {
	if h.SSOSecretBox == nil {
		// Without the key SSO cannot run, so it cannot be the only method.
		return true, nil
	}
	p, ok, err := h.loadSSOProvider(ctx)
	if err != nil {
		return false, err
	}
	if !ok || !p.OidcOnly || !h.ssoUsable(p) {
		return true, nil
	}
	return h.isInstanceAdminEmail(email), nil
}

// requireEmailLoginAllowed writes the refusal and returns false when the
// email code login is switched off for email.
func (h *Handler) requireEmailLoginAllowed(w http.ResponseWriter, r *http.Request, email string) bool {
	allowed, err := h.emailLoginAllowed(r.Context(), email)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check sign-in methods")
		return false
	}
	if !allowed {
		writeErrorCode(w, http.StatusForbidden, emailLoginOffCode, "Sign in with single sign-on on this instance.")
		return false
	}
	return true
}

func oidcReturnParams(q url.Values) url.Values {
	out := url.Values{}
	for _, key := range oidcReturnKeys {
		if v := q.Get(key); v != "" {
			out.Set(key, v)
		}
	}
	return out
}

func (h *Handler) appURL(path string, q url.Values) string {
	base := strings.TrimRight(h.cfg.AppURL, "/")
	if base == "" {
		base = strings.TrimRight(h.cfg.PublicURL, "/")
	}
	if enc := q.Encode(); enc != "" {
		return base + path + "?" + enc
	}
	return base + path
}

func (h *Handler) redirectSSOError(w http.ResponseWriter, r *http.Request, ret url.Values, code string) {
	q := url.Values{}
	for k, v := range ret {
		q[k] = v
	}
	q.Set(ssoErrorParam, code)
	http.Redirect(w, r, h.appURL("/login", q), http.StatusFound)
}

func (h *Handler) setOIDCStateCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     oidcStateCookie,
		Value:    value,
		Path:     "/auth/oidc",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   auth.SecureCookies(),
		// Lax, not Strict: the cookie must ride along on the provider's
		// top-level redirect back to the callback.
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) sealOIDCState(st oidcLoginState) (string, error) {
	raw, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	sealed, err := h.SSOSecretBox.Seal(raw)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (h *Handler) openOIDCState(value string) (oidcLoginState, error) {
	sealed, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return oidcLoginState{}, err
	}
	raw, err := h.SSOSecretBox.Open(sealed)
	if err != nil {
		return oidcLoginState{}, err
	}
	var st oidcLoginState
	if err := json.Unmarshal(raw, &st); err != nil {
		return oidcLoginState{}, err
	}
	if time.Now().Unix() > st.Expires {
		return oidcLoginState{}, errors.New("login state expired")
	}
	return st, nil
}

// OIDCStart — begin an SSO login.
// GET /auth/oidc/start?next=&platform=&cli_callback=&cli_state=
func (h *Handler) OIDCStart(w http.ResponseWriter, r *http.Request) {
	ret := oidcReturnParams(r.URL.Query())
	p, ok, err := h.loadSSOProvider(r.Context())
	if err != nil || !ok || !h.ssoUsable(p) {
		h.redirectSSOError(w, r, ret, ssoErrUnavailable)
		return
	}
	d, err := h.SSOClient.Discover(r.Context(), p.IssuerUrl)
	if err != nil {
		slog.Warn("sso discovery failed", append(logger.RequestAttrs(r), "error", err, "issuer", p.IssuerUrl)...)
		h.redirectSSOError(w, r, ret, ssoErrFailed)
		return
	}
	st := oidcLoginState{Issuer: p.IssuerUrl, Return: ret.Encode(), Expires: time.Now().Add(oidcStateTTL).Unix()}
	for _, field := range []*string{&st.State, &st.Nonce, &st.Verifier} {
		if *field, err = sso.RandomToken(32); err != nil {
			h.redirectSSOError(w, r, ret, ssoErrFailed)
			return
		}
	}
	sealed, err := h.sealOIDCState(st)
	if err != nil {
		h.redirectSSOError(w, r, ret, ssoErrFailed)
		return
	}
	h.setOIDCStateCookie(w, sealed, int(oidcStateTTL.Seconds()))
	scopes := strings.TrimSpace(p.Scopes)
	if scopes == "" {
		scopes = defaultSSOScopes
	}
	http.Redirect(w, r, sso.AuthCodeURL(d, p.ClientID, h.ssoCallbackURL(), scopes, st.State, st.Nonce, st.Verifier), http.StatusFound)
}

// OIDCCallback — finish an SSO login.
// GET /auth/oidc/callback?code=&state=
func (h *Handler) OIDCCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cookie, cookieErr := r.Cookie(oidcStateCookie)
	// The state is single use: drop it whatever happens next.
	h.setOIDCStateCookie(w, "", -1)

	p, ok, err := h.loadSSOProvider(ctx)
	if err != nil || !ok || !h.ssoUsable(p) {
		h.redirectSSOError(w, r, nil, ssoErrUnavailable)
		return
	}
	if cookieErr != nil {
		h.redirectSSOError(w, r, nil, ssoErrFailed)
		return
	}
	st, err := h.openOIDCState(cookie.Value)
	if err != nil {
		h.redirectSSOError(w, r, nil, ssoErrFailed)
		return
	}
	ret, _ := url.ParseQuery(st.Return)
	q := r.URL.Query()
	if q.Get("error") != "" {
		// The user cancelled or the provider refused; nothing to verify.
		slog.Info("sso provider returned an error", append(logger.RequestAttrs(r), "error", q.Get("error"))...)
		h.redirectSSOError(w, r, ret, ssoErrFailed)
		return
	}
	if q.Get("state") == "" || q.Get("state") != st.State || st.Issuer != p.IssuerUrl {
		h.redirectSSOError(w, r, ret, ssoErrFailed)
		return
	}
	code := q.Get("code")
	if code == "" {
		h.redirectSSOError(w, r, ret, ssoErrFailed)
		return
	}

	secret, err := h.SSOSecretBox.Open(p.ClientSecretEncrypted)
	if err != nil {
		slog.Error("sso client secret cannot be opened", append(logger.RequestAttrs(r), "error", err)...)
		h.redirectSSOError(w, r, ret, ssoErrUnavailable)
		return
	}
	d, err := h.SSOClient.Discover(ctx, p.IssuerUrl)
	if err != nil {
		slog.Warn("sso discovery failed", append(logger.RequestAttrs(r), "error", err)...)
		h.redirectSSOError(w, r, ret, ssoErrFailed)
		return
	}
	tokens, err := h.SSOClient.Exchange(ctx, d, p.ClientID, string(secret), h.ssoCallbackURL(), code, st.Verifier)
	if err != nil {
		slog.Warn("sso code exchange failed", append(logger.RequestAttrs(r), "error", err)...)
		h.redirectSSOError(w, r, ret, ssoErrFailed)
		return
	}
	claims, err := h.SSOClient.Verify(ctx, p.IssuerUrl, p.ClientID, tokens, st.Nonce)
	if err != nil {
		slog.Warn("sso id token rejected", append(logger.RequestAttrs(r), "error", err)...)
		h.redirectSSOError(w, r, ret, ssoErrFailed)
		return
	}

	user, isNew, err := h.resolveOIDCUser(ctx, p.IssuerUrl, claims)
	if err != nil {
		reason := ssoErrFailed
		var signupErr SignupError
		switch {
		case errors.Is(err, auth.ErrTemporarilyDisabledUser):
			reason = googleLoginCodeAccountDisabled
		case errors.Is(err, errSSOEmailNotVerified):
			reason = ssoErrEmailNotVerified
		case errors.Is(err, errSSONoEmail):
			reason = ssoErrNoEmail
		case errors.As(err, &signupErr) && errors.Is(err, ErrSignupProhibited):
			reason = googleLoginCodeSignupProhibited
		case errors.As(err, &signupErr):
			reason = googleLoginCodeEmailNotAllowed
		default:
			slog.Warn("sso user resolution failed", append(logger.RequestAttrs(r), "error", err)...)
		}
		h.redirectSSOError(w, r, ret, reason)
		return
	}
	if isNew {
		evt := analytics.Signup(uuidToString(user.ID), user.Email, signupSourceFromRequest(r))
		evt.Properties["auth_method"] = "oidc"
		obsmetrics.RecordEvent(h.Analytics, h.Metrics, evt)
	}

	tokenString, err := h.issueJWT(user)
	if err != nil {
		reason := ssoErrFailed
		if errors.Is(err, auth.ErrTemporarilyDisabledUser) {
			reason = googleLoginCodeAccountDisabled
		}
		h.redirectSSOError(w, r, ret, reason)
		return
	}
	if err := auth.SetAuthCookies(w, tokenString); err != nil {
		slog.Warn("failed to set auth cookies", "error", err)
	}
	if h.CFSigner != nil {
		for _, c := range h.CFSigner.SignedCookies(time.Now().Add(auth.AuthTokenTTL())) {
			http.SetCookie(w, c)
		}
	}
	// The web app's routing hint that a session exists (apps/web proxy.ts);
	// the email code path sets it from the browser.
	http.SetCookie(w, &http.Cookie{
		Name: loggedInCookie, Value: "1", Path: "/", MaxAge: 31536000,
		Secure: auth.SecureCookies(), SameSite: http.SameSiteLaxMode,
	})

	slog.Info("user logged in via sso", append(logger.RequestAttrs(r), "user_id", uuidToString(user.ID), "email", user.Email)...)
	http.Redirect(w, r, h.appURL("/login", ret), http.StatusFound)
}

var (
	errSSOEmailNotVerified = errors.New("sso: email not verified by the identity provider")
	errSSONoEmail          = errors.New("sso: identity provider returned no email")
)

// resolveOIDCUser maps a verified identity to a user. A bound identity wins;
// otherwise a verified email links to the existing account or, where signup
// allows it, creates one. Unverified emails are never linked or created.
func (h *Handler) resolveOIDCUser(ctx context.Context, issuer string, claims sso.Claims) (db.User, bool, error) {
	identity, err := h.Queries.GetUserIdentity(ctx, db.GetUserIdentityParams{Issuer: issuer, Subject: claims.Subject})
	switch {
	case err == nil:
		user, err := h.Queries.GetUser(ctx, identity.UserID)
		if err != nil {
			return db.User{}, false, fmt.Errorf("load bound user: %w", err)
		}
		if auth.IsTemporarilyDisabledUser(uuidToString(user.ID), user.Email) {
			return db.User{}, false, auth.ErrTemporarilyDisabledUser
		}
		if !auth.IsEmailAccessAllowed(user.Email) {
			return db.User{}, false, ErrEmailNotAllowed
		}
		_ = h.Queries.TouchUserIdentity(ctx, db.TouchUserIdentityParams{ID: identity.ID, Email: claims.Email})
		return h.applySSOProfile(ctx, user, claims), false, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return db.User{}, false, err
	}

	if claims.Email == "" {
		return db.User{}, false, errSSONoEmail
	}
	if !claims.EmailVerified {
		return db.User{}, false, errSSOEmailNotVerified
	}
	user, isNew, err := h.findOrCreateUser(ctx, claims.Email)
	if err != nil {
		return db.User{}, false, err
	}
	if _, err := h.Queries.CreateUserIdentity(ctx, db.CreateUserIdentityParams{
		UserID: user.ID, Issuer: issuer, Subject: claims.Subject, Email: claims.Email,
	}); err != nil && !isUniqueViolation(err) {
		// A concurrent first login bound the same subject; the next login
		// resolves through it. Anything else is a real failure.
		return db.User{}, false, fmt.Errorf("bind identity: %w", err)
	}
	return h.applySSOProfile(ctx, user, claims), isNew, nil
}

// applySSOProfile fills a name and avatar the user has not set, as the
// Google login does. Failure keeps the user as is.
func (h *Handler) applySSOProfile(ctx context.Context, user db.User, claims sso.Claims) db.User {
	name, avatar := user.Name, user.AvatarUrl
	changed := false
	if claims.Name != "" && user.Name == strings.Split(user.Email, "@")[0] {
		name, changed = claims.Name, true
	}
	if claims.Picture != "" && !user.AvatarUrl.Valid {
		avatar, changed = pgtype.Text{String: claims.Picture, Valid: true}, true
	}
	if !changed {
		return user
	}
	updated, err := h.Queries.UpdateUser(ctx, db.UpdateUserParams{ID: user.ID, Name: name, AvatarUrl: avatar})
	if err != nil {
		return user
	}
	return updated
}

// --- Instance admin API ---

type InstanceSSOResponse struct {
	Enabled             bool   `json:"enabled"`
	DisplayName         string `json:"display_name"`
	IssuerURL           string `json:"issuer_url"`
	ClientID            string `json:"client_id"`
	HasClientSecret     bool   `json:"has_client_secret"`
	Scopes              string `json:"scopes"`
	OIDCOnly            bool   `json:"oidc_only"`
	CallbackURL         string `json:"callback_url"`
	SecretKeyConfigured bool   `json:"secret_key_configured"`
}

type UpdateInstanceSSORequest struct {
	Enabled     bool   `json:"enabled"`
	DisplayName string `json:"display_name"`
	IssuerURL   string `json:"issuer_url"`
	ClientID    string `json:"client_id"`
	// ClientSecret is optional: empty keeps the stored secret.
	ClientSecret string `json:"client_secret"`
	Scopes       string `json:"scopes"`
	OIDCOnly     bool   `json:"oidc_only"`
}

type TestInstanceSSORequest struct {
	IssuerURL string `json:"issuer_url"`
}

const ssoIssuerUnreachableCode = "issuer_unreachable"

// requireInstanceAdmin resolves the caller and refuses anyone not listed in
// MULTICA_INSTANCE_ADMIN_EMAILS.
func (h *Handler) requireInstanceAdmin(w http.ResponseWriter, r *http.Request) (db.User, bool) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return db.User{}, false
	}
	user, err := h.Queries.GetUser(r.Context(), parseUUID(userID))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "user not found")
		return db.User{}, false
	}
	if !h.isInstanceAdminEmail(user.Email) {
		writeError(w, http.StatusForbidden, "instance admin only")
		return db.User{}, false
	}
	return user, true
}

func (h *Handler) instanceSSOResponse(p db.InstanceSsoProvider) InstanceSSOResponse {
	scopes := p.Scopes
	if scopes == "" {
		scopes = defaultSSOScopes
	}
	return InstanceSSOResponse{
		Enabled:             p.Enabled,
		DisplayName:         p.DisplayName,
		IssuerURL:           p.IssuerUrl,
		ClientID:            p.ClientID,
		HasClientSecret:     len(p.ClientSecretEncrypted) > 0,
		Scopes:              scopes,
		OIDCOnly:            p.OidcOnly,
		CallbackURL:         h.ssoCallbackURL(),
		SecretKeyConfigured: h.SSOSecretBox != nil,
	}
}

// GetInstanceSSO — GET /api/instance/sso
func (h *Handler) GetInstanceSSO(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireInstanceAdmin(w, r); !ok {
		return
	}
	p, _, err := h.loadSSOProvider(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load single sign-on settings")
		return
	}
	writeJSON(w, http.StatusOK, h.instanceSSOResponse(p))
}

// UpdateInstanceSSO — PUT /api/instance/sso
func (h *Handler) UpdateInstanceSSO(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.requireInstanceAdmin(w, r)
	if !ok {
		return
	}
	if h.SSOSecretBox == nil {
		writeErrorCode(w, http.StatusConflict, "secret_key_missing", "Set MULTICA_AUTH_SECRET_KEY to configure single sign-on.")
		return
	}
	var req UpdateInstanceSSORequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	issuer := strings.TrimRight(strings.TrimSpace(req.IssuerURL), "/")
	clientID := strings.TrimSpace(req.ClientID)
	displayName := strings.TrimSpace(req.DisplayName)
	scopes := strings.Join(strings.Fields(req.Scopes), " ")
	if scopes == "" {
		scopes = defaultSSOScopes
	}
	if !strings.Contains(" "+scopes+" ", " openid ") {
		writeError(w, http.StatusBadRequest, "scopes must include openid")
		return
	}
	if issuer != "" {
		u, err := url.Parse(issuer)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			writeError(w, http.StatusBadRequest, "issuer_url must be an http(s) URL")
			return
		}
	}

	current, _, err := h.loadSSOProvider(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load single sign-on settings")
		return
	}
	var sealedSecret []byte
	if secret := strings.TrimSpace(req.ClientSecret); secret != "" {
		if sealedSecret, err = h.SSOSecretBox.Seal([]byte(secret)); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to store client secret")
			return
		}
	}
	if req.Enabled {
		hasSecret := len(sealedSecret) > 0 || len(current.ClientSecretEncrypted) > 0
		if issuer == "" || clientID == "" || displayName == "" || !hasSecret {
			writeError(w, http.StatusBadRequest, "display_name, issuer_url, client_id and client_secret are required to enable single sign-on")
			return
		}
		if _, err := h.SSOClient.Discover(r.Context(), issuer); err != nil {
			writeErrorCode(w, http.StatusUnprocessableEntity, ssoIssuerUnreachableCode, err.Error())
			return
		}
	}

	saved, err := h.Queries.UpsertSSOProvider(r.Context(), db.UpsertSSOProviderParams{
		Enabled:               req.Enabled,
		DisplayName:           displayName,
		IssuerUrl:             issuer,
		ClientID:              clientID,
		ClientSecretEncrypted: sealedSecret,
		Scopes:                scopes,
		OidcOnly:              req.OIDCOnly,
		UpdatedBy:             admin.ID,
	})
	if err != nil {
		slog.Warn("save sso settings failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to save single sign-on settings")
		return
	}
	slog.Info("sso settings updated", append(logger.RequestAttrs(r), "enabled", saved.Enabled, "issuer", saved.IssuerUrl, "oidc_only", saved.OidcOnly)...)
	writeJSON(w, http.StatusOK, h.instanceSSOResponse(saved))
}

// TestInstanceSSO — POST /api/instance/sso/test: checks that the issuer
// publishes usable OIDC metadata and keys.
func (h *Handler) TestInstanceSSO(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireInstanceAdmin(w, r); !ok {
		return
	}
	var req TestInstanceSSORequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	d, err := h.SSOClient.Discover(r.Context(), req.IssuerURL)
	if err != nil {
		writeErrorCode(w, http.StatusUnprocessableEntity, ssoIssuerUnreachableCode, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"issuer": d.Issuer})
}
