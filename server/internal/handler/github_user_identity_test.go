package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestWorkspaceAgentGitIdentityMode_DefaultsToHost(t *testing.T) {
	cases := []struct {
		name     string
		settings json.RawMessage
		want     string
	}{
		{name: "nil", settings: nil, want: AgentGitIdentityModeHost},
		{name: "empty object", settings: json.RawMessage(`{}`), want: AgentGitIdentityModeHost},
		{name: "malformed", settings: json.RawMessage(`{bad`), want: AgentGitIdentityModeHost},
		{name: "unknown value", settings: json.RawMessage(`{"agent_git_identity_mode":"oauth"}`), want: AgentGitIdentityModeHost},
		{name: "explicit host", settings: json.RawMessage(`{"agent_git_identity_mode":"host"}`), want: AgentGitIdentityModeHost},
		{name: "explicit bot", settings: json.RawMessage(`{"agent_git_identity_mode":"bot"}`), want: AgentGitIdentityModeBot},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := workspaceAgentGitIdentityMode(tc.settings); got != tc.want {
				t.Fatalf("workspaceAgentGitIdentityMode(%s) = %q, want %q", tc.settings, got, tc.want)
			}
		})
	}
}

func TestValidateAgentGitIdentityModeSetting(t *testing.T) {
	if err := validateAgentGitIdentityModeSetting(map[string]any{}); err != nil {
		t.Fatalf("unexpected error for absent key: %v", err)
	}
	if err := validateAgentGitIdentityModeSetting(map[string]any{"agent_git_identity_mode": "bot"}); err != nil {
		t.Fatalf("unexpected error for bot: %v", err)
	}
	if err := validateAgentGitIdentityModeSetting(map[string]any{"agent_git_identity_mode": "host"}); err != nil {
		t.Fatalf("unexpected error for host: %v", err)
	}
	if err := validateAgentGitIdentityModeSetting(map[string]any{"agent_git_identity_mode": "invalid"}); err == nil {
		t.Fatal("expected error for invalid mode")
	}
	if err := validateAgentGitIdentityModeSetting(map[string]any{"agent_git_identity_mode": 123}); err == nil {
		t.Fatal("expected error for non-string mode")
	}
}

func TestEffectiveUserGitIdentity_NeverUsesLoginEmail(t *testing.T) {
	// Neither GitHub nor manual email configured -> empty (never falls back to login email).
	name, email := effectiveUserGitIdentity("Alice", pgtype.Int8{}, pgtype.Text{}, pgtype.Text{}, pgtype.Text{})
	if name != "" || email != "" {
		t.Fatalf("got (%q, %q), want empty", name, email)
	}

	// GitHub linked without manual override -> uses noreply email + display name.
	name, email = effectiveUserGitIdentity(
		"Alice",
		pgtype.Int8{Int64: 42, Valid: true},
		pgtype.Text{String: "alice-dev", Valid: true},
		pgtype.Text{},
		pgtype.Text{},
	)
	if name != "Alice" || email != "42+alice-dev@users.noreply.github.com" {
		t.Fatalf("got (%q, %q), want (Alice, 42+alice-dev@users.noreply.github.com)", name, email)
	}

	// Manual git_name & git_email override GitHub noreply email.
	name, email = effectiveUserGitIdentity(
		"Alice",
		pgtype.Int8{Int64: 42, Valid: true},
		pgtype.Text{String: "alice-dev", Valid: true},
		pgtype.Text{String: "Alice Smith", Valid: true},
		pgtype.Text{String: "alice@corp.example", Valid: true},
	)
	if name != "Alice Smith" || email != "alice@corp.example" {
		t.Fatalf("got (%q, %q), want (Alice Smith, alice@corp.example)", name, email)
	}
}

func TestValidateGitIdentityFields(t *testing.T) {
	if got, err := validateGitIdentityName("  Alice Smith  "); err != nil || got != "Alice Smith" {
		t.Fatalf("validateGitIdentityName valid = (%q, %v)", got, err)
	}
	if _, err := validateGitIdentityName("Alice\nCo-authored-by: Evil"); err == nil {
		t.Fatal("expected newline injection in git_name to fail")
	}
	if _, err := validateGitIdentityName("Alice <bad>"); err == nil {
		t.Fatal("expected angle brackets in git_name to fail")
	}
	if got, err := validateGitIdentityEmail("  alice@example.com  "); err != nil || got != "alice@example.com" {
		t.Fatalf("validateGitIdentityEmail valid = (%q, %v)", got, err)
	}
	if got, err := validateGitIdentityEmail(""); err != nil || got != "" {
		t.Fatalf("validateGitIdentityEmail clear = (%q, %v)", got, err)
	}
	if _, err := validateGitIdentityEmail("not-an-email"); err == nil {
		t.Fatal("expected invalid email to fail")
	}
	if _, err := validateGitIdentityEmail("Alice <alice@example.com>"); err == nil {
		t.Fatal("expected display-name email format to fail")
	}
}

