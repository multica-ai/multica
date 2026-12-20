package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestManagedAgentTokenPermissions_IncludesWorkflowsWhenGranted(t *testing.T) {
	granted := map[string]string{
		"contents":      "write",
		"pull_requests": "write",
		"metadata":      "read",
		"issues":        "write",
		"actions":       "write",
		"workflows":     "write",
		"checks":        "read",
		"statuses":      "read",
	}
	got := repositoryTokenPermissionsFor(managedAgentTokenOptionalPermissions, granted)
	if got["workflows"] != "write" {
		t.Fatalf("workflows permission = %q, want write (full map: %v)", got["workflows"], got)
	}
	if got["actions"] != "write" || got["issues"] != "write" || got["checks"] != "read" || got["statuses"] != "read" {
		t.Fatalf("unexpected permissions map: %v", got)
	}

	// Older installations without Workflows degrade smoothly without requesting it.
	delete(granted, "workflows")
	degraded := repositoryTokenPermissionsFor(managedAgentTokenOptionalPermissions, granted)
	if _, exists := degraded["workflows"]; exists {
		t.Fatalf("expected workflows to be omitted when installation has not granted it, got %v", degraded)
	}
}

func TestMissingPermissionsForMode(t *testing.T) {
	allBot := map[string]string{
		"contents":      "write",
		"pull_requests": "write",
		"workflows":     "write",
		"actions":       "write",
		"issues":        "write",
		"checks":        "read",
		"statuses":      "read",
	}
	if got := missingPermissionsForMode(AgentGitIdentityModeBot, allBot); len(got) != 0 {
		t.Fatalf("allBot missing = %v, want empty", got)
	}

	missingWorkflows := map[string]string{
		"contents":      "write",
		"pull_requests": "write",
		"actions":       "write",
		"issues":        "write",
		"checks":        "read",
		"statuses":      "read",
	}
	want := []string{"workflows"}
	if got := missingPermissionsForMode(AgentGitIdentityModeBot, missingWorkflows); !reflect.DeepEqual(got, want) {
		t.Fatalf("missingWorkflows = %v, want %v", got, want)
	}

	// Host compatibility mode does not nag about write-only Managed Bot permissions.
	readOnly := map[string]string{
		"pull_requests": "read",
		"checks":        "read",
		"statuses":      "read",
	}
	if got := missingPermissionsForMode(AgentGitIdentityModeHost, readOnly); len(got) != 0 {
		t.Fatalf("host mode readOnly missing = %v, want empty", got)
	}
}

func TestGitHubInstallOAuthState_RoundTripAndDisjoint(t *testing.T) {
	t.Setenv("GITHUB_WEBHOOK_SECRET", "test-webhook-secret")
	connID := fmt.Sprintf("desktop-%d-abcdef123456", time.Now().Unix())
	wsID := "11111111-1111-1111-1111-111111111111"

	state, err := signGitHubInstallOAuthState(wsID, 987654, connID)
	if err != nil {
		t.Fatalf("signGitHubInstallOAuthState: %v", err)
	}

	gotWS, gotInst, gotConn, ok := verifyGitHubInstallOAuthState(state)
	if !ok || gotWS != wsID || gotInst != 987654 || gotConn != connID {
		t.Fatalf("verifyGitHubInstallOAuthState = (%q, %d, %q, %v), want (%q, 987654, %q, true)", gotWS, gotInst, gotConn, ok, wsID, connID)
	}

	// Disjoint from workspace connect state and personal user identity state.
	if _, _, ok := verifyGitHubState(state); ok {
		t.Fatal("install-oauth state must not verify as regular workspace state")
	}
	if _, _, _, ok := verifyGitHubUserIdentityState(state); ok {
		t.Fatal("install-oauth state must not verify as user identity state")
	}

	// Tampering fails verification.
	if _, _, _, ok := verifyGitHubInstallOAuthState(state + "0"); ok {
		t.Fatal("tampered state must fail verification")
	}

	// Expired connection timestamp fails verification.
	oldConnID := fmt.Sprintf("%d-abcdef123456", time.Now().Add(-30*time.Minute).Unix())
	expired, err := signGitHubInstallOAuthState(wsID, 987654, oldConnID)
	if err != nil {
		t.Fatalf("sign expired state: %v", err)
	}
	if _, _, _, ok := verifyGitHubInstallOAuthState(expired); ok {
		t.Fatal("expired install-oauth state must fail verification")
	}
}

func TestSafeGitHubPermissionsURL(t *testing.T) {
	if got := safeGitHubPermissionsURL("https://github.com/organizations/acme/settings/installations/42", "Organization", "acme", 42); got != "https://github.com/organizations/acme/settings/installations/42" {
		t.Fatalf("got %q", got)
	}
	if got := safeGitHubPermissionsURL("https://evil.example/phish", "Organization", "acme", 42); got != "https://github.com/organizations/acme/settings/installations/42" {
		t.Fatalf("unsafe host was not rejected: got %q", got)
	}
	if got := safeGitHubPermissionsURL("", "User", "alice", 7); got != "https://github.com/settings/installations/7" {
		t.Fatalf("user fallback got %q", got)
	}
}

func TestFetchInstallationMeta_CacheAndInvalidation(t *testing.T) {
	clearInstallationMetaCacheForTest()
	t.Cleanup(clearInstallationMetaCacheForTest)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"html_url": "https://github.com/organizations/multica-ai/settings/installations/55",
			"permissions": map[string]string{
				"contents":      "write",
				"pull_requests": "write",
			},
		})
	}))
	t.Cleanup(srv.Close)

	prevBase := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	meta1, err := fetchInstallationMeta(context.Background(), "fake-jwt", 55)
	if err != nil {
		t.Fatalf("first fetchInstallationMeta: %v", err)
	}
	if meta1.Permissions["contents"] != "write" || meta1.HTMLURL == "" {
		t.Fatalf("unexpected meta1: %+v", meta1)
	}

	// Second call hits cache.
	if _, err := fetchInstallationMeta(context.Background(), "fake-jwt", 55); err != nil {
		t.Fatalf("cached fetchInstallationMeta: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 upstream call (cached), got %d", hits.Load())
	}

	// Webhook invalidation forces fresh read.
	invalidateInstallationMetaCache(55)
	if _, err := fetchInstallationMeta(context.Background(), "fake-jwt", 55); err != nil {
		t.Fatalf("post-invalidation fetchInstallationMeta: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 upstream calls after invalidation, got %d", hits.Load())
	}
}
