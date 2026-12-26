package publicmcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestListMembersFilteringPaginationAndLogging(t *testing.T) {
	cases := []struct {
		name          string
		args          map[string]any
		wantCount     int
		wantTotal     int
		wantTruncated bool
		wantSummary   string
	}{
		{
			name:          "all members",
			args:          map[string]any{},
			wantCount:     3,
			wantTotal:     3,
			wantTruncated: false,
			wantSummary:   "3 members",
		},
		{
			name:          "filter by name case-insensitive",
			args:          map[string]any{"query": " ALICE "},
			wantCount:     1,
			wantTotal:     1,
			wantTruncated: false,
			wantSummary:   "1 member",
		},
		{
			name:          "filter by email case-insensitive without logging email",
			args:          map[string]any{"query": "BOB@EXAMPLE.TEST"},
			wantCount:     1,
			wantTotal:     1,
			wantTruncated: false,
			wantSummary:   "1 member",
		},
		{
			name:          "no match returns empty list and still includes current_user_id",
			args:          map[string]any{"query": "nobody"},
			wantCount:     0,
			wantTotal:     0,
			wantTruncated: false,
			wantSummary:   "0 members",
		},
		{
			name:          "limit truncates and reports total",
			args:          map[string]any{"limit": 2},
			wantCount:     2,
			wantTotal:     3,
			wantTruncated: true,
			wantSummary:   "2 of 3 members",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls []recordedCall
			var logged []db.InsertMCPCallLogParams
			fallback := newFakeBackend(t, &calls)
			memberCalls := 0
			svc := New(Config{
				Backend: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/api/workspaces/ws-1/members" {
						fallback.ServeHTTP(w, r)
						return
					}
					memberCalls++
					if got := r.Header.Get("X-Client-Capabilities"); got != protocol.AppCapabilityWorkspaceGuestsV1 {
						t.Errorf("X-Client-Capabilities = %q, want %q", got, protocol.AppCapabilityWorkspaceGuestsV1)
					}
					if r.Method != http.MethodGet || r.Header.Get("X-Workspace-ID") != "ws-1" || r.Header.Get("X-User-ID") != "user-1" {
						t.Errorf("unexpected member request: %s headers=%v", r.Method, r.Header)
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode([]map[string]any{
						{"id": "row-1", "user_id": "user-1", "name": "Alice Smith", "email": "alice@example.test", "role": "owner", "project_ids": []string{"priv-1"}, "avatar_url": "https://cdn.example/a.png"},
						{"id": "row-2", "user_id": "user-2", "name": "Bob Jones", "email": "bob@example.test", "role": "member"},
						{"id": "row-3", "user_id": "user-3", "name": "Carol Guest", "email": "carol@example.test", "role": "guest", "project_ids": []string{"shared-1"}},
					})
				}),
				OnCallLogged: func(entry db.InsertMCPCallLogParams) {
					logged = append(logged, entry)
				},
			})

			pat := middleware.PATAuth{UserID: "user-1", WorkspaceID: "ws-1", Scopes: []string{auth.PATScopeMCPRead}}
			rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "tools/call",
				"params":  map[string]any{"name": toolListMembers, "arguments": tc.args},
			})
			payload, isErr := decodeToolPayload(t, rec)
			if isErr {
				t.Fatalf("list_members failed: %v", payload)
			}
			if memberCalls != 1 {
				t.Fatalf("memberCalls = %d, want 1", memberCalls)
			}
			if payload["workspace"] != "acme" {
				t.Fatalf("workspace = %v, want acme", payload["workspace"])
			}
			if payload["current_user_id"] != "user-1" {
				t.Fatalf("current_user_id = %v, want user-1", payload["current_user_id"])
			}
			if intVal(payload["total"]) != tc.wantTotal {
				t.Fatalf("total = %v, want %d", payload["total"], tc.wantTotal)
			}
			if gotTrunc, _ := payload["truncated"].(bool); gotTrunc != tc.wantTruncated {
				t.Fatalf("truncated = %v, want %v", payload["truncated"], tc.wantTruncated)
			}
			members := payload["members"].([]any)
			if len(members) != tc.wantCount {
				t.Fatalf("len(members) = %d, want %d (%v)", len(members), tc.wantCount, members)
			}
			for _, raw := range members {
				m := raw.(map[string]any)
				if len(m) != 4 {
					t.Fatalf("expected exactly 4 projected fields, got %v", m)
				}
				if _, ok := m["id"]; ok {
					t.Fatalf("membership row id leaked: %v", m)
				}
				if _, ok := m["project_ids"]; ok {
					t.Fatalf("project_ids leaked: %v", m)
				}
				if !strings.HasPrefix(stringVal(m["user_id"]), "user-") {
					t.Fatalf("unexpected user_id: %v", m["user_id"])
				}
			}
			if len(logged) != 1 {
				t.Fatalf("logged len = %d, want 1", len(logged))
			}
			if logged[0].Summary != tc.wantSummary {
				t.Fatalf("log Summary = %q, want %q", logged[0].Summary, tc.wantSummary)
			}
			if strings.Contains(strings.ToLower(logged[0].Summary), "example.test") {
				t.Fatalf("log Summary leaked email query: %q", logged[0].Summary)
			}
		})
	}
}