func TestGitHubUserIdentityState_DisjointFromWorkspaceState(t *testing.T) {
	t.Setenv("GITHUB_WEBHOOK_SECRET", "test-webhook-secret")
	state, err := signGitHubUserIdentityState("11111111-1111-1111-1111-111111111111", false)
	if err != nil {
		t.Fatalf("signGitHubUserIdentityState: %v", err)
	}
	userID, _, desktop, ok := verifyGitHubUserIdentityState(state)
	if !ok || userID != "11111111-1111-1111-1111-111111111111" || desktop {
		t.Fatalf("verifyGitHubUserIdentityState = (%q, %v, %v)", userID, desktop, ok)
	}
	if _, _, _, ok := verifyGitHubUserIdentityState(state + "x"); ok {
		t.Fatal("tampered state unexpectedly verified")
	}
	// Workspace state must not verify as user state.
	wsState, err := signGitHubState("22222222-2222-2222-2222-222222222222", false)
	if err != nil {
		t.Fatalf("signGitHubState: %v", err)
	}
	if _, _, _, ok := verifyGitHubUserIdentityState(wsState); ok {
		t.Fatal("workspace state unexpectedly verified as user identity state")
	}
}

func TestParseGitHubOwnerRepo(t *testing.T) {
	cases := []struct {
		raw       string
		wantOwner string
		wantRepo  string
		wantOK    bool
	}{
		{"https://github.com/Multica-AI/Multica.git", "multica-ai", "multica", true},
		{"https://github.com/multica-ai/multica", "multica-ai", "multica", true},
		{"git@github.com:multica-ai/multica-cloud.git", "multica-ai", "multica-cloud", true},
		{"https://gitlab.com/multica-ai/multica.git", "", "", false},
		{"https://github.com/only-owner", "", "", false},
		{"", "", "", false},
	}
	for _, tc := range cases {
		owner, repo, ok := parseGitHubOwnerRepo(tc.raw)
		if ok != tc.wantOK || owner != tc.wantOwner || repo != tc.wantRepo {
			t.Fatalf("parseGitHubOwnerRepo(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.raw, owner, repo, ok, tc.wantOwner, tc.wantRepo, tc.wantOK)
		}
	}
}

func TestGitHubBotIdentity_UsesBotUserIDNotAppID(t *testing.T) {
	// 1. Live lookup resolves real bot user ID (49699333), ignoring GITHUB_APP_ID (29110).
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/multica-app[bot]":
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 49699333, "login": "multica-app[bot]"})
		case "/users/offline-app[bot]", "/user/77777":
			http.Error(w, "upstream outage", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevBase := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	t.Setenv("GITHUB_APP_SLUG", "multica-app")
	t.Setenv("GITHUB_APP_ID", "29110")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "")
	t.Setenv("GITHUB_APP_BOT_USER_ID", "")

	login, email := githubBotIdentity(context.Background())
	if login != "multica-app[bot]" || email != "49699333+multica-app[bot]@users.noreply.github.com" {
		t.Fatalf("githubBotIdentity() = (%q, %q), want bot user id 49699333", login, email)
	}
	// Second call hits in-process cache.
	_, _ = githubBotIdentity(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("expected cached bot user id lookup (1 hit), got %d", hits.Load())
	}

	// 2. Explicit GITHUB_APP_BOT_USER_ID acts as offline fallback when GitHub is
	// unreachable (502), never falling back to GITHUB_APP_ID.
	t.Setenv("GITHUB_APP_SLUG", "offline-app")
	t.Setenv("GITHUB_APP_BOT_USER_ID", "77777")
	login, email = githubBotIdentity(context.Background())
	if login != "offline-app[bot]" || email != "77777+offline-app[bot]@users.noreply.github.com" {
		t.Fatalf("offline env override githubBotIdentity() = (%q, %q)", login, email)
	}

	// 3. Unresolved bot user falls back to github@multica.ai (never GITHUB_APP_ID).
	t.Setenv("GITHUB_APP_BOT_USER_ID", "")
	t.Setenv("GITHUB_APP_SLUG", "unknown-bot")
	login, email = githubBotIdentity(context.Background())
	if login != "unknown-bot[bot]" || email != "github@multica.ai" {
		t.Fatalf("fallback githubBotIdentity() = (%q, %q)", login, email)
	}
}

