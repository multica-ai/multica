package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/logger"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Server-side length caps matching packages/core/analytics/signup-source.ts so
// a client cannot stuff arbitrary data into user_acquisition or PostHog.
const (
	signupSourceMaxLen        = 768
	signupSourceValueMaxLen   = 96
	signupSourceHostMaxLen    = 128
	signupSourcePathMaxLen    = 128
	signupSourceCookieName    = "multica_signup_source"
)

type signupAcquisition struct {
	Channel       string
	UTMSource     string
	UTMMedium     string
	UTMCampaign   string
	UTMContent    string
	UTMTerm       string
	ReferrerHost  string
	LandingPath   string
	SignupSurface string
	RawSource     string
}

type rawSignupSourcePayload struct {
	UTMSource      string `json:"utm_source"`
	UTMMedium      string `json:"utm_medium"`
	UTMCampaign    string `json:"utm_campaign"`
	UTMContent     string `json:"utm_content"`
	UTMTerm        string `json:"utm_term"`
	ReferrerOrigin string `json:"referrer_origin"`
	Referrer       string `json:"referrer"`
	LandingPath    string `json:"landing_path"`
}

// resolveSignupSource reads the first-touch attribution payload from the
// browser cookie first, falling back to an explicit request-body copy for
// split-origin deployments or clients where cross-subdomain cookies were
// withheld. Never falls back to r.Referer() — the raw referer can carry OAuth
// code/state tokens.
func resolveSignupSource(r *http.Request, bodyFallback string) string {
	if fromCookie := signupSourceFromRequest(r); fromCookie != "" {
		return fromCookie
	}
	trimmed := strings.TrimSpace(bodyFallback)
	if trimmed == "" || len(trimmed) > signupSourceMaxLen {
		return ""
	}
	return trimmed
}

func parseSignupAcquisition(rawSource, clientPlatform string) signupAcquisition {
	rawSource = strings.TrimSpace(rawSource)
	if len(rawSource) > signupSourceMaxLen {
		rawSource = ""
	}

	acq := signupAcquisition{
		Channel:       obsmetrics.NormalizeSignupSource(rawSource),
		SignupSurface: obsmetrics.NormalizePlatform(clientPlatform),
		RawSource:     rawSource,
	}

	if strings.HasPrefix(rawSource, "{") {
		var parsed rawSignupSourcePayload
		if err := json.Unmarshal([]byte(rawSource), &parsed); err == nil {
			acq.UTMSource = capTrimmed(parsed.UTMSource, signupSourceValueMaxLen)
			acq.UTMMedium = capTrimmed(parsed.UTMMedium, signupSourceValueMaxLen)
			acq.UTMCampaign = capTrimmed(parsed.UTMCampaign, signupSourceValueMaxLen)
			acq.UTMContent = capTrimmed(parsed.UTMContent, signupSourceValueMaxLen)
			acq.UTMTerm = capTrimmed(parsed.UTMTerm, signupSourceValueMaxLen)
			refRaw := parsed.ReferrerOrigin
			if strings.TrimSpace(refRaw) == "" {
				refRaw = parsed.Referrer
			}
			acq.ReferrerHost = sanitizeReferrerHost(refRaw)
			acq.LandingPath = sanitizeLandingPath(parsed.LandingPath)
		}
	}

	return acq
}

func capTrimmed(value string, maxLen int) string {
	value = strings.TrimSpace(value)
	if len(value) > maxLen {
		return value[:maxLen]
	}
	return value
}

func sanitizeReferrerHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return ""
	}
	// Never record Multica's own domains as an external acquisition referrer.
	if host == "multica.ai" || strings.HasSuffix(host, ".multica.ai") {
		return ""
	}
	if len(host) > signupSourceHostMaxLen {
		return host[:signupSourceHostMaxLen]
	}
	return host
}

func sanitizeLandingPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// Strip query/fragment if a caller passed a fuller path or URL.
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		raw = u.Path
	}
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	if raw == "" || !strings.HasPrefix(raw, "/") {
		return ""
	}
	// Redact capability-bearing paths so invitation tokens never land in analytics or DB.
	if strings.HasPrefix(raw, "/invite/") {
		raw = "/invite/[id]"
	}
	if len(raw) > signupSourcePathMaxLen {
		raw = raw[:signupSourcePathMaxLen]
	}
	return raw
}

func nullableText(value string) pgtype.Text {
	if value == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: value, Valid: true}
}

// recordUserSignup persists immutable first-touch acquisition attribution into
// user_acquisition (best-effort — never blocks signup) and emits the canonical
// server-side `signup` event to both PostHog and Prometheus.
func (h *Handler) recordUserSignup(ctx context.Context, r *http.Request, user db.User, authMethod, bodySignupSource string) {
	rawSource := resolveSignupSource(r, bodySignupSource)
	acq := parseSignupAcquisition(rawSource, r.Header.Get("X-Client-Platform"))

	if h.Queries != nil && user.ID.Valid {
		if err := h.Queries.InsertUserAcquisition(ctx, db.InsertUserAcquisitionParams{
			UserID:        user.ID,
			Channel:       acq.Channel,
			UtmSource:     nullableText(acq.UTMSource),
			UtmMedium:     nullableText(acq.UTMMedium),
			UtmCampaign:   nullableText(acq.UTMCampaign),
			UtmContent:    nullableText(acq.UTMContent),
			UtmTerm:       nullableText(acq.UTMTerm),
			ReferrerHost:  nullableText(acq.ReferrerHost),
			LandingPath:   nullableText(acq.LandingPath),
			SignupSurface: acq.SignupSurface,
			RawSource:     nullableText(acq.RawSource),
		}); err != nil {
			slog.Warn("record user acquisition failed", append(logger.RequestAttrs(r), "user_id", uuidToString(user.ID), "error", err)...)
		}
	}

	evt := analytics.Signup(uuidToString(user.ID), user.Email, rawSource)
	evt.Properties["channel"] = acq.Channel
	evt.Properties["signup_surface"] = acq.SignupSurface
	if authMethod != "" {
		evt.Properties["auth_method"] = authMethod
	}
	if acq.UTMSource != "" {
		evt.Properties["utm_source"] = acq.UTMSource
		evt.SetOnce["initial_utm_source"] = acq.UTMSource
	}
	if acq.UTMMedium != "" {
		evt.Properties["utm_medium"] = acq.UTMMedium
		evt.SetOnce["initial_utm_medium"] = acq.UTMMedium
	}
	if acq.UTMCampaign != "" {
		evt.Properties["utm_campaign"] = acq.UTMCampaign
		evt.SetOnce["initial_utm_campaign"] = acq.UTMCampaign
	}
	if acq.ReferrerHost != "" {
		evt.Properties["referrer_host"] = acq.ReferrerHost
		evt.SetOnce["initial_referrer_host"] = acq.ReferrerHost
	}
	if acq.LandingPath != "" {
		evt.Properties["landing_path"] = acq.LandingPath
		evt.SetOnce["initial_landing_path"] = acq.LandingPath
	}
	evt.SetOnce["initial_channel"] = acq.Channel

	obsmetrics.RecordEvent(h.Analytics, h.Metrics, evt)
}
