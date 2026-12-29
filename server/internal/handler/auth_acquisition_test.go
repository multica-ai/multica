package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/analytics"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type signupSpyAnalyticsClient struct {
	events []analytics.Event
}

func (s *signupSpyAnalyticsClient) Capture(e analytics.Event) {
	s.events = append(s.events, e)
}

func (s *signupSpyAnalyticsClient) Close() {}

type acquisitionMockDB struct {
	db.DBTX
	execSQL  string
	execArgs []any
	execErr  error
}

func (m *acquisitionMockDB) Exec(ctx context.Context, sql string, args ...interface{}) (pgconn.CommandTag, error) {
	m.execSQL = sql
	m.execArgs = args
	if m.execErr != nil {
		return pgconn.CommandTag{}, m.execErr
	}
	return pgconn.NewCommandTag("INSERT 1"), nil
}

func TestParseSignupAcquisition(t *testing.T) {
	t.Parallel()

	t.Run("full_utm_referrer_and_landing", func(t *testing.T) {
		raw := `{"utm_source":"ProductHunt","utm_medium":"launch","utm_campaign":"spring","utm_content":"hero","utm_term":"agents","referrer_origin":"https://www.producthunt.com","landing_path":"/pricing?foo=bar"}`
		got := parseSignupAcquisition(raw, "web", false)
		if got.Channel != "product_hunt" {
			t.Fatalf("channel = %q, want product_hunt", got.Channel)
		}
		if got.UTMSource != "ProductHunt" || got.UTMMedium != "launch" || got.UTMCampaign != "spring" || got.UTMContent != "hero" || got.UTMTerm != "agents" {
			t.Fatalf("unexpected UTM fields: %+v", got)
		}
		if got.ReferrerHost != "www.producthunt.com" {
			t.Fatalf("referrer_host = %q, want www.producthunt.com", got.ReferrerHost)
		}
		if got.LandingPath != "/pricing" {
			t.Fatalf("landing_path = %q, want /pricing", got.LandingPath)
		}
		if got.SignupSurface != "web" {
			t.Fatalf("signup_surface = %q, want web", got.SignupSurface)
		}
	})

	t.Run("organic_referrer_without_utm", func(t *testing.T) {
		raw := `{"referrer_origin":"https://github.com","landing_path":"/docs/quickstart"}`
		got := parseSignupAcquisition(raw, "cli", false)
		if got.Channel != "github" {
			t.Fatalf("channel = %q, want github", got.Channel)
		}
		if got.ReferrerHost != "github.com" {
			t.Fatalf("referrer_host = %q, want github.com", got.ReferrerHost)
		}
		if got.LandingPath != "/docs/quickstart" {
			t.Fatalf("landing_path = %q, want /docs/quickstart", got.LandingPath)
		}
		if got.SignupSurface != "cli" {
			t.Fatalf("signup_surface = %q, want cli", got.SignupSurface)
		}
	})

	t.Run("drops_internal_multica_referrer_and_redacts_invite", func(t *testing.T) {
		raw := `{"referrer_origin":"https://www.multica.ai","landing_path":"/invite/secret-token-123"}`
		got := parseSignupAcquisition(raw, "web", false)
		if got.ReferrerHost != "" {
			t.Fatalf("internal multica referrer should be dropped, got %q", got.ReferrerHost)
		}
		if got.Channel != "invite" {
			t.Fatalf("channel = %q, want invite", got.Channel)
		}
		if got.LandingPath != "/invite/[id]" {
			t.Fatalf("landing_path = %q, want /invite/[id]", got.LandingPath)
		}
	})

	t.Run("direct_landing_only", func(t *testing.T) {
		raw := `{"landing_path":"/pricing"}`
		got := parseSignupAcquisition(raw, "desktop", false)
		if got.Channel != "direct" {
			t.Fatalf("channel = %q, want direct", got.Channel)
		}
		if got.LandingPath != "/pricing" {
			t.Fatalf("landing_path = %q, want /pricing", got.LandingPath)
		}
		if got.SignupSurface != "desktop" {
			t.Fatalf("signup_surface = %q, want desktop", got.SignupSurface)
		}
	})

	t.Run("empty_source_defaults_to_direct_and_unknown_surface", func(t *testing.T) {
		got := parseSignupAcquisition("", "", false)
		if got.Channel != "direct" {
			t.Fatalf("channel = %q, want direct", got.Channel)
		}
		if got.SignupSurface != "unknown" {
			t.Fatalf("signup_surface = %q, want unknown", got.SignupSurface)
		}
	})

	t.Run("multibyte_cjk_truncates_by_rune_and_strips_nul", func(t *testing.T) {
		overLimit := "a" + strings.Repeat("春", 120)
		ninetyCJK := strings.Repeat("中", 90)
		payloadBytes, err := json.Marshal(map[string]string{
			"utm_source":   "google\x00",
			"utm_campaign": overLimit,
			"utm_content":  ninetyCJK,
			"utm_term":     ninetyCJK,
			"landing_path": "/pricing\x00",
		})
		if err != nil {
			t.Fatal(err)
		}
		got := parseSignupAcquisition(string(payloadBytes), "web", false)
		if got.Channel != "google" {
			t.Fatalf("channel = %q, want google", got.Channel)
		}
		if got.UTMSource != "google" {
			t.Fatalf("utm_source = %q, want google (NUL stripped)", got.UTMSource)
		}
		if !utf8.ValidString(got.UTMCampaign) {
			t.Fatalf("utm_campaign is not valid UTF-8: %q", got.UTMCampaign)
		}
		if utf8.RuneCountInString(got.UTMCampaign) != signupSourceValueMaxRune {
			t.Fatalf("utm_campaign rune count = %d, want %d", utf8.RuneCountInString(got.UTMCampaign), signupSourceValueMaxRune)
		}
		if got.UTMContent != ninetyCJK || got.UTMTerm != ninetyCJK {
			t.Fatalf("90-char CJK fields should be preserved intact")
		}
		if got.LandingPath != "/pricing" {
			t.Fatalf("landing_path = %q, want /pricing", got.LandingPath)
		}
		if strings.ContainsRune(got.RawSource, 0) {
			t.Fatalf("raw_source must not contain NUL bytes")
		}
	})

	t.Run("invalid_or_malformed_payload_classifies_as_other_not_direct", func(t *testing.T) {
		if got := parseSignupAcquisition("", "web", true); got.Channel != "other" {
			t.Fatalf("invalid source channel = %q, want other", got.Channel)
		}
		if got := parseSignupAcquisition("{broken-json", "web", false); got.Channel != "other" {
			t.Fatalf("malformed json channel = %q, want other", got.Channel)
		}
	})
}