func TestGitHubBotIdentity_CalibratesCanonicalSlugFromGitHubApp(t *testing.T) {
	pemBytes, _ := generateTestRSAKeyPEM(t)

	currentTime := time.Date(2026, 12, 21, 3, 0, 0, 0, time.UTC)
	prevNow := githubIdentityNow
	githubIdentityNow = func() time.Time { return currentTime }
	t.Cleanup(func() { githubIdentityNow = prevNow })

	var appHits atomic.Int32
	var userHits atomic.Int32
	liveSlug := "multica-team"
	failApp := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app":
			appHits.Add(1)
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				http.Error(w, "missing app jwt", http.StatusUnauthorized)
				return
			}
			if failApp {
				http.Error(w, "upstream outage", http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": liveSlug})
		case "/users/multica-team[bot]":
			userHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 280593070, "login": "multica-team[bot]", "type": "Bot"})
		case "/users/multica-ai[bot]":
			userHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 280593070, "login": "multica-ai[bot]", "type": "Bot"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevBase := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	// Stale GITHUB_APP_SLUG ("multica-staging") must be overridden by live GET /app ("multica-team").
	t.Setenv("GITHUB_APP_SLUG", "multica-staging")
	t.Setenv("GITHUB_APP_ID", "3551741")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
	t.Setenv("GITHUB_APP_BOT_USER_ID", "")

	login, email := githubBotIdentity(context.Background())
	if login != "multica-team[bot]" || email != "280593070+multica-team[bot]@users.noreply.github.com" {
		t.Fatalf("githubBotIdentity() = (%q, %q), want canonical multica-team[bot]", login, email)
	}
	if effective := effectiveGitHubAppSlug(context.Background()); effective != "multica-team" {
		t.Fatalf("effectiveGitHubAppSlug() = %q, want multica-team", effective)
	}
	if appHits.Load() != 1 || userHits.Load() != 1 {
		t.Fatalf("expected cached lookups (1/1), got app=%d user=%d", appHits.Load(), userHits.Load())
	}

	// Matching GITHUB_APP_BOT_USER_ID uses cached lookups (zero extra hits within TTL).
	t.Setenv("GITHUB_APP_BOT_USER_ID", "280593070")
	login, email = githubBotIdentity(context.Background())
	if login != "multica-team[bot]" || email != "280593070+multica-team[bot]@users.noreply.github.com" {
		t.Fatalf("githubBotIdentity(with bot id) = (%q, %q), want multica-team[bot]", login, email)
	}
	if appHits.Load() != 1 || userHits.Load() != 1 {
		t.Fatalf("expected zero extra calls within TTL, got app=%d user=%d", appHits.Load(), userHits.Load())
	}

	// Transient GitHub outage after TTL preserves last-known canonical slug (stale-while-error)
	// and backs off retries instead of hammering /app or reverting to stale GITHUB_APP_SLUG.
	failApp = true
	currentTime = currentTime.Add(githubAppSlugCacheTTL + time.Minute)
	login, email = githubBotIdentity(context.Background())
	if login != "multica-team[bot]" || email != "280593070+multica-team[bot]@users.noreply.github.com" {
		t.Fatalf("stale-while-error githubBotIdentity() = (%q, %q), want multica-team[bot]", login, email)
	}
	if appHits.Load() != 2 {
		t.Fatalf("expected 1 refresh attempt after TTL (total 2), got %d", appHits.Load())
	}
	// Within failure backoff window, no second hit is made.
	_, _ = githubBotIdentity(context.Background())
	if appHits.Load() != 2 {
		t.Fatalf("expected failure backoff to skip immediate retry, got %d hits", appHits.Load())
	}

	// After GitHub recovers with a renamed App slug, calibration picks up the new slug automatically.
	failApp = false
	liveSlug = "multica-ai"
	t.Setenv("GITHUB_APP_BOT_USER_ID", "")
	currentTime = currentTime.Add(githubBotLookupFailureBackoff + time.Second)
	login, email = githubBotIdentity(context.Background())
	if login != "multica-ai[bot]" || email != "280593070+multica-ai[bot]@users.noreply.github.com" {
		t.Fatalf("post-rename githubBotIdentity() = (%q, %q), want multica-ai[bot]", login, email)
	}
}

func TestGitHubBotIdentity_CalibratesAndRejectsFalsifiedBotUserIDs(t *testing.T) {
	pemBytes, _ := generateTestRSAKeyPEM(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/app":
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": "multica-team"})
		case "/users/multica-team[bot]":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 222, "login": "multica-team[bot]", "type": "Bot"})
		case "/user/280593070":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 280593070, "login": "multica-team[bot]", "type": "Bot"})
		case "/user/999999":
			// Non-bot human user account must be rejected (never written into bot email).
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 999999, "login": "some-human", "type": "User"})
		case "/user/888888":
			// Bot belonging to a different GitHub App must be rejected when App slug is known.
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 888888, "login": "other-app[bot]", "type": "Bot"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevBase := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	// 1. Misconfigured GITHUB_APP_BOT_USER_ID=111 (accidentally copied App ID)
	// must be overridden by live bot user ID 222 from /users/multica-team[bot].
	t.Setenv("GITHUB_APP_ID", "111")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
	t.Setenv("GITHUB_APP_SLUG", "multica-staging")
	t.Setenv("GITHUB_APP_BOT_USER_ID", "111")

	login, email := githubBotIdentity(context.Background())
	if login != "multica-team[bot]" || email != "222+multica-team[bot]@users.noreply.github.com" {
		t.Fatalf("misconfigured App ID in GITHUB_APP_BOT_USER_ID = (%q, %q), want 222+multica-team[bot]", login, email)
	}

	// 2. Without App JWT, valid Bot ID 280593070 calibrates stale slug via GET /user/280593070.
	t.Setenv("GITHUB_APP_ID", "")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "")
	t.Setenv("GITHUB_APP_SLUG", "multica-staging")
	t.Setenv("GITHUB_APP_BOT_USER_ID", "280593070")
	login, email = githubBotIdentity(context.Background())
	if login != "multica-team[bot]" || email != "280593070+multica-team[bot]@users.noreply.github.com" {
		t.Fatalf("githubBotIdentity(by user id) = (%q, %q), want 280593070+multica-team[bot]", login, email)
	}

	// 3. Without App JWT, proven non-Bot human account (999999) must NOT enter the email.
	t.Setenv("GITHUB_APP_BOT_USER_ID", "999999")
	login, email = githubBotIdentity(context.Background())
	if login != "multica-staging[bot]" || email != "github@multica.ai" {
		t.Fatalf("non-Bot GITHUB_APP_BOT_USER_ID = (%q, %q), want fallback github@multica.ai", login, email)
	}

	// 4. With App JWT where /users/<slug>[bot] returns 404, a Bot ID belonging
	// to a different App (other-app[bot]) must be rejected.
	srvMismatch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/app":
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": "multica-only"})
		case "/user/888888":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 888888, "login": "other-app[bot]", "type": "Bot"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srvMismatch.Close()
	githubAPIBase = srvMismatch.URL
	t.Setenv("GITHUB_APP_ID", "111")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
	t.Setenv("GITHUB_APP_SLUG", "multica-only")
	t.Setenv("GITHUB_APP_BOT_USER_ID", "888888")

	login, email = githubBotIdentity(context.Background())
	if login != "multica-only[bot]" || email != "github@multica.ai" {
		t.Fatalf("different-bot GITHUB_APP_BOT_USER_ID = (%q, %q), want fallback github@multica.ai", login, email)
	}
}