func TestListMembersErrorsAndWorkspaceBinding(t *testing.T) {
	cases := []struct {
		name      string
		workspace string
		status    int
		wantCalls int
	}{
		{"backend forbidden", "", http.StatusForbidden, 1},
		{"backend internal error", "", http.StatusInternalServerError, 1},
		{"cross workspace blocked before backend", "beta", http.StatusOK, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls []recordedCall
			fallback := newFakeBackend(t, &calls)
			memberCalls := 0
			svc := New(Config{Backend: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/members") {
					memberCalls++
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"error":"members unavailable"}`))
					return
				}
				fallback.ServeHTTP(w, r)
			})})
			pat := middleware.PATAuth{UserID: "user-1", WorkspaceID: "ws-1", Scopes: []string{auth.PATScopeMCPRead}}
			rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "tools/call",
				"params":  map[string]any{"name": toolListMembers, "arguments": map[string]any{"workspace": tc.workspace}},
			})
			payload, isErr := decodeToolPayload(t, rec)
			if !isErr || memberCalls != tc.wantCalls {
				t.Fatalf("isErr=%v memberCalls=%d (want %d) payload=%v", isErr, memberCalls, tc.wantCalls, payload)
			}
		})
	}
}

func TestUpdateIssueSingleSidedUnassign(t *testing.T) {
	cases := []struct {
		name     string
		args     map[string]any
		wantType any
		wantID   any
	}{
		{
			name:     "empty assignee_id also clears assignee_type",
			args:     map[string]any{"issue": "ACM-42", "assignee_id": ""},
			wantType: nil,
			wantID:   nil,
		},
		{
			name:     "empty assignee_type also clears assignee_id",
			args:     map[string]any{"issue": "ACM-42", "assignee_type": ""},
			wantType: nil,
			wantID:   nil,
		},
		{
			name:     "contradictory non-empty type and empty id stays untouched for backend validation",
			args:     map[string]any{"issue": "ACM-42", "assignee_type": "member", "assignee_id": ""},
			wantType: "member",
			wantID:   nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls []recordedCall
			svc := New(Config{Backend: newFakeBackend(t, &calls)})
			pat := middleware.PATAuth{
				UserID:      "user-1",
				WorkspaceID: "ws-1",
				Scopes:      []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite},
			}
			rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "tools/call",
				"params":  map[string]any{"name": toolUpdateIssue, "arguments": tc.args},
			})
			payload, isErr := decodeToolPayload(t, rec)
			if isErr {
				t.Fatalf("update_issue failed: %v", payload)
			}

			var putBody map[string]any
			for _, c := range calls {
				if c.Method == http.MethodPut && c.Path == "/api/issues/ACM-42" {
					putBody = c.Body
				}
			}
			if putBody == nil {
				t.Fatal("expected PUT /api/issues/ACM-42 call")
			}
			gotType, hasType := putBody["assignee_type"]
			gotID, hasID := putBody["assignee_id"]
			if !hasType || !hasID {
				t.Fatalf("expected both assignee_type and assignee_id in payload, got %v", putBody)
			}
			if gotType != tc.wantType || gotID != tc.wantID {
				t.Fatalf("assignee pair = (%v, %v), want (%v, %v)", gotType, gotID, tc.wantType, tc.wantID)
			}
		})
	}
}

func TestListMembersByteBudgetTruncation(t *testing.T) {
	longCJK := strings.Repeat("张", 170)
	rawMembers := make([]map[string]any, 101)
	for i := range rawMembers {
		rawMembers[i] = map[string]any{
			"id":      "row-" + strings.Repeat("0", 3) + string(rune('a'+(i%26))),
			"user_id": "11111111-1111-1111-1111-111111111" + string(rune('0'+(i/100))) + string(rune('0'+((i/10)%10))) + string(rune('0'+(i%10))),
			"name":    longCJK,
			"email":   "long-member-email-address-" + string(rune('0'+(i/100))) + string(rune('0'+((i/10)%10))) + string(rune('0'+(i%10))) + "@example.test",
			"role":    "member",
		}
	}

	var calls []recordedCall
	var logged []db.InsertMCPCallLogParams
	fallback := newFakeBackend(t, &calls)
	svc := New(Config{
		Backend: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/workspaces/ws-1/members" {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(rawMembers)
				return
			}
			fallback.ServeHTTP(w, r)
		}),
		OnCallLogged: func(entry db.InsertMCPCallLogParams) {
			logged = append(logged, entry)
		},
	})

	pat := middleware.PATAuth{UserID: "user-1", WorkspaceID: "ws-1", Scopes: []string{auth.PATScopeMCPRead}}
	rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": toolListMembers, "arguments": map[string]any{"limit": 100}},
	})
	payload, isErr := decodeToolPayload(t, rec)
	if isErr {
		t.Fatalf("list_members failed: %v", payload)
	}

	// Verify raw tool text stays strictly within maxToolResultBytes and is valid JSON.
	var rpc struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil {
		t.Fatalf("unmarshal rpc: %v", err)
	}
	rawText := rpc.Result.Content[0].Text
	if len(rawText) > maxToolResultBytes {
		t.Fatalf("encoded payload length = %d, exceeds maxToolResultBytes (%d)", len(rawText), maxToolResultBytes)
	}

	if got := intVal(payload["total"]); got != 101 {
		t.Fatalf("total = %d, want 101", got)
	}
	if got, _ := payload["truncated"].(bool); !got {
		t.Fatalf("truncated = %v, want true", payload["truncated"])
	}
	members := payload["members"].([]any)
	if len(members) == 0 || len(members) >= 100 {
		t.Fatalf("expected byte-budget truncation below limit=100, got len(members)=%d", len(members))
	}
	for _, raw := range members {
		m := raw.(map[string]any)
		if len(m) != 4 {
			t.Fatalf("expected 4 complete fields, got %v", m)
		}
	}
	if len(logged) != 1 || !strings.HasSuffix(logged[0].Summary, " of 101 members") {
		t.Fatalf("unexpected audit log summary: %+v", logged)
	}
}
