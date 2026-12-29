package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/logger"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Server-side limits matching packages/core/analytics/signup-source.ts:
// field caps are measured in Unicode code points (runes) so multi-byte CJK
// values are never split mid-character; the overall payload cap is measured in
// UTF-8 bytes so frontend and backend enforce the exact same boundary.
const (
	signupSourceMaxBytes     = 2048
	signupSourceValueMaxRune = 96
	signupSourceHostMaxRune  = 128
	signupSourcePathMaxRune  = 128
	signupSourceCookieName   = "multica_signup_source"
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
//
// `invalid` distinguishes a present-but-unusable payload (malformed encoding or
// exceeding signupSourceMaxBytes) from an absent payload so corrupted or
// oversize attribution is bucketed as "other" instead of polluting "direct".
func resolveSignupSource(r *http.Request, bodyFallback string) (raw string, invalid bool) {
	if c, err := r.Cookie(signupSourceCookieName); err == nil && c != nil && strings.TrimSpace(c.Value) != "" {
		decoded, err := url.QueryUnescape(c.Value)
		if err != nil || len(decoded) > signupSourceMaxBytes {
			return "", true
		}
		return decoded, false
	}
	trimmed := strings.TrimSpace(bodyFallback)
	if trimmed == "" {
		return "", false
	}
	if len(trimmed) > signupSourceMaxBytes {
		return "", true
	}
	return trimmed, false
}

func parseSignupAcquisition(rawSource, clientPlatform string, invalidSource bool) signupAcquisition {
	cleanedRaw := sanitizeUTF8NoNul(strings.TrimSpace(rawSource))
	if invalidSource || len(cleanedRaw) > signupSourceMaxBytes {
		return signupAcquisition{
			Channel:       "other",
			SignupSurface: obsmetrics.NormalizePlatform(clientPlatform),
		}
	}

	acq := signupAcquisition{
		Channel:       obsmetrics.NormalizeSignupSource(cleanedRaw),
		SignupSurface: obsmetrics.NormalizePlatform(clientPlatform),
		RawSource:     cleanedRaw,
	}

	if strings.HasPrefix(cleanedRaw, "{") {
		var parsed rawSignupSourcePayload
		if err := json.Unmarshal([]byte(cleanedRaw), &parsed); err == nil {
			acq.UTMSource = capTrimmedRunes(parsed.UTMSource, signupSourceValueMaxRune)
			acq.UTMMedium = capTrimmedRunes(parsed.UTMMedium, signupSourceValueMaxRune)
			acq.UTMCampaign = capTrimmedRunes(parsed.UTMCampaign, signupSourceValueMaxRune)
			acq.UTMContent = capTrimmedRunes(parsed.UTMContent, signupSourceValueMaxRune)
			acq.UTMTerm = capTrimmedRunes(parsed.UTMTerm, signupSourceValueMaxRune)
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

// sanitizeUTF8NoNul removes NUL bytes (which PostgreSQL rejects with 22021)
// and replaces any invalid UTF-8 sequences so DB writes can never fail on
// malformed client strings.
func sanitizeUTF8NoNul(value string) string {
	if value == "" {
		return ""
	}
	if !utf8.ValidString(value) {
		value = strings.ToValidUTF8(value, "")
	}
	if strings.IndexByte(value, 0) >= 0 {
		value = strings.ReplaceAll(value, "\x00", "")
	}
	return value
}

func truncateAcquisitionRunes(value string, maxRunes int) string {
	if maxRunes <= 0 || value == "" {
		return ""
	}
	if utf8.RuneCountInString(value) <= maxRunes {
		return value
	}
	count := 0
	for i := range value {
		if count == maxRunes {
			return value[:i]
		}
		count++
	}
	return value
}

func capTrimmedRunes(value string, maxRunes int) string {
	value = strings.TrimSpace(sanitizeUTF8NoNul(value))
	return truncateAcquisitionRunes(value, maxRunes)
}

func sanitizeReferrerHost(raw string) string {
	raw = strings.TrimSpace(sanitizeUTF8NoNul(raw))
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
	return truncateAcquisitionRunes(host, signupSourceHostMaxRune)
}

func sanitizeLandingPath(raw string) string {
	raw = strings.TrimSpace(sanitizeUTF8NoNul(raw))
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
	return truncateAcquisitionRunes(raw, signupSourcePathMaxRune)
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
	rawSource, invalid := resolveSignupSource(r, bodySignupSource)
	acq := parseSignupAcquisition(rawSource, r.Header.Get("X-Client-Platform"), invalid)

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

	// Pass the sanitized rawSource (or "other" sentinel when an oversize/invalid
	// payload was rejected) so Prometheus and PostHog agree on channel="other"
	// rather than collapsing invalid payloads into "direct".
	eventSource := acq.RawSource
	if invalid {
		eventSource = "other"
	}
	evt := analytics.Signup(uuidToString(user.ID), user.Email, eventSource)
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
