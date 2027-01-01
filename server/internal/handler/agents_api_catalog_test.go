package handler

import (
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

func agentsAPICatalogTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(remotemcp.DevOriginsEnv, server.URL)
	t.Setenv(remotemcp.DevCAEnv, ca)
	return server
}

func TestAgentsAPICatalogForbiddenUsesProviderName(t *testing.T) {
	server := agentsAPICatalogTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/cloud/environments" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
		http.Error(w, "private upstream details", http.StatusForbidden)
	})

	ctx := context.Background()
	_, err := fetchManagedCloudCatalog(ctx, "agents_api", server.URL+"/api/v1/cloud", "test-token", "environments")
	if want := "ContextDB Agents API catalog returned HTTP 403"; err == nil || err.Error() != want {
		t.Fatalf("expected %q, got %v", want, err)
	}
	rec := httptest.NewRecorder()
	writeManagedCloudError(rec, http.StatusBadGateway, err)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "agents_api_forbidden") {
		t.Fatalf("unexpected Multica response: HTTP %d %s", rec.Code, rec.Body.String())
	}
}

func TestAgentsAPICatalogUsesNextPage(t *testing.T) {
	count := 0
	server := agentsAPICatalogTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		count++
		q := r.URL.Query()
		if r.URL.Path != "/v1/agents-api/agents" || q.Get("page_size") != "100" || q.Has("after_id") || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("incorrect catalog request")
		}
		switch count {
		case 1:
			if q.Has("page_num") {
				t.Error("unexpected initial cursor")
			}
			io.WriteString(w, `{"data":[{"id":"agent_a","name":"one"},{"id":"agent_old","archived_at":"2026-01-01"}],"page_num":1,"total_pages":2}`)
		case 2:
			if q.Get("page_num") != "2" {
				t.Error("incorrect Agents API cursor")
			}
			io.WriteString(w, `{"data":[{"id":"agent_a","name":"duplicate"},{"id":"agent_b","name":"  two  "}],"page_num":2,"total_pages":2}`)
		default:
			t.Error("unexpected extra catalog page")
			w.WriteHeader(400)
		}
	})
	items, err := fetchManagedCloudCatalog(context.Background(), agentsAPIProviderID, server.URL+"/v1/agents-api", "fixture-token", "agents")
	if err != nil || count != 2 || len(items) != 2 || items[0].ID != "agent_a" || items[1] != (managedCloudCatalogItem{ID: "agent_b", Name: "two"}) {
		t.Fatalf("unexpected Agents API catalog: %v, %v", items, err)
	}
}

func TestManagedCatalogRejectsMissingProviderCursor(t *testing.T) {
	for _, tc := range []struct{ id, body string }{
		{agentsAPIProviderID, `{"data":[{"id":"env_a"}],"has_more":true,"last_id":"env_a"}`},
		{qoderProviderID, `{"data":[{"id":"env_a"}],"has_more":true,"next_page":"env_a"}`},
	} {
		t.Run(tc.id, func(t *testing.T) {
			calls := 0
			serve := func(w http.ResponseWriter, r *http.Request) { calls++; io.WriteString(w, tc.body) }
			var server *httptest.Server
			if tc.id == agentsAPIProviderID {
				server = agentsAPICatalogTestServer(t, serve)
			} else {
				server = httptest.NewServer(http.HandlerFunc(serve))
				t.Cleanup(server.Close)
			}
			if _, err := fetchManagedCloudCatalog(context.Background(), tc.id, server.URL, "fixture-token", "environments"); err == nil || calls != 1 {
				t.Fatal("accepted cursor from other protocol")
			}
		})
	}
}