func TestGitHubBotIdentity_RenameOutagePreservesVerifiedIDAndRejectsAppIDOverride(t *testing.T) {
	pemBytes, _ := generateTestRSAKeyPEM(t)

	var clockMu sync.Mutex
	currentTime := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	prevNow := githubIdentityNow
	githubIdentityNow = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return currentTime
	}
	t.Cleanup(func() { githubIdentityNow = prevNow })

	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		currentTime = currentTime.Add(d)
		clockMu.Unlock()
	}

	t.Run("rename during outage retains verified app bot ID across checkout and claim", func(t *testing.T) {
		var stateMu sync.Mutex
		liveSlug := "old-app"
		failUserLookups := false
		var newAppUserOKHits atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			stateMu.Lock()
			slug := liveSlug
			failUsers := failUserLookups
			stateMu.Unlock()

			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/app":
				_ = json.NewEncoder(w).Encode(map[string]any{"slug": slug})
			case "/users/old-app[bot]":
				if failUsers {
					http.Error(w, "upstream outage", http.StatusBadGateway)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 222, "login": "old-app[bot]", "type": "Bot"})
			case "/users/new-app[bot]":
				if failUsers {
					http.Error(w, "upstream outage", http.StatusBadGateway)
					return
				}
				newAppUserOKHits.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 222, "login": "new-app[bot]", "type": "Bot"})
			case "/user/111", "/user/333":
				http.Error(w, "upstream outage", http.StatusBadGateway)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		prevBase := githubAPIBase
		githubAPIBase = srv.URL
		t.Cleanup(func() { githubAPIBase = prevBase })

		// Misconfigured GITHUB_APP_BOT_USER_ID=111 (matches GITHUB_APP_ID=111).
		t.Setenv("GITHUB_APP_ID", "111")
		t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
		t.Setenv("GITHUB_APP_SLUG", "stale-slug")
		t.Setenv("GITHUB_APP_BOT_USER_ID", "111")

		// 1. Initial live calibration resolves canonical slug old-app and real Bot ID 222.
		login, email := githubBotIdentity(context.Background())
		if login != "old-app[bot]" || email != "222+old-app[bot]@users.noreply.github.com" {
			t.Fatalf("initial checkout identity = (%q, %q), want 222+old-app[bot]", login, email)
		}
		login, email = githubBotIdentityCached()
		if login != "old-app[bot]" || email != "222+old-app[bot]@users.noreply.github.com" {
			t.Fatalf("initial cached claim identity = (%q, %q), want 222+old-app[bot]", login, email)
		}

		// 2. Advance past /app TTL: App is renamed to new-app while both /users
		// and /user/{id} return 502. Both checkout and claim must keep verified
		// Bot ID 222 for the same App and never regress to 111.
		advanceClock(githubAppSlugCacheTTL + time.Minute)
		stateMu.Lock()
		liveSlug = "new-app"
		failUserLookups = true
		stateMu.Unlock()

		login, email = githubBotIdentity(context.Background())
		if login != "new-app[bot]" || email != "222+new-app[bot]@users.noreply.github.com" {
			t.Fatalf("rename+outage checkout identity = (%q, %q), want 222+new-app[bot]", login, email)
		}
		login, email = githubBotIdentityCached()
		if login != "new-app[bot]" || email != "222+new-app[bot]@users.noreply.github.com" {
			t.Fatalf("rename+outage cached claim identity = (%q, %q), want 222+new-app[bot]", login, email)
		}

		// Even an arbitrary wrong override != GITHUB_APP_ID (e.g. 333) must not
		// supersede the verified App Bot ID 222 during the outage.
		t.Setenv("GITHUB_APP_BOT_USER_ID", "333")
		login, email = githubBotIdentity(context.Background())
		if login != "new-app[bot]" || email != "222+new-app[bot]@users.noreply.github.com" {
			t.Fatalf("rename+outage arbitrary override checkout identity = (%q, %q), want 222+new-app[bot]", login, email)
		}
		login, email = githubBotIdentityCached()
		if login != "new-app[bot]" || email != "222+new-app[bot]@users.noreply.github.com" {
			t.Fatalf("rename+outage arbitrary override cached claim identity = (%q, %q), want 222+new-app[bot]", login, email)
		}

		// 3. Recovery after failure backoff: /users/new-app[bot] returns 222 again
		// and both paths stay calibrated on 222+new-app[bot].
		t.Setenv("GITHUB_APP_BOT_USER_ID", "111")
		advanceClock(githubBotLookupFailureBackoff + time.Second)
		stateMu.Lock()
		failUserLookups = false
		stateMu.Unlock()

		login, email = githubBotIdentity(context.Background())
		if login != "new-app[bot]" || email != "222+new-app[bot]@users.noreply.github.com" {
			t.Fatalf("post-recovery checkout identity = (%q, %q), want 222+new-app[bot]", login, email)
		}
		if newAppUserOKHits.Load() != 1 {
			t.Fatalf("expected live /users/new-app[bot] recovery lookup once, got %d", newAppUserOKHits.Load())
		}
		login, email = githubBotIdentityCached()
		if login != "new-app[bot]" || email != "222+new-app[bot]@users.noreply.github.com" {
			t.Fatalf("post-recovery cached claim identity = (%q, %q), want 222+new-app[bot]", login, email)
		}
		if newAppUserOKHits.Load() != 1 {
			t.Fatalf("cached claim path triggered unexpected recovery lookup: %d", newAppUserOKHits.Load())
		}
	})

	t.Run("cold start with App ID pasted as bot user ID falls back safely during outage", func(t *testing.T) {
		var stateMu sync.Mutex
		failUserLookups := true

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			stateMu.Lock()
			failUsers := failUserLookups
			stateMu.Unlock()

			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/app":
				_ = json.NewEncoder(w).Encode(map[string]any{"slug": "fresh-app"})
			case "/users/fresh-app[bot]":
				if failUsers {
					http.Error(w, "upstream outage", http.StatusBadGateway)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 222, "login": "fresh-app[bot]", "type": "Bot"})
			case "/user/111":
				http.Error(w, "upstream outage", http.StatusBadGateway)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		prevBase := githubAPIBase
		githubAPIBase = srv.URL
		t.Cleanup(func() { githubAPIBase = prevBase })

		t.Setenv("GITHUB_APP_ID", "111")
		t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
		t.Setenv("GITHUB_APP_SLUG", "env-slug")
		t.Setenv("GITHUB_APP_BOT_USER_ID", "111")

		// Cold claim before any /app call must not emit 111+env-slug[bot].
		login, email := githubBotIdentityCached()
		if login != "env-slug[bot]" || email != "github@multica.ai" {
			t.Fatalf("cold cached claim with App ID override = (%q, %q), want github@multica.ai", login, email)
		}

		// Checkout resolves /app -> fresh-app while both user lookups return 502:
		// must fall back safely to github@multica.ai instead of 111+fresh-app[bot].
		login, email = githubBotIdentity(context.Background())
		if login != "fresh-app[bot]" || email != "github@multica.ai" {
			t.Fatalf("cold outage checkout identity = (%q, %q), want fresh-app[bot] with github@multica.ai", login, email)
		}
		login, email = githubBotIdentityCached()
		if login != "fresh-app[bot]" || email != "github@multica.ai" {
			t.Fatalf("post-app outage cached claim identity = (%q, %q), want fresh-app[bot] with github@multica.ai", login, email)
		}

		// Recovery calibrates to real Bot User ID 222 on both paths.
		advanceClock(githubBotLookupFailureBackoff + time.Second)
		stateMu.Lock()
		failUserLookups = false
		stateMu.Unlock()

		login, email = githubBotIdentity(context.Background())
		if login != "fresh-app[bot]" || email != "222+fresh-app[bot]@users.noreply.github.com" {
			t.Fatalf("recovered checkout identity = (%q, %q), want 222+fresh-app[bot]", login, email)
		}
		login, email = githubBotIdentityCached()
		if login != "fresh-app[bot]" || email != "222+fresh-app[bot]@users.noreply.github.com" {
			t.Fatalf("recovered cached claim identity = (%q, %q), want 222+fresh-app[bot]", login, email)
		}
	})
}

