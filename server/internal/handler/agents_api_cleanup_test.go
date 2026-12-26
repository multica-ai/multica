package handler

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

func TestAgentsAPICleanupUsesOriginalConnectionAndPreservesConcurrentEdits(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID)
	})
	var concurrentEdit func()
	var doneCancels atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer old-secret" {
			t.Error("cleanup used the current connection credential")
		}
		if r.URL.Path == "/api/v1/cloud/sessions/sess_blocked/cancel" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/api/v1/cloud/sessions/sess_done/cancel" {
			doneCancels.Add(1)
			if concurrentEdit != nil {
				concurrentEdit()
			}
			w.WriteHeader(http.StatusConflict)
			return
		}
		if r.URL.Path == "/api/v1/cloud/sessions/sess_done" {
			_, _ = w.Write([]byte(`{"status":"terminated"}`))
			return
		}
		t.Errorf("unexpected cleanup request %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(remotemcp.DevOriginsEnv, server.URL)
	t.Setenv(remotemcp.DevCAEnv, ca)
	cfg := managedCloudSettings{
		Name: "Current", BaseURL: "https://current.example.test/api/v1/cloud", Token: "new-secret",
		AgentsAPICleanup: []agentsAPICleanupSession{
			{BaseURL: server.URL + "/api/v1/cloud", Token: "old-secret", SessionID: "sess_blocked"},
			{BaseURL: server.URL + "/api/v1/cloud", Token: "old-secret", SessionID: "sess_done"},
		},
	}
	storeConfig := func(config managedCloudSettings) error {
		raw, err := json.Marshal(config)
		if err != nil {
			return err
		}
		sealed, err := testHandler.sealVCSSecret(string(raw))
		if err != nil {
			return err
		}
		_, err = testPool.Exec(ctx, `INSERT INTO cloud_agent_connection(workspace_id,provider,owner_id,token_id,config_encrypted) VALUES($1,'agents_api',$2,$2,$3) ON CONFLICT(workspace_id,provider) DO UPDATE SET config_encrypted=excluded.config_encrypted`, testWorkspaceID, testUserID, sealed)
		return err
	}
	if err := storeConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if err := testHandler.cleanupPendingAgentsAPIConnection(ctx, testWorkspaceID); err == nil {
		t.Fatal("expected the unavailable session to remain pending")
	}
	current, _, _, _, err := testHandler.readManagedCloudSettings(ctx, "agents_api", testWorkspaceID)
	if err != nil || len(current.AgentsAPICleanup) != 2 || current.AgentsAPICleanup[0].SessionID != "sess_done" {
		t.Fatal("failed cleanup did not rotate")
	}
	if err := testHandler.cleanupPendingAgentsAPIConnection(ctx, testWorkspaceID); err == nil {
		t.Fatal("the other session is still pending")
	}
	current, _, _, _, err = testHandler.readManagedCloudSettings(ctx, "agents_api", testWorkspaceID)
	if err != nil || len(current.AgentsAPICleanup) != 1 || current.AgentsAPICleanup[0].SessionID != "sess_blocked" ||
		current.BaseURL != cfg.BaseURL || current.Token != cfg.Token {
		t.Fatal("cleanup changed the current connection or lost pending work")
	}
	cfg.AgentsAPICleanup = cfg.AgentsAPICleanup[1:]
	if err := storeConfig(cfg); err != nil {
		t.Fatal(err)
	}
	concurrentEdit = func() {
		changed := cfg
		changed.Name = "Concurrent change"
		changed.AgentsAPICleanup = append(append([]agentsAPICleanupSession{}, cfg.AgentsAPICleanup...), agentsAPICleanupSession{
			BaseURL: server.URL + "/api/v1/cloud", Token: "old-secret", SessionID: "sess_later",
		})
		if err := storeConfig(changed); err != nil {
			t.Error(err)
		}
	}
	if err := testHandler.cleanupPendingAgentsAPIConnection(ctx, testWorkspaceID); err == nil {
		t.Fatal("expected the changed snapshot to be retained")
	}
	current, _, _, _, err = testHandler.readManagedCloudSettings(ctx, "agents_api", testWorkspaceID)
	if err != nil || current.Name != "Concurrent change" || len(current.AgentsAPICleanup) != 2 {
		t.Fatal("cleanup overwrote a concurrent edit")
	}

	// Cleanup inherited from a connection edit must respect the new session lease.
	concurrentEdit = nil
	cfg.BaseURL = server.URL + "/api/v1/cloud"
	cfg.AgentsAPICleanup = []agentsAPICleanupSession{
		{BaseURL: cfg.BaseURL, Token: "old-secret", SessionID: "sess_done"},
		{BaseURL: cfg.BaseURL, Token: "old-secret", SessionID: "sess_blocked"},
	}
	if err := storeConfig(cfg); err != nil {
		t.Fatal(err)
	}
	var rev int64
	if err := testPool.QueryRow(ctx, `SELECT revision FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID).Scan(&rev); err != nil {
		t.Fatal(err)
	}
	release, err := testHandler.acquireManagedCloudStep(ctx, "agents_api", testWorkspaceID, rev)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	before := doneCancels.Load()
	if err := testHandler.cleanupPendingAgentsAPIConnection(ctx, testWorkspaceID); err == nil || doneCancels.Load() != before {
		t.Fatal("background cleanup bypassed the active recovery lease")
	}
	if err := testHandler.reclaimAgentsAPISessionCleanup(ctx, testWorkspaceID, rev, "sess_done"); err != nil {
		t.Fatal(err)
	}
	release()
	if err := testHandler.cleanupPendingAgentsAPIConnection(ctx, testWorkspaceID); err == nil {
		t.Fatal("unrelated failed cleanup should remain pending")
	}
	current, _, _, _, err = testHandler.readManagedCloudSettings(ctx, "agents_api", testWorkspaceID)
	if err != nil || len(current.AgentsAPICleanup) != 1 || current.AgentsAPICleanup[0].SessionID != "sess_blocked" || doneCancels.Load() != before || current.Token != cfg.Token {
		t.Fatal("resumed session was cancelled or unrelated cleanup/credentials were lost")
	}
}
