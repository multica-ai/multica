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

	"github.com/multica-ai/multica/server/internal/testutil"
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

func createTestWorkspaceForBindExisting(t *testing.T) string {
	t.Helper()
	slug := fmt.Sprintf("bind-existing-%d", time.Now().UnixNano())
	req := newRequest(http.MethodPost, "/api/workspaces", CreateWorkspaceRequest{
		Name: "Bind Existing Test",
		Slug: slug,
	})
	w := testutil.Call(t, testHandler.CreateWorkspace, req).Want(http.StatusCreated)
	var resp struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil || resp.ID == "" {
		t.Fatalf("CreateWorkspace response decode failed: err=%v id=%q", err, resp.ID)
	}
	t.Cleanup(func() {
		dbfx.Exec(t, testutil.DeleteWorkspaceByID, resp.ID)
	})
	return resp.ID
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
