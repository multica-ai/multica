package publicmcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestListMembersDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		want        int
	}{
		{"all", "", 2},
		{"name", " ALICE ", 1},
		{"email", "BOB@EXAMPLE.TEST", 1},
		{"no match", "missing", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []recordedCall
			fallback := newFakeBackend(t, &calls)
			memberCalls := 0
			svc := New(Config{Backend: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/workspaces/ws-1/members" {
					fallback.ServeHTTP(w, r)
					return
				}
				memberCalls++
				if r.Header.Get("X-Client-Capabilities") != protocol.AppCapabilityWorkspaceGuestsV1 {
					t.Error("member discovery did not declare guest support")
				}
				if r.Method != http.MethodGet || r.Header.Get("X-Workspace-ID") != "ws-1" || r.Header.Get("X-User-ID") != "user-1" {
					t.Errorf("unexpected member request: %s %s", r.Method, r.Header)
				}
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": "member-row-1", "user_id": "user-alice", "name": "Alice", "email": "alice@example.test", "role": "member", "project_ids": []string{"private-project"}},
					{"id": "member-row-2", "user_id": "user-bob", "name": "Bob", "email": "bob@example.test", "role": "owner"},
				})
			})})
			pat := middleware.PATAuth{UserID: "user-1", WorkspaceID: "ws-1", Scopes: []string{auth.PATScopeMCPRead}}
			rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": "list_members", "arguments": map[string]any{"query": tc.query}},
			})
			payload, isErr := decodeToolPayload(t, rec)
			if isErr {
				t.Fatalf("list_members failed: %v", payload)
			}
			members := payload["members"].([]any)
			if len(members) != tc.want || memberCalls != 1 {
				t.Fatalf("members=%v calls=%d", members, memberCalls)
			}
			for _, raw := range members {
				m := raw.(map[string]any)
				if len(m) != 4 || !strings.HasPrefix(stringVal(m["user_id"]), "user-") {
					t.Fatalf("unexpected member fields: %v", m)
				}
			}
		})
	}
}

func TestListMembersFailuresAndWorkspaceBinding(t *testing.T) {
	for _, tc := range []struct {
		name, workspace   string
		status, wantCalls int
	}{
		{"forbidden", "", http.StatusForbidden, 1},
		{"server error", "", http.StatusInternalServerError, 1},
		{"different workspace", "beta", http.StatusOK, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []recordedCall
			fallback := newFakeBackend(t, &calls)
			memberCalls := 0
			svc := New(Config{Backend: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/members") {
					memberCalls++
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"error":"member list unavailable"}`))
					return
				}
				fallback.ServeHTTP(w, r)
			})})
			pat := middleware.PATAuth{UserID: "user-1", WorkspaceID: "ws-1", Scopes: []string{auth.PATScopeMCPRead}}
			rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": "list_members", "arguments": map[string]any{"workspace": tc.workspace}},
			})
			payload, failed := decodeToolPayload(t, rec)
			if !failed || memberCalls != tc.wantCalls {
				t.Fatalf("payload=%v failed=%v calls=%d", payload, failed, memberCalls)
			}
		})
	}
}
