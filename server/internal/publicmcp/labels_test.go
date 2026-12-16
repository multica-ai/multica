package publicmcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
)

func TestIssueLabelTools(t *testing.T) {
	const labelID = "11111111-2222-4333-8444-555555555555"
	const list = "GET /api/labels?resource_type=issue"
	const issue = "/api/issues/ACM-42/labels"
	label := map[string]any{"id": labelID, "name": "Blocked", "color": "#336699"}
	catalog := []map[string]any{label}
	var calls []recordedCall
	fallback := newFakeBackend(t, &calls)
	var routes []string
	var unavailable, attached bool
	svc := New(Config{Backend: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/workspaces" {
			fallback.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("X-Workspace-ID") != "ws-1" || r.Header.Get("X-User-ID") != "user-1" || r.Header.Get("X-Actor-Source") != "mcp" {
			t.Error("workspace or actor missing from label request")
		}
		route := r.Method + " " + r.URL.RequestURI()
		routes = append(routes, route)
		w.Header().Set("Content-Type", "application/json")
		var body map[string]any
		if r.Method == http.MethodPost {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
		}
		switch route {
		case list:
			if unavailable {
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "catalog temporarily unavailable"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"labels": catalog, "total": len(catalog)})
		case "GET " + issue:
			_ = json.NewEncoder(w).Encode(map[string]any{"labels": catalog, "issue_revision": 5})
		case "POST /api/labels":
			switch {
			case body["name"] == strings.Repeat("x", 33):
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "name must be 32 characters or fewer"})
				return
			case body["color"] == "blue":
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "color must be a 6-digit hex value like #3b82f6"})
				return
			}
			if !reflect.DeepEqual(body, map[string]any{"resource_type": "issue", "name": "Blocked", "color": "#336699"}) {
				t.Fatalf("unexpected create body: %v", body)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(label)
		case "POST " + issue:
			if len(body) != 1 || body["label_id"] != labelID {
				t.Fatalf("unexpected attach body: %v", body)
			}
			if attached {
				_ = json.NewEncoder(w).Encode(map[string]any{"labels": catalog})
				return
			}
			attached = true
			_ = json.NewEncoder(w).Encode(map[string]any{"labels": catalog, "issue_revision": 6})
		case "DELETE " + issue + "/" + labelID:
			if !attached {
				_ = json.NewEncoder(w).Encode(map[string]any{"labels": []any{}})
				return
			}
			attached = false
			_ = json.NewEncoder(w).Encode(map[string]any{"labels": []any{}, "issue_revision": 7})
		case "POST /api/issues/ACM-99/labels":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case "DELETE /api/issues/ACM-99/labels/" + labelID:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "issue not found"})
		default:
			t.Fatalf("unexpected label operation: %s", route)
		}
	})})
	pat := middleware.PATAuth{UserID: "user-1", WorkspaceID: "ws-1", Scopes: []string{auth.PATScopeMCPRead}}
	call := func(tool string, args map[string]any, wantError string, wantRoutes ...string) map[string]any {
		t.Helper()
		routes = nil
		rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": args},
		})
		result, failed := decodeToolPayload(t, rec)
		if !reflect.DeepEqual(routes, wantRoutes) {
			t.Fatalf("%s routes = %v, want %v", tool, routes, wantRoutes)
		}
		if failed != (wantError != "") || (failed && !strings.Contains(stringVal(result["error"]), wantError)) {
			t.Fatalf("%s result = %v, want error %q", tool, result, wantError)
		}
		if !failed && result["workspace"] != "acme" {
			t.Fatalf("%s workspace = %v", tool, result["workspace"])
		}
		return result
	}

	workspace := call("list_labels", map[string]any{}, "", list)
	if intVal(workspace["total"]) != 1 || !reflect.DeepEqual(workspace["labels"], []any{label}) {
		t.Fatalf("workspace labels = %v", workspace)
	}
	onIssue := call("list_labels", map[string]any{"issue": "ACM-42"}, "", "GET "+issue)
	if intVal(onIssue["issue_revision"]) != 5 || !reflect.DeepEqual(onIssue["labels"], []any{label}) {
		t.Fatalf("issue labels = %v", onIssue)
	}
	call("list_labels", map[string]any{"issue": " "}, "issue")
	pat.Scopes = append(pat.Scopes, auth.PATScopeMCPWrite)
	call("create_label", map[string]any{"workspace": "beta", "name": "Blocked", "color": "#336699"}, "locked to workspace")
	created := call("create_label", map[string]any{"name": "Blocked", "color": "#336699", "resource_type": "agent"}, "", "POST /api/labels")
	if !reflect.DeepEqual(created["label"], label) {
		t.Fatalf("created label = %v", created)
	}
	for _, ref := range []string{" blocked ", labelID} {
		var lookup []string
		if ref != labelID {
			lookup = []string{list}
		}
		args := map[string]any{"issue": "ACM-42", "label": ref}
		attached := call("attach_label", args, "", append(lookup, "POST "+issue)...)
		if attached["label_id"] != labelID || intVal(attached["issue_revision"]) != 6 || !reflect.DeepEqual(attached["labels"], []any{label}) {
			t.Fatalf("attach result = %v", attached)
		}
		detached := call("detach_label", args, "", append(lookup, "DELETE "+issue+"/"+labelID)...)
		if detached["label_id"] != labelID || intVal(detached["issue_revision"]) != 7 || !reflect.DeepEqual(detached["labels"], []any{}) {
			t.Fatalf("detach result = %v", detached)
		}
	}
	hexName := strings.Repeat("a", 32)
	label["name"] = hexName
	byName := map[string]any{"issue": "ACM-42", "label": hexName}
	for _, tc := range []struct {
		tool, route string
		want        []any
	}{
		{"attach_label", "POST " + issue, []any{label}},
		{"detach_label", "DELETE " + issue + "/" + labelID, []any{}},
	} {
		call(tc.tool, byName, "", list, tc.route)
		retry := call(tc.tool, byName, "", list, tc.route)
		if _, present := retry["issue_revision"]; present || retry["label_id"] != labelID || !reflect.DeepEqual(retry["labels"], tc.want) {
			t.Fatalf("unexpected %s retry receipt: %v", tc.tool, retry)
		}
	}
	label["name"] = "Blocked"
	call("create_label", map[string]any{"name": strings.Repeat("x", 33), "color": "#336699"}, "name must be 32 characters or fewer", "POST /api/labels")
	call("create_label", map[string]any{"name": "Blocked", "color": "blue"}, "color must be a 6-digit hex value", "POST /api/labels")
	unavailable = true
	call("attach_label", byName, "catalog temporarily unavailable", list)
	unavailable = false
	label["name"] = strings.Repeat("界", 12)
	call("attach_label", map[string]any{"issue": "ACM-42", "label": label["name"]}, "", list, "POST "+issue)
	label["name"] = "Blocked"
	label["id"] = "{" + labelID + "}"
	call("detach_label", map[string]any{"issue": "ACM-42", "label": "Blocked"}, "invalid issue label ID", list)
	label["id"] = labelID

	other := map[string]any{"issue": "ACM-99", "label": labelID}
	partial := call("attach_label", other, "", "POST /api/issues/ACM-99/labels")
	if _, present := partial["labels"]; present {
		t.Fatal("absent label list must not be reported as empty")
	}
	call("detach_label", other, "issue not found", "DELETE /api/issues/ACM-99/labels/"+labelID)
	call("create_label", map[string]any{"name": "Missing color"}, "color")
	call("attach_label", map[string]any{"issue": "ACM-42"}, "label")
	call("detach_label", map[string]any{"issue": "../labels", "label": labelID}, "issue")
	call("detach_label", map[string]any{"issue": "ACM-42", "label": "no match"}, "not found", list)
	catalog = append(catalog, map[string]any{"id": "22222222-2222-4333-8444-555555555555", "name": "BLOCKED"})
	call("attach_label", map[string]any{"issue": "ACM-42", "label": "blocked"}, "ambiguous", list)
	for _, name := range []string{"delete_label", "rename_label", "update_label"} {
		call(name, map[string]any{"label": labelID}, "unknown tool")
	}
}