func TestGitHubBotIdentityCached_NeverCallsGitHubAPI(t *testing.T) {
	pemBytes, _ := generateTestRSAKeyPEM(t)

	var hits atomic.Int32
	unexpectedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "unexpected outbound GitHub API call", http.StatusInternalServerError)
	}))
	defer unexpectedSrv.Close()

	prevBase := githubAPIBase
	githubAPIBase = unexpectedSrv.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	t.Setenv("GITHUB_APP_ID", "55555")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
	t.Setenv("GITHUB_APP_SLUG", "multica-fast")
	t.Setenv("GITHUB_APP_BOT_USER_ID", "280593070")

	login, email := githubBotIdentityCached()
	if hits.Load() != 0 {
		t.Fatalf("githubBotIdentityCached() made %d HTTP calls, want 0", hits.Load())
	}
	if login != "multica-fast[bot]" || email != "280593070+multica-fast[bot]@users.noreply.github.com" {
		t.Fatalf("cold githubBotIdentityCached() = (%q, %q)", login, email)
	}

	// Once live checkout warms the cache, githubBotIdentityCached() returns the
	// calibrated canonical slug & bot user ID with zero network calls.
	var warmHits atomic.Int32
	warmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		warmHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/app":
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": "multica-canonical"})
		case "/users/multica-canonical[bot]":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 280593070, "login": "multica-canonical[bot]", "type": "Bot"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer warmSrv.Close()
	githubAPIBase = warmSrv.URL

	_, _ = githubBotIdentity(context.Background())
	before := warmHits.Load()
	login, email = githubBotIdentityCached()
	if warmHits.Load() != before {
		t.Fatalf("warm githubBotIdentityCached() made unexpected HTTP calls: before=%d after=%d", before, warmHits.Load())
	}
	if login != "multica-canonical[bot]" || email != "280593070+multica-canonical[bot]@users.noreply.github.com" {
		t.Fatalf("warm githubBotIdentityCached() = (%q, %q), want calibrated multica-canonical[bot]", login, email)
	}
}

