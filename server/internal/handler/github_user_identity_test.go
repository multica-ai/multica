package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != "/users/multica-app[bot]" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 49699333, "login": "multica-app[bot]"})
	}))
	defer srv.Close()

	prevBase := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	t.Setenv("GITHUB_APP_SLUG", "multica-app")
	t.Setenv("GITHUB_APP_ID", "29110")
	t.Setenv("GITHUB_APP_BOT_USER_ID", "")

	login, email := githubBotIdentity(context.Background())
	if login != "multica-app[bot]" || email != "49699333+multica-app[bot]@users.noreply.github.com" {
		t.Fatalf("githubBotIdentity() = (%q, %q), want bot user id 49699333", login, email)
	}
	// Second call hits in-process cache.
	_, _ = githubBotIdentity(context.Background())
	if hits != 1 {
		t.Fatalf("expected cached bot user id lookup (1 hit), got %d", hits)
	}

	// 2. Explicit GITHUB_APP_BOT_USER_ID override takes precedence.
	t.Setenv("GITHUB_APP_BOT_USER_ID", "77777")
	login, email = githubBotIdentity(context.Background())
	if login != "multica-app[bot]" || email != "77777+multica-app[bot]@users.noreply.github.com" {
		t.Fatalf("env override githubBotIdentity() = (%q, %q)", login, email)
	}

	// 3. Unresolved bot user falls back to github@multica.ai (never GITHUB_APP_ID).
	t.Setenv("GITHUB_APP_BOT_USER_ID", "")
	t.Setenv("GITHUB_APP_SLUG", "unknown-bot")
	login, email = githubBotIdentity(context.Background())
	if login != "unknown-bot[bot]" || email != "github@multica.ai" {
		t.Fatalf("fallback githubBotIdentity() = (%q, %q)", login, email)
	}
}

func TestCreateRepositoriesInstallationToken_MultiRepo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

	tok, err := createRepositoriesInstallationToken(context.Background(), "jwt", 101, "multica-ai", []string{"multica", "multica-cloud"})
	if err != nil || tok != "ghs_multi_repo_token" {
		t.Fatalf("createRepositoriesInstallationToken = (%q, %v)", tok, err)
	}
}