func TestResolveSignupSourcePrefersCookieAndFallsBackToBody(t *testing.T) {
	t.Parallel()

	cookieVal := `{"utm_source":"github","landing_path":"/"}`
	bodyVal := `{"utm_source":"twitter","landing_path":"/pricing"}`

	reqWithBoth := httptest.NewRequest(http.MethodPost, "/auth/verify-code", nil)
	reqWithBoth.AddCookie(&http.Cookie{Name: signupSourceCookieName, Value: url.QueryEscape(cookieVal)})
	if got, invalid := resolveSignupSource(reqWithBoth, bodyVal); invalid || got != cookieVal {
		t.Fatalf("cookie should win over body fallback: got (%q, %v), want (%q, false)", got, invalid, cookieVal)
	}

	reqBodyOnly := httptest.NewRequest(http.MethodPost, "/auth/verify-code", nil)
	if got, invalid := resolveSignupSource(reqBodyOnly, bodyVal); invalid || got != bodyVal {
		t.Fatalf("body fallback should be used when cookie is absent: got (%q, %v), want (%q, false)", got, invalid, bodyVal)
	}

	oversize := strings.Repeat("a", signupSourceMaxBytes+1)
	if got, invalid := resolveSignupSource(reqBodyOnly, oversize); !invalid || got != "" {
		t.Fatalf("oversize body fallback should be marked invalid: got (%q, %v)", got, invalid)
	}

	reqBadEscape := httptest.NewRequest(http.MethodPost, "/auth/verify-code", nil)
	reqBadEscape.AddCookie(&http.Cookie{Name: signupSourceCookieName, Value: "%ZZ"})
	if got, invalid := resolveSignupSource(reqBadEscape, ""); !invalid || got != "" {
		t.Fatalf("malformed cookie escape should be marked invalid: got (%q, %v)", got, invalid)
	}
}