func TestClaimTask_ManagedBotMakesNoOutboundGitHubCalls(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	pemBytes, _ := generateTestRSAKeyPEM(t)

	var hits atomic.Int32
	unexpectedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "unexpected outbound GitHub API call", http.StatusInternalServerError)
	}))
	defer unexpectedSrv.Close()

	prevBase := githubAPIBase
	githubAPIBase = unexpectedSrv.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	t.Setenv("GITHUB_APP_ID", "66666")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
	t.Setenv("GITHUB_APP_SLUG", "multica-claim")
	t.Setenv("GITHUB_APP_BOT_USER_ID", "280593070")

	runtimeID := setupWorkspaceMcpClaimFixture(t, ctx, "bot-claim-fast", `{}`)
	if _, err := testPool.Exec(ctx,
		`UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) || '{"agent_git_identity_mode":"bot"}'::jsonb WHERE id = $1`,
		testWorkspaceID); err != nil {
		t.Fatalf("enable bot mode on test workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(),
			`UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) - 'agent_git_identity_mode' WHERE id = $1`,
			testWorkspaceID)
	})

	code, task, raw := claimTaskForTest(t, runtimeID)
	if code != http.StatusOK || task == nil {
		t.Fatalf("claim failed: %d %s", code, raw)
	}
	if hits.Load() != 0 {
		t.Fatalf("claim made %d outbound GitHub API calls, want 0", hits.Load())
	}
	if task.GitHubBotName != "multica-claim[bot]" || task.GitHubBotEmail != "280593070+multica-claim[bot]@users.noreply.github.com" {
		t.Fatalf("claim bot identity = (%q, %q), want env fast-path identity", task.GitHubBotName, task.GitHubBotEmail)
	}
}

func TestGitHubBotIdentity_ConcurrentRefreshCoalescesAndNeverRegressesToStaleSlug(t *testing.T) {
	pemBytes, _ := generateTestRSAKeyPEM(t)

	var mu sync.Mutex
	currentTime := time.Date(2026, 12, 21, 4, 0, 0, 0, time.UTC)
	prevNow := githubIdentityNow
	githubIdentityNow = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return currentTime
	}
	t.Cleanup(func() { githubIdentityNow = prevNow })

	var appHits atomic.Int32
	enteredRefresh := make(chan struct{})
	releaseRefresh := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseRefresh) }) }

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app":
			n := appHits.Add(1)
			if n == 1 {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"slug": "old-slug"})
				return
			}
			// Second request (after TTL expiry): pause so a second concurrent
			// caller joins the same singleflight lookup; if coalescing failed,
			// a third request would hit 502 and try to clobber the new slug.
			if n == 2 {
				close(enteredRefresh)
				<-releaseRefresh
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"slug": "new-slug"})
				return
			}
			http.Error(w, "late failure must never happen or clobber", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer release()

	prevBase := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	t.Setenv("GITHUB_APP_ID", "777777")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
	t.Setenv("GITHUB_APP_SLUG", "env-slug")

	// Seed cache with "old-slug".
	if got := effectiveGitHubAppSlug(context.Background()); got != "old-slug" {
		t.Fatalf("seed effectiveGitHubAppSlug() = %q, want old-slug", got)
	}

	// Expire TTL and fire two concurrent refreshes.
	mu.Lock()
	currentTime = currentTime.Add(githubAppSlugCacheTTL + time.Minute)
	mu.Unlock()

	results := make([]string, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		results[0] = effectiveGitHubAppSlug(context.Background())
	}()
	<-enteredRefresh
	go func() {
		defer wg.Done()
		results[1] = effectiveGitHubAppSlug(context.Background())
	}()
	// Give the second goroutine a brief moment to attach to the in-flight call.
	time.Sleep(25 * time.Millisecond)
	release()
	wg.Wait()

	if appHits.Load() != 2 {
		t.Fatalf("expected coalesced refresh (2 total /app hits), got %d", appHits.Load())
	}
	if results[0] != "new-slug" || results[1] != "new-slug" {
		t.Fatalf("concurrent refresh results = %v, want [new-slug new-slug]", results)
	}
	if got := effectiveGitHubAppSlug(context.Background()); got != "new-slug" {
		t.Fatalf("subsequent effectiveGitHubAppSlug() = %q, want new-slug", got)
	}

	// Directly verify monotonic guard: a slow failed fetch cannot overwrite a
	// fresher unexpired entry in ttlSingleflightCache.
	c := newTTLSingleflightCache[string]()
	const testKey = "k"
	c.entries[testKey] = ttlCacheEntry[string]{
		value:     "old-slug",
		hasValue:  true,
		expiresAt: currentTime.Add(-time.Second),
	}
	inFetch := make(chan struct{})
	finishFail := make(chan struct{})
	done := make(chan string, 1)
	go func() {
		val, _ := c.Get(context.Background(), testKey, githubBotLookupFailureBackoff, func(context.Context) (string, time.Duration, bool) {
			close(inFetch)
			<-finishFail
			return "", 0, false
		})
		done <- val
	}()
	<-inFetch
	// Simulate another writer landing a fresher unexpired "new-slug" while the
	// slow failing fetch is still in flight.
	c.mu.Lock()
	c.entries[testKey] = ttlCacheEntry[string]{
		value:     "new-slug",
		hasValue:  true,
		expiresAt: currentTime.Add(githubAppSlugCacheTTL),
	}
	c.mu.Unlock()
	close(finishFail)

	if got := <-done; got != "new-slug" {
		t.Fatalf("slow failure returned %q, want fresher new-slug", got)
	}
	if cached, ok := c.GetCached(testKey); !ok || cached != "new-slug" {
		t.Fatalf("cache after late failure = (%q, %v), want (new-slug, true)", cached, ok)
	}
}

