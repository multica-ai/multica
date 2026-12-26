package publicmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/middleware"
)

func TestMCPResources_TemplatesListAndRead(t *testing.T) {
	backend := chi.NewRouter()
	backend.Get("/api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "ws-1", "name": "Acme", "slug": "acme"},
			{"id": "ws-2", "name": "Other", "slug": "other"},
		})
	})
	backend.Get("/api/issues", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issues": []map[string]any{
				{"id": "iss-1", "identifier": "ACM-12", "title": "Fix OAuth discovery", "status": "in_progress"},
			},
			"total": 1,
		})
	})
	backend.Get("/api/issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		if chi.URLParam(r, "id") == "ACM-404" {
			http.Error(w, `{"error":"issue not found"}`, http.StatusNotFound)
			return
		}
		issue := map[string]any{
			"id":          "iss-1",
			"identifier":  "ACM-12",
			"title":       "Fix OAuth discovery",
			"status":      "in_progress",
			"priority":    "high",
			"description": "Implement RFC 9728 metadata.",
		}
		if r.URL.Query().Get("include") == "pinned_comments" {
			issue["pinned_comments"] = []map[string]any{
				{"id": "c-pin", "content": "Decision: use Option A"},
			}
		}
		_ = json.NewEncoder(w).Encode(issue)
	})
	backend.Get("/api/issues/{id}/comments", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "c-1", "content": "Working on PR 1"},
		})
	})
	backend.Get("/api/docs", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"docs": []map[string]any{
				{"id": "doc-1", "title": "Architecture Spec", "visibility": "workspace"},
			},
		})
	})
	backend.Get("/api/docs/{id}", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":         "doc-1",
			"title":      "Architecture Spec",
			"visibility": "workspace",
			"content":    "## Overview\nHourglass architecture.",
		})
	})
	backend.Get("/api/projects", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"projects": []map[string]any{
				{"id": "proj-1", "title": "MCP Platform", "status": "in_progress"},
			},
		})
	})
	backend.Get("/api/projects/{id}", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "proj-1",
			"title":       "MCP Platform",
			"status":      "in_progress",
			"description": "External MCP integration milestone.",
		})
	})
	backend.Get("/api/projects/{id}/resources", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"resources": []any{}})
	})

	svc := New(Config{Backend: backend, AppURL: "https://multica.ai"})
	pat := middleware.PATAuth{
		UserID:      "user-1",
		TokenPrefix: "moa_test1234",
		Scopes:      []string{"mcp:read"},
		WorkspaceID: "ws-1",
		AuthType:    "oauth",
		ClientName:  "Cursor",
	}

	call := func(method string, params any) map[string]any {
		t.Helper()
		payload := map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  method,
			"params":  params,
		}
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/w/acme/mcp", bytes.NewReader(raw))
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("slug", "acme")
		req = req.WithContext(middleware.WithPersonalAccessToken(req.Context(), pat))
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, body = %s", method, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: decode: %v", method, err)
		}
		return out
	}

	t.Run("initialize advertises resources capability", func(t *testing.T) {
		resp := call("initialize", map[string]any{"protocolVersion": "2025-03-26"})
		res := resp["result"].(map[string]any)
		caps := res["capabilities"].(map[string]any)
		if _, ok := caps["resources"]; !ok {
			t.Fatalf("expected resources capability, got %v", caps)
		}
	})

	t.Run("resources/templates/list returns 3 URI templates", func(t *testing.T) {
		resp := call("resources/templates/list", map[string]any{})
		res := resp["result"].(map[string]any)
		templates := res["resourceTemplates"].([]any)
		if len(templates) != 3 {
			t.Fatalf("got %d templates, want 3", len(templates))
		}
	})

	t.Run("resources/list returns issues, docs, and projects", func(t *testing.T) {
		resp := call("resources/list", map[string]any{})
		res := resp["result"].(map[string]any)
		items := res["resources"].([]any)
		if len(items) != 3 {
			t.Fatalf("got %d resources, want 3: %v", len(items), items)
		}
		uris := make([]string, 0, len(items))
		for _, item := range items {
			uris = append(uris, item.(map[string]any)["uri"].(string))
		}
		joined := strings.Join(uris, ",")
		for _, want := range []string{
			"multica://w/acme/issues/ACM-12",
			"multica://w/acme/docs/doc-1",
			"multica://w/acme/projects/proj-1",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing expected resource URI %q in %v", want, uris)
			}
		}
	})

	t.Run("resources/read renders issue, doc, and project markdown", func(t *testing.T) {
		for _, tc := range []struct {
			uri  string
			want string
		}{
			{"multica://w/acme/issues/ACM-12", "Fix OAuth discovery"},
			{"multica://w/acme/issues/ACM-12", "## Pinned Comments\n\n- Decision: use Option A"},
			{"multica://w/acme/docs/doc-1", "Hourglass architecture."},
			{"multica://w/acme/projects/proj-1", "MCP Platform"},
		} {
			resp := call("resources/read", map[string]any{"uri": tc.uri})
			if resp["error"] != nil {
				t.Fatalf("%s returned error: %v", tc.uri, resp["error"])
			}
			contents := resp["result"].(map[string]any)["contents"].([]any)
			entry := contents[0].(map[string]any)
			if entry["mimeType"] != "text/markdown" {
				t.Errorf("%s mimeType = %v, want text/markdown", tc.uri, entry["mimeType"])
			}
			text := entry["text"].(string)
			if !strings.Contains(text, tc.want) {
				t.Errorf("%s markdown missing %q: %s", tc.uri, tc.want, text)
			}
		}
	})

	t.Run("resources/read blocks cross-workspace access and invalid URIs", func(t *testing.T) {
		cross := call("resources/read", map[string]any{"uri": "multica://w/other/issues/OTH-1"})
		if cross["error"] == nil {
			t.Fatalf("expected error for cross-workspace URI, got %v", cross)
		}

		bad := call("resources/read", map[string]any{"uri": "https://evil.example/secret"})
		if bad["error"] == nil {
			t.Fatalf("expected error for invalid URI, got %v", bad)
		}

		missing := call("resources/read", map[string]any{"uri": "multica://w/acme/issues/ACM-404"})
		if missing["error"] == nil {
			t.Fatalf("expected error for missing issue, got %v", missing)
		}
	})
}