func TestRecordUserSignupPersistsAndEmitsPostHogEvent(t *testing.T) {
	t.Parallel()

	mock := &acquisitionMockDB{}
	spy := &signupSpyAnalyticsClient{}
	h := &Handler{
		Queries:   db.New(mock),
		Analytics: spy,
		Metrics:   obsmetrics.NewBusinessMetrics(),
	}

	req := httptest.NewRequest(http.MethodPost, "/auth/verify-code", nil)
	req.Header.Set("X-Client-Platform", "web")
	payload := `{"utm_source":"twitter","utm_medium":"social","utm_campaign":"launch","referrer_origin":"https://x.com","landing_path":"/pricing"}`
	req.AddCookie(&http.Cookie{Name: signupSourceCookieName, Value: url.QueryEscape(payload)})

	user := db.User{
		ID:    pgtype.UUID{Bytes: [16]byte{1, 2, 3, 4}, Valid: true},
		Email: "alice@example.com",
	}

	h.recordUserSignup(context.Background(), req, user, "email", "")

	if !strings.Contains(mock.execSQL, "INSERT INTO user_acquisition") {
		t.Fatalf("expected InsertUserAcquisition exec, got SQL: %s", mock.execSQL)
	}
	if len(mock.execArgs) != 11 {
		t.Fatalf("expected 11 args to InsertUserAcquisition, got %d", len(mock.execArgs))
	}
	if mock.execArgs[1] != "twitter" {
		t.Fatalf("channel arg = %v, want twitter", mock.execArgs[1])
	}
	if mock.execArgs[9] != "web" {
		t.Fatalf("signup_surface arg = %v, want web", mock.execArgs[9])
	}

	if len(spy.events) != 1 {
		t.Fatalf("expected 1 PostHog event, got %d", len(spy.events))
	}
	ev := spy.events[0]
	if ev.Name != analytics.EventSignup {
		t.Fatalf("event name = %q, want %q", ev.Name, analytics.EventSignup)
	}
	if ev.Properties["channel"] != "twitter" || ev.Properties["signup_surface"] != "web" ||
		ev.Properties["auth_method"] != "email" || ev.Properties["landing_path"] != "/pricing" ||
		ev.Properties["referrer_host"] != "x.com" {
		t.Fatalf("unexpected signup event properties: %+v", ev.Properties)
	}
	if ev.SetOnce["initial_channel"] != "twitter" || ev.SetOnce["initial_landing_path"] != "/pricing" {
		t.Fatalf("unexpected signup SetOnce properties: %+v", ev.SetOnce)
	}
}

func TestRecordUserSignupOversizeSourceRecordsOtherNotDirect(t *testing.T) {
	t.Parallel()

	mock := &acquisitionMockDB{}
	spy := &signupSpyAnalyticsClient{}
	h := &Handler{
		Queries:   db.New(mock),
		Analytics: spy,
		Metrics:   obsmetrics.NewBusinessMetrics(),
	}

	req := httptest.NewRequest(http.MethodPost, "/auth/verify-code", nil)
	user := db.User{
		ID:    pgtype.UUID{Bytes: [16]byte{5, 6, 7, 8}, Valid: true},
		Email: "overflow@example.com",
	}

	h.recordUserSignup(context.Background(), req, user, "email", strings.Repeat("x", signupSourceMaxBytes+10))

	if mock.execArgs[1] != "other" {
		t.Fatalf("channel arg = %v, want other", mock.execArgs[1])
	}
	if len(spy.events) != 1 || spy.events[0].Properties["channel"] != "other" || spy.events[0].Properties["signup_source"] != "other" {
		t.Fatalf("expected PostHog signup event with channel=other, got %+v", spy.events)
	}
}

func TestRecordUserSignupDoesNotFailWhenDBWriteFails(t *testing.T) {
	t.Parallel()

	mock := &acquisitionMockDB{execErr: errors.New("db unavailable")}
	spy := &signupSpyAnalyticsClient{}
	h := &Handler{
		Queries:   db.New(mock),
		Analytics: spy,
		Metrics:   obsmetrics.NewBusinessMetrics(),
	}

	req := httptest.NewRequest(http.MethodPost, "/auth/google", nil)
	user := db.User{
		ID:    pgtype.UUID{Bytes: [16]byte{9, 8, 7, 6}, Valid: true},
		Email: "bob@example.com",
	}

	// Best-effort: DB write error is logged and swallowed; analytics event still fires.
	h.recordUserSignup(context.Background(), req, user, "google", `{"landing_path":"/"}`)

	if len(spy.events) != 1 || spy.events[0].Name != analytics.EventSignup {
		t.Fatalf("expected signup analytics event even when DB insert fails, got %+v", spy.events)
	}
}