func TestCreateRepositoriesInstallationToken_MultiRepo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			// Installation permissions are unreadable here; the mint still
			// proceeds and asks for every optional permission.
			http.NotFound(w, r)
			return
		}
		var req struct {
			Repositories []string `json:"repositories"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.Repositories) != 2 {
			t.Fatalf("expected 2 repos, got %v", req.Repositories)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token": "ghs_multi_repo_token",
			"repositories": []map[string]any{
				{"name": "multica", "owner": map[string]any{"login": "multica-ai"}},
				{"name": "multica-cloud", "owner": map[string]any{"login": "multica-ai"}},
			},
		})
	}))
	defer srv.Close()

	prevBase := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	tok, err := createRepositoriesInstallationToken(context.Background(), "jwt", 101, "multica-ai", []string{"multica", "multica-cloud"}, managedAgentTokenOptionalPermissions)
	if err != nil || tok != "ghs_multi_repo_token" {
		t.Fatalf("createRepositoriesInstallationToken = (%q, %v)", tok, err)
	}
}

// The multi-repository path passes on the optional permissions the
// installation grants, falls back to core plus issues write when the
// installation cannot be read, and retries with the core set when GitHub
// still refuses the request as ungranted.
func TestCreateRepositoriesInstallationToken_RequestsGrantedPermissions(t *testing.T) {
	core := map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"}
	with := func(extra map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range core {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	for _, tc := range []struct {
		name         string
		installGet   int // status for GET /app/installations/101
		granted      map[string]string
		refuseIssues bool
		want         []map[string]string
	}{
		{
			name:       "checks and actions granted, issues not",
			installGet: http.StatusOK,
			granted:    with(map[string]string{"actions": "read", "checks": "read", "statuses": "read"}),
			want:       []map[string]string{with(map[string]string{"actions": "read", "checks": "read", "statuses": "read"})},
		},
		{
			name:       "actions and workflows write passed on",
			installGet: http.StatusOK,
			granted:    with(map[string]string{"issues": "write", "actions": "write", "checks": "read", "statuses": "read", "workflows": "write"}),
			want:       []map[string]string{with(map[string]string{"issues": "write", "actions": "write", "checks": "read", "statuses": "read", "workflows": "write"})},
		},
		{
			name:       "workflows omitted when not granted",
			installGet: http.StatusOK,
			granted:    with(map[string]string{"issues": "write", "actions": "write", "checks": "read", "statuses": "read"}),
			want:       []map[string]string{with(map[string]string{"issues": "write", "actions": "write", "checks": "read", "statuses": "read"})},
		},
		{
			name:       "everything but actions",
			installGet: http.StatusOK,
			granted:    with(map[string]string{"issues": "write", "checks": "read", "statuses": "read"}),
			want:       []map[string]string{with(map[string]string{"issues": "write", "checks": "read", "statuses": "read"})},
		},
		{
			name:       "installation unreadable, issues granted",
			installGet: http.StatusInternalServerError,
			want:       []map[string]string{with(map[string]string{"issues": "write"})},
		},
		{
			name:         "installation unreadable, issues refused",
			installGet:   http.StatusInternalServerError,
			refuseIssues: true,
			want:         []map[string]string{with(map[string]string{"issues": "write"}), core},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requested []map[string]string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodGet && r.URL.Path == "/app/installations/101" {
					w.WriteHeader(tc.installGet)
					_ = json.NewEncoder(w).Encode(map[string]any{"permissions": tc.granted})
					return
				}
				var req struct {
					Permissions map[string]string `json:"permissions"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				requested = append(requested, req.Permissions)
				if tc.refuseIssues && req.Permissions["issues"] != "" {
					w.WriteHeader(http.StatusUnprocessableEntity)
					_ = json.NewEncoder(w).Encode(map[string]any{"message": "The permissions requested are not granted to this installation."})
					return
				}
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"token": "ghs_multi",
					"repositories": []map[string]any{
						{"name": "multica", "owner": map[string]any{"login": "multica-ai"}},
						{"name": "multica-cloud", "owner": map[string]any{"login": "multica-ai"}},
					},
				})
			}))
			defer srv.Close()

			prevBase := githubAPIBase
			githubAPIBase = srv.URL
			t.Cleanup(func() { githubAPIBase = prevBase })

			tok, err := createRepositoriesInstallationToken(context.Background(), "jwt", 101, "multica-ai", []string{"multica", "multica-cloud"}, managedAgentTokenOptionalPermissions)
			if err != nil || tok != "ghs_multi" {
				t.Fatalf("createRepositoriesInstallationToken = (%q, %v)", tok, err)
			}
			if !reflect.DeepEqual(requested, tc.want) {
				t.Fatalf("token requests: got %v want %v", requested, tc.want)
			}
		})
	}
}

