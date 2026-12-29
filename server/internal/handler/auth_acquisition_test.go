package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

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
		got := parseSignupAcquisition(raw, "web")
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
		got := parseSignupAcquisition(raw, "cli")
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
		got := parseSignupAcquisition(raw, "web")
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
		got := parseSignupAcquisition(raw, "desktop")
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
		got := parseSignupAcquisition("", "")
		if got.Channel != "direct" {
			t.Fatalf("channel = %q, want direct", got.Channel)
		}
		if got.SignupSurface != "unknown" {
			t.Fatalf("signup_surface = %q, want unknown", got.SignupSurface)
		}
	})
}

func TestResolveSignupSourcePrefersCookieAndFallsBackToBody(t *testing.T) {
	t.Parallel()

	cookieVal := `{"utm_source":"github","landing_path":"/"}`
	bodyVal := `{"utm_source":"twitter","landing_path":"/pricing"}`

	reqWithBoth := httptest.NewRequest(http.MethodPost, "/auth/verify-code", nil)
	reqWithBoth.AddCookie(&http.Cookie{Name: signupSourceCookieName, Value: url.QueryEscape(cookieVal)})
	if got := resolveSignupSource(reqWithBoth, bodyVal); got != cookieVal {
		t.Fatalf("cookie should win over body fallback: got %q, want %q", got, cookieVal)
	}

	reqBodyOnly := httptest.NewRequest(http.MethodPost, "/auth/verify-code", nil)
	if got := resolveSignupSource(reqBodyOnly, bodyVal); got != bodyVal {
		t.Fatalf("body fallback should be used when cookie is absent: got %q, want %q", got, bodyVal)
	}

	oversize := strings.Repeat("a", signupSourceMaxLen+1)
	if got := resolveSignupSource(reqBodyOnly, oversize); got != "" {
		t.Fatalf("oversize body fallback should be dropped, got len=%d", len(got))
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
