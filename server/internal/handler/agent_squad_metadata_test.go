package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func metadataRequest(userID, method, path, id, key string, value any) *http.Request {
	var body any
	if method == http.MethodPut {
		body = map[string]any{"value": value}
	}
	return squadScopeReq(userID, method, path+"/"+id+"/metadata/"+key, body, map[string]string{"id": id, "key": key})
}

func serve(handle http.HandlerFunc, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handle(w, r)
	return w
}

func TestAgentAndSquadMetadataSetFilterDelete(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentA := createHandlerTestAgent(t, "Metadata agent A", nil)
	agentB := createHandlerTestAgent(t, "Metadata agent B", nil)
	squadA := createSquadAs(t, testUserID, "Metadata squad A", agentA).ID
	squadB := createSquadAs(t, testUserID, "Metadata squad B", agentA).ID

	for _, res := range []struct {
		path, match, other string
		set, remove, list  http.HandlerFunc
	}{
		{"/api/agents", agentA, agentB, testHandler.SetAgentMetadataKey, testHandler.DeleteAgentMetadataKey, testHandler.ListAgents},
		{"/api/squads", squadA, squadB, testHandler.SetSquadMetadataKey, testHandler.DeleteSquadMetadataKey, testHandler.ListSquads},
	} {
		t.Run(res.path, func(t *testing.T) {
			for _, set := range []struct {
				id, key string
				value   any
			}{{res.match, "team", "payments"}, {res.match, "tier", 1}, {res.other, "team", "platform"}} {
				if w := serve(res.set, metadataRequest(testUserID, http.MethodPut, res.path, set.id, set.key, set.value)); w.Code != http.StatusOK {
					t.Fatalf("set %s: %d %s", set.key, w.Code, w.Body.String())
				}
			}

			// Asserts on this test's own rows: other tests share the workspace.
			list := func(filter string) map[string]map[string]any {
				t.Helper()
				w := serve(res.list, squadScopeReq(testUserID, http.MethodGet, res.path+"?metadata="+url.QueryEscape(filter), nil, nil))
				if w.Code != http.StatusOK {
					t.Fatalf("list %s: %d %s", filter, w.Code, w.Body.String())
				}
				var rows []struct {
					ID       string         `json:"id"`
					Metadata map[string]any `json:"metadata"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
					t.Fatal(err)
				}
				got := map[string]map[string]any{}
				for _, row := range rows {
					got[row.ID] = row.Metadata
				}
				return got
			}
			got := list(`{"team":"payments","tier":1}`)
			if got[res.match]["team"] != "payments" {
				t.Fatalf("matching row missing or without metadata: %v", got[res.match])
			}
			if _, ok := got[res.other]; ok {
				t.Fatal("row with another value matched the filter")
			}
			if _, ok := list(`{"team":"payments","tier":"1"}`)[res.match]; ok {
				t.Fatal("the string \"1\" matched the number 1")
			}

			w := serve(res.remove, metadataRequest(testUserID, http.MethodDelete, res.path, res.match, "team", nil))
			if w.Code != http.StatusOK {
				t.Fatalf("delete: %d %s", w.Code, w.Body.String())
			}
			if left := decodeMetadata(t, w); len(left) != 1 || left["tier"] != float64(1) {
				t.Fatalf("metadata after delete = %v, want only tier", left)
			}
			if w := serve(res.set, metadataRequest(testUserID, http.MethodPut, res.path, res.match, "team", []any{1})); w.Code != http.StatusBadRequest {
				t.Errorf("nested value: status %d, want 400", w.Code)
			}
		})
	}
}

func TestAgentAndSquadMetadataAccess(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agent := createPrivateAgentOwnedBy(t, "Metadata private agent", testUserID)
	squad := createSquadAs(t, testUserID, "Metadata access squad", agent).ID
	outsider := createPlainMember(t, "agent-squad-metadata-member@multica.test")

	for name, c := range map[string]struct {
		handle http.HandlerFunc
		method string
		path   string
		id     string
		want   int
	}{
		"read private agent": {testHandler.ListAgentMetadata, http.MethodGet, "/api/agents", agent, http.StatusForbidden},
		"set on agent":       {testHandler.SetAgentMetadataKey, http.MethodPut, "/api/agents", agent, http.StatusForbidden},
		"delete on agent":    {testHandler.DeleteAgentMetadataKey, http.MethodDelete, "/api/agents", agent, http.StatusForbidden},
		"read squad":         {testHandler.ListSquadMetadata, http.MethodGet, "/api/squads", squad, http.StatusOK},
		"set on squad":       {testHandler.SetSquadMetadataKey, http.MethodPut, "/api/squads", squad, http.StatusForbidden},
		"delete on squad":    {testHandler.DeleteSquadMetadataKey, http.MethodDelete, "/api/squads", squad, http.StatusForbidden},
	} {
		if w := serve(c.handle, metadataRequest(outsider, c.method, c.path, c.id, "team", "x")); w.Code != c.want {
			t.Errorf("%s as a plain member: status %d, want %d (%s)", name, w.Code, c.want, w.Body.String())
		}
	}
}