func TestGitHubSetupCallback_UserIdentityLink(t *testing.T) {
	if testHandler == nil {
		t.Fatal("handler fixture requires an isolated database")
	}
	t.Setenv("GITHUB_WEBHOOK_SECRET", "user-identity-test-secret")
	t.Setenv("FRONTEND_ORIGIN", "https://app.multica.test")

	cases := []struct {
		name    string
		desktop bool
	}{
		{name: "web", desktop: false},
		{name: "desktop", desktop: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			userID := dbfx.User(t, "OAuth Link User", fmt.Sprintf("oauth-link-%s-%d@example.com", tc.name, time.Now().UnixNano()))

			var exchanged, fetchedUser, revoked atomic.Int32
			stubGitHubOwnership(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/login/oauth/access_token":
					exchanged.Add(1)
					if r.Method != http.MethodPost || r.FormValue("code") != "valid-user-code" || r.FormValue("client_id") != "test-client" || r.FormValue("client_secret") != "test-client-secret" {
						t.Errorf("unexpected token exchange request: %s %s", r.Method, r.URL.Path)
						http.Error(w, "bad exchange", http.StatusBadRequest)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "ghu_personal_token"})
				case "/user":
					fetchedUser.Add(1)
					if r.Header.Get("Authorization") != "Bearer ghu_personal_token" {
						t.Errorf("GET /user Authorization = %q, want Bearer ghu_personal_token", r.Header.Get("Authorization"))
						http.Error(w, "unauthorized", http.StatusUnauthorized)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"id": 987654, "login": "jiayuan-dev"})
				case "/applications/test-client/token":
					revoked.Add(1)
					id, secret, _ := r.BasicAuth()
					var body struct {
						AccessToken string `json:"access_token"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("decode revoke body: %v", err)
					}
					if r.Method != http.MethodDelete || id != "test-client" || secret != "test-client-secret" || body.AccessToken != "ghu_personal_token" {
						t.Errorf("unexpected revoke request: %s id=%q token=%q", r.Method, id, body.AccessToken)
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected GitHub request path: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})

			state, err := signGitHubUserIdentityState(userID, tc.desktop)
			if err != nil {
				t.Fatalf("signGitHubUserIdentityState: %v", err)
			}
			req := httptest.NewRequest(
				http.MethodGet,
				fmt.Sprintf("/api/github/setup?code=valid-user-code&state=%s", url.QueryEscape(state)),
				nil,
			)
			rec := httptest.NewRecorder()
			testHandler.GitHubSetupCallback(rec, req)

			if tc.desktop {
				if rec.Code != http.StatusOK {
					t.Fatalf("desktop callback status = %d, want 200; body=%s", rec.Code, rec.Body.String())
				}
				if !strings.Contains(rec.Body.String(), "GitHub linked") {
					t.Fatalf("desktop callback body = %q, want GitHub linked", rec.Body.String())
				}
			} else {
				wantLoc := "https://app.multica.test/settings?tab=profile&section=git-identity&github_linked=1"
				if rec.Code != http.StatusFound || rec.Header().Get("Location") != wantLoc {
					t.Fatalf("web callback = %d %q, want 302 %q", rec.Code, rec.Header().Get("Location"), wantLoc)
				}
			}

			if exchanged.Load() != 1 || fetchedUser.Load() != 1 || revoked.Load() != 1 {
				t.Fatalf("github calls: exchanged=%d fetchedUser=%d revoked=%d, want 1/1/1", exchanged.Load(), fetchedUser.Load(), revoked.Load())
			}

			user, err := testHandler.Queries.GetUser(context.Background(), parseUUID(userID))
			if err != nil {
				t.Fatalf("GetUser: %v", err)
			}
			if !user.GithubUserID.Valid || user.GithubUserID.Int64 != 987654 || !user.GithubLogin.Valid || user.GithubLogin.String != "jiayuan-dev" {
				t.Fatalf("persisted user github identity = (%v, %v), want (987654, jiayuan-dev)", user.GithubUserID, user.GithubLogin)
			}
		})
	}
}

func TestGitHubSetupCallback_UserIdentityLinkFailures(t *testing.T) {
	if testHandler == nil {
		t.Fatal("handler fixture requires an isolated database")
	}
	t.Setenv("GITHUB_WEBHOOK_SECRET", "user-identity-test-secret")
	t.Setenv("FRONTEND_ORIGIN", "https://app.multica.test")

	userID := dbfx.User(t, "OAuth Fail User", fmt.Sprintf("oauth-fail-%d@example.com", time.Now().UnixNano()))
	stubGitHubOwnership(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "bad_verification_code"})
		default:
			t.Errorf("unexpected GitHub request path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})

	state, err := signGitHubUserIdentityState(userID, true)
	if err != nil {
		t.Fatalf("signGitHubUserIdentityState: %v", err)
	}
	req := httptest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("/api/github/setup?code=expired-code&state=%s", url.QueryEscape(state)),
		nil,
	)
	rec := httptest.NewRecorder()
	testHandler.GitHubSetupCallback(rec, req)

	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "GitHub link failed") {
		t.Fatalf("desktop failure callback = %d %q, want 400 GitHub link failed", rec.Code, rec.Body.String())
	}
	user, err := testHandler.Queries.GetUser(context.Background(), parseUUID(userID))
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if user.GithubUserID.Valid || user.GithubLogin.Valid {
		t.Fatalf("failed OAuth must not persist github identity: (%v, %v)", user.GithubUserID, user.GithubLogin)
	}
}
