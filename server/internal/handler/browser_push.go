package handler

import (
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"strings"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type browserPushConfig struct {
	public, private, contact string
	client                   webpush.HTTPClient
}

func loadBrowserPush() *browserPushConfig {
	private, contact := os.Getenv("WEB_PUSH_PRIVATE_KEY"), os.Getenv("WEB_PUSH_CONTACT")
	if private == "" && contact == "" {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(private)
	key, keyErr := ecdh.P256().NewPrivateKey(raw)
	address, mailErr := mail.ParseAddress(contact)
	if err != nil || keyErr != nil || mailErr != nil || address.Address != contact {
		slog.Warn("browser push disabled: check WEB_PUSH_PRIVATE_KEY and WEB_PUSH_CONTACT")
		return nil
	}
	return &browserPushConfig{
		public:  base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()),
		private: private,
		contact: contact,
		client:  &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

// Only contact known browser delivery services, including after reading from
// storage. Never follow redirects or log subscription URLs or key material.
func pushEndpointAllowed(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Scheme != "https" || u.User != nil || u.Fragment != "" {
		return false
	}
	// Windows Push Notification Services assigns a variable subdomain and
	// can put the channel token in the query. Keep the DNS label boundary.
	host := strings.TrimSuffix(strings.ToLower(u.Host), ":443")
	if prefix, ok := strings.CutSuffix(host, ".notify.windows.com"); ok {
		return prefix != "" && !strings.HasPrefix(host, ".") && !strings.Contains(host, "..") &&
			(len(u.Path) > 1 || u.RawQuery != "")
	}
	if u.Path == "" || u.Path == "/" {
		return false
	}
	switch host {
	case "fcm.googleapis.com":
		return strings.HasPrefix(u.Path, "/wp/") || strings.HasPrefix(u.Path, "/fcm/send/")
	case "updates.push.services.mozilla.com":
		return strings.HasPrefix(u.Path, "/wpush/")
	case "web.push.apple.com":
		return true
	}
	return false
}

func validBrowserSubscription(s webpush.Subscription) bool {
	secret, err := base64.RawURLEncoding.DecodeString(s.Keys.Auth)
	if err != nil || len(secret) != 16 || !pushEndpointAllowed(s.Endpoint) {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(s.Keys.P256dh)
	if err != nil {
		return false
	}
	_, err = ecdh.P256().NewPublicKey(raw)
	return err == nil
}

type browserPushRequest struct {
	Action         string               `json:"action"`
	UserID         string               `json:"user_id"`
	Subscription   webpush.Subscription `json:"subscription"`
	ApplicationKey string               `json:"application_key"`
	Tab            string               `json:"tab"`
	Classic        bool                 `json:"classic"`
}

// Bind subscriptions to interactive logins, not API tokens. The session ID
// survives cookie renewal and lets logout revoke just that login's devices.
func (h *Handler) BrowserPush(w http.ResponseWriter, r *http.Request) {
	uid, ok := requireUserID(w, r)
	if !ok {
		return
	}
	var req browserPushRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req) != nil || req.UserID != uid {
		writeError(w, http.StatusBadRequest, "invalid browser request")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond := func(key string, active bool) {
		writeJSON(w, http.StatusOK, map[string]any{"public_key": key, "active": active})
	}
	cookie, err := r.Cookie(auth.AuthCookieName)
	if err != nil || r.Header.Get("Authorization") != "" {
		respond("", false)
		return
	}
	claims, err := auth.ParseSessionToken(cookie.Value)
	if err != nil || claims["sub"] != uid || claims[auth.SessionClientClaim] != auth.SessionClientLogin {
		respond("", false)
		return
	}
	login, _ := claims["sid"].(string)
	exp, err := claims.GetExpirationTime()
	if login == "" || err != nil || exp == nil {
		respond("", false)
		return
	}
	user := parseUUID(uid)
	ctx := r.Context()
	sub := req.Subscription
	expiry := pgtype.Timestamptz{Time: exp.Time, Valid: true}
	cfg := h.browserPush
	if req.Action == "unsubscribe" && sub.Endpoint != "" {
		err = h.Queries.DeleteBrowserPush(ctx, db.DeleteBrowserPushParams{UserID: user, LoginID: login, Endpoint: sub.Endpoint})
		if err != nil {
			writeError(w, 500, "could not remove subscription")
			return
		}
		respond("", false)
		return
	}
	if cfg == nil {
		respond("", false)
		return
	}
	var active bool
	switch req.Action {
	case "check":
		if sub.Endpoint != "" {
			active, err = h.Queries.CheckBrowserPush(ctx, db.CheckBrowserPushParams{UserID: user, LoginID: login, Endpoint: sub.Endpoint, ApplicationKey: cfg.public})
		}
	case "subscribe":
		if !validBrowserSubscription(sub) || req.ApplicationKey != cfg.public {
			writeError(w, 400, "invalid browser subscription")
			return
		}
		var count int64
		count, err = h.Queries.SubscribeBrowser(ctx, db.SubscribeBrowserParams{
			UserID: user, LoginID: login, Endpoint: sub.Endpoint,
			P256dh: sub.Keys.P256dh, AuthSecret: sub.Keys.Auth,
			ApplicationKey: cfg.public, ExpiresAt: expiry, Classic: req.Classic,
		})
		active = count == 1
		if err == nil && !active {
			writeError(w, 409, "subscription unavailable")
			return
		}
	case "focus", "blur":
		if req.Tab == "" || len(req.Tab) > 64 || sub.Endpoint == "" {
			writeError(w, 400, "invalid browser focus")
			return
		}
		var count int64
		count, err = h.Queries.SetBrowserFocus(ctx, db.SetBrowserFocusParams{
			UserID: user, LoginID: login, Endpoint: sub.Endpoint, ApplicationKey: cfg.public,
			TabID: req.Tab, Focused: req.Action == "focus", ExpiresAt: expiry, Classic: req.Classic,
		})
		active = count == 1
	default:
		writeError(w, 400, "unknown browser action")
		return
	}
	if err != nil {
		writeError(w, 500, "browser push unavailable")
		return
	}
	respond(cfg.public, active)
}

func (h *Handler) revokeBrowserLogin(r *http.Request) {
	cookie, err := r.Cookie(auth.AuthCookieName)
	if err != nil || h.Queries == nil {
		return
	}
	claims, err := auth.ParseSessionToken(cookie.Value)
	if err != nil {
		return
	}
	uid, _ := claims["sub"].(string)
	sid, _ := claims["sid"].(string)
	if uid != "" && sid != "" {
		if err = h.Queries.DeleteBrowserPush(r.Context(), db.DeleteBrowserPushParams{UserID: parseUUID(uid), LoginID: sid}); err != nil {
			slog.Warn("could not remove browser subscriptions on logout")
		}
	}
}