func TestIssueLabelResultBudget(t *testing.T) {
	const issue = "/api/issues/ACM-42/labels"
	catalog := make([]map[string]any, 250)
	for i := range catalog {
		catalog[i] = map[string]any{
			"id":   fmt.Sprintf("11111111-2222-4333-8444-%012d", i),
			"name": fmt.Sprintf("Label %d", i), "color": "#336699",
			"description": strings.Repeat("x", 256),
		}
	}
	last := catalog[len(catalog)-1]
	var calls []recordedCall
	fallback := newFakeBackend(t, &calls)
	var writes int
	svc := New(Config{Backend: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/workspaces" {
			fallback.ServeHTTP(w, r)
			return
		}
		result := map[string]any{"labels": catalog}
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /api/labels?resource_type=issue":
			result["total"] = len(catalog)
		case "GET " + issue:
			result["issue_revision"] = 42
		case "POST " + issue, "DELETE " + issue + "/" + last["id"].(string):
			writes++
			result["issue_revision"] = 42 + writes
		default:
			t.Fatalf("unexpected route %s %s", r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})})
	pat := middleware.PATAuth{UserID: "user-1", WorkspaceID: "ws-1", Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}}
	call := func(tool string, args map[string]any) map[string]any {
		t.Helper()
		rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": args},
		})
		// Decode the inner tool text too. A cut-off result still has valid outer JSON.
		result, failed := decodeToolPayload(t, rec)
		if failed || result["workspace"] != "acme" {
			t.Fatalf("%s failed: %v", tool, result["error"])
		}
		return result
	}
	for _, args := range []map[string]any{{}, {"issue": "ACM-42", "limit": 250}} {
		for offset := 0; offset < len(catalog); {
			args["offset"] = offset
			page := call("list_labels", args)
			labels := page["labels"].([]any)
			if intVal(page["total"]) != len(catalog) || len(labels) != min(100, len(catalog)-offset) {
				t.Fatalf("offset %d: total=%v count=%d", offset, page["total"], len(labels))
			}
			if args["issue"] != nil && intVal(page["issue_revision"]) != 42 {
				t.Fatal("missing issue revision")
			}
			for _, item := range labels {
				label := item.(map[string]any)
				want := catalog[offset]
				if len(label) != 3 || label["id"] != want["id"] || label["name"] != want["name"] || label["color"] != want["color"] {
					t.Fatalf("label %d: %v", offset, label)
				}
				offset++
			}
			next, more := page["next_offset"]
			if more != (offset < len(catalog)) || page["truncated"] != more || (more && intVal(next) != offset) {
				t.Fatalf("after %d labels: next_offset=%v truncated=%v", offset, next, page["truncated"])
			}
		}
	}
	if page := call("list_labels", map[string]any{"offset": 248, "limit": 1}); len(page["labels"].([]any)) != 1 || intVal(page["next_offset"]) != 249 {
		t.Fatal("expected a single record with another page")
	}
	if page := call("list_labels", map[string]any{"offset": 999}); len(page["labels"].([]any)) != 0 || page["next_offset"] != nil {
		t.Fatal("expected an empty page beyond the catalog")
	}
	checkReceipt := func(tool string) {
		t.Helper()
		before := writes
		receipt := call(tool, map[string]any{"issue": "ACM-42", "label": last["name"]})
		_, hasLabels := receipt["labels"]
		if writes != before+1 || hasLabels || receipt["label_id"] != last["id"] || intVal(receipt["issue_revision"]) != 42+writes ||
			receipt["truncated"] != true || !strings.Contains(stringVal(receipt["hint"]), "list_labels") {
			t.Fatalf("unexpected %s receipt after %d writes", tool, writes)
		}
	}
	checkReceipt("attach_label")
	checkReceipt("detach_label")

	// Force byte-based paging independently of the count cap, including JSON escapes.
	catalog = []map[string]any{catalog[0], last}
	catalog[0]["name"] = strings.Repeat("\n", 15000)
	last["name"] = "a" + strings.Repeat("\t", 15000) + "b"
	if page := call("list_labels", map[string]any{}); intVal(page["next_offset"]) != 1 || len(page["labels"].([]any)) != 1 {
		t.Fatal("expected a single complete record under the byte limit")
	}
	checkReceipt("attach_label")
}
