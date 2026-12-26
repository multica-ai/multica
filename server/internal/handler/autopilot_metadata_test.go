package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func writeAutopilotMetadata(t *testing.T, userID, method, id, key string, value any) *httptest.ResponseRecorder {
	t.Helper()
	var body any
	if method == http.MethodPut {
		body = map[string]any{"value": value}
	}
	req := withURLParams(newRequestAs(userID, method, "/api/autopilots/"+id+"/metadata/"+key, body), "id", id, "key", key)
	w := httptest.NewRecorder()
	if method == http.MethodPut {
		testHandler.SetAutopilotMetadataKey(w, req)
	} else {
		testHandler.DeleteAutopilotMetadataKey(w, req)
	}
	return w
}

func decodeMetadata(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out struct {
		Metadata map[string]any `json:"metadata"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode metadata: %v (%s)", err, w.Body.String())
	}
	return out.Metadata
}

func TestAutopilotMetadataSetFilterDelete(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	payments := createAutopilotAs(t, "", "Metadata payments")
	platform := createAutopilotAs(t, "", "Metadata platform")

	for _, set := range []struct {
		id, key string
		value   any
	}{{payments, "team", "payments"}, {payments, "tier", 1}, {platform, "team", "platform"}} {
		if w := writeAutopilotMetadata(t, testUserID, http.MethodPut, set.id, set.key, set.value); w.Code != http.StatusOK {
			t.Fatalf("set %s: %d %s", set.key, w.Code, w.Body.String())
		}
	}

	// Asserts on this test's own rows: other tests share the workspace.
	list := func(filter string) map[string]map[string]any {
		t.Helper()
		req := withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/api/autopilots?metadata="+url.QueryEscape(filter), nil))
		w := httptest.NewRecorder()
		testHandler.ListAutopilots(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("list %s: %d %s", filter, w.Code, w.Body.String())
		}
		var out struct {
			Autopilots []AutopilotResponse `json:"autopilots"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		got := map[string]map[string]any{}
		for _, a := range out.Autopilots {
			got[a.ID] = a.Metadata
		}
		return got
	}
	got := list(`{"team":"payments","tier":1}`)
	if got[payments]["team"] != "payments" {
		t.Fatalf("payments autopilot missing or without metadata: %v", got[payments])
	}
	if _, ok := got[platform]; ok {
		t.Fatal("platform autopilot matched a payments filter")
	}
	if _, ok := list(`{"team":"payments","tier":2}`)[payments]; ok {
		t.Fatal("filter keys must be combined with AND")
	}

	w := writeAutopilotMetadata(t, testUserID, http.MethodDelete, payments, "team", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if left := decodeMetadata(t, w); len(left) != 1 || left["tier"] != float64(1) {
		t.Fatalf("metadata after delete = %v, want only tier", left)
	}
}

func TestAutopilotMetadataRejectsInvalidWrites(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	id := createAutopilotAs(t, "", "Metadata limits")

	for name, c := range map[string]struct {
		key   string
		value any
	}{
		"key format": {"1team", "x"},
		"null":       {"team", nil},
		"nested":     {"team", map[string]any{"a": 1}},
		"size limit": {"team", strings.Repeat("x", 1<<20)},
	} {
		if name == "size limit" {
			// Incompressible, so TOAST compression cannot fit it under the cap.
			var b strings.Builder
			for i := 0; b.Len() < 40_000; i++ {
				fmt.Fprintf(&b, "%x", i*2654435761)
			}
			c.value = b.String()
		}
		if w := writeAutopilotMetadata(t, testUserID, http.MethodPut, id, c.key, c.value); w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (%s)", name, w.Code, w.Body.String())
		}
	}

	for i := range maxIssueMetadataKeys {
		if w := writeAutopilotMetadata(t, testUserID, http.MethodPut, id, fmt.Sprintf("k%d", i), i); w.Code != http.StatusOK {
			t.Fatalf("set k%d: %d %s", i, w.Code, w.Body.String())
		}
	}
	if w := writeAutopilotMetadata(t, testUserID, http.MethodPut, id, "one_more", 1); w.Code != http.StatusBadRequest {
		t.Errorf("key over the cap: status %d, want 400", w.Code)
	}
	if w := writeAutopilotMetadata(t, testUserID, http.MethodPut, id, "k0", "changed"); w.Code != http.StatusOK {
		t.Errorf("overwriting at the cap: status %d, want 200", w.Code)
	}
}

func TestAutopilotMetadataWriteNeedsAutopilotWriteAccess(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	id := createAutopilotAs(t, "", "Metadata access")
	outsider := createPlainMember(t, "autopilot-metadata-member@multica.test")

	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		if w := writeAutopilotMetadata(t, outsider, method, id, "team", "payments"); w.Code != http.StatusForbidden {
			t.Errorf("%s as a plain member: status %d, want 403 (%s)", method, w.Code, w.Body.String())
		}
	}
}
