package publicmcp

import (
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
)

func TestIssueDependencySchemas(t *testing.T) {
	for tool, fields := range map[string][]string{
		toolCreateIssue: {"stage", "blocked_by"},
		toolUpdateIssue: {"stage", "blocked_by", "remove_blocked_by"},
	} {
		schema := toolIndex[tool].definition["inputSchema"].(map[string]any)
		props := schema["properties"].(map[string]any)
		for _, field := range fields {
			if _, ok := props[field]; !ok {
				t.Errorf("%s should expose %s", tool, field)
			}
			if slices.Contains(schema["required"].([]string), field) {
				t.Errorf("%s: %s must be optional", tool, field)
			}
		}
	}
}

func TestIssueDependenciesReachTheAPI(t *testing.T) {
	const blocker = "0198c1de-0000-7000-8000-000000000001"
	blockers := []any{blocker}

	for _, tc := range []struct {
		name string
		tool string
		args map[string]any
		want map[string]any
	}{
		{"create with blockers", toolCreateIssue,
			map[string]any{"title": "Ship", "blocked_by": blockers},
			map[string]any{"title": "Ship", "blocked_by": blockers}},
		{"create with a stage", toolCreateIssue,
			map[string]any{"title": "Ship", "stage": 2},
			map[string]any{"title": "Ship", "stage": float64(2)}},
		{"create ignores null", toolCreateIssue,
			map[string]any{"title": "Ship", "stage": nil, "blocked_by": nil},
			map[string]any{"title": "Ship"}},
		// The API refuses these; dropping them would start the issue too early.
		{"create forwards malformed values", toolCreateIssue,
			map[string]any{"title": "Ship", "stage": "2", "blocked_by": blocker},
			map[string]any{"title": "Ship", "stage": "2", "blocked_by": blocker}},
		{"update adds and removes blockers", toolUpdateIssue,
			map[string]any{"issue": "ACM-42", "blocked_by": blockers, "remove_blocked_by": blockers},
			map[string]any{"blocked_by": blockers, "remove_blocked_by": blockers}},
		{"update sets the stage", toolUpdateIssue,
			map[string]any{"issue": "ACM-42", "stage": 3},
			map[string]any{"stage": float64(3)}},
		{"update clears the stage", toolUpdateIssue,
			map[string]any{"issue": "ACM-42", "stage": nil},
			map[string]any{"stage": nil}},
		{"update ignores null blockers", toolUpdateIssue,
			map[string]any{"issue": "ACM-42", "title": "Ship", "blocked_by": nil, "remove_blocked_by": nil},
			map[string]any{"title": "Ship"}},
		{"update forwards malformed blockers", toolUpdateIssue,
			map[string]any{"issue": "ACM-42", "blocked_by": blocker},
			map[string]any{"blocked_by": blocker}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []recordedCall
			svc := New(Config{Backend: newFakeBackend(t, &calls)})
			pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}}
			rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": tc.tool, "arguments": tc.args},
			})
			if payload, isErr := decodeToolPayload(t, rec); isErr {
				t.Fatalf("%s failed: %v", tc.tool, payload)
			}
			var writes []recordedCall
			for _, call := range calls {
				if call.Method == http.MethodPost || call.Method == http.MethodPut {
					writes = append(writes, call)
				}
			}
			if len(writes) != 1 || !reflect.DeepEqual(writes[0].Body, tc.want) {
				t.Fatalf("writes = %+v, want one with body %v", writes, tc.want)
			}
		})
	}
}
