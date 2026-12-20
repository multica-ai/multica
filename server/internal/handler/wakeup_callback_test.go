package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/wakeupcallback"
)

func wakeupCallbackRequest(token, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, wakeupcallback.Path, bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set(wakeupcallback.TokenHeader, "Bearer "+token)
	}
	return req
}

// The create response is the only place the token appears; the public route
// takes it as a bearer credential, delivers once and refuses a replay.
func TestWakeupCallbackAPI(t *testing.T) {
	issue := dbfx.Issue(t, "wake callback api")
	agent := dbfx.Agent(t, "wake callback api", testRuntimeID)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM wakeup_callback WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	body := map[string]any{"agent_id": agent, "kind": "event", "instruction": "read the result", "expires_in_seconds": 3600, "on_timeout": "wake",
		"condition": map[string]any{"type": "callback", "label": "make test"}}
	rec := httptest.NewRecorder()
	testHandler.CreateIssueWakeup(rec, withURLParam(newRequest("POST", "/api/issues/"+issue+"/wakeups", body), "id", issue))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID            string          `json:"id"`
		Condition     json.RawMessage `json:"condition"`
		CallbackToken string          `json:"callback_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	token := created.CallbackToken
	if !wakeupcallback.WellFormed(token) || strings.Contains(string(created.Condition), token) {
		t.Fatalf("create response: %s", created.Condition)
	}
	// Listing never shows the token.
	list := httptest.NewRecorder()
	testHandler.ListIssueWakeups(list, withURLParam(newRequest("GET", "/", nil), "id", issue))
	if strings.Contains(list.Body.String(), token) || strings.Contains(list.Body.String(), "callback_token") {
		t.Fatal("the token leaked into the wakeup list")
	}

	for name, tc := range map[string]struct {
		token, body string
		want        int
	}{
		"no credential": {"", `{}`, http.StatusUnauthorized},
		"unknown token": {"mwc_" + strings.Repeat("A", 43), `{}`, http.StatusNotFound},
		"bad outcome":   {token, `{"status":"maybe"}`, http.StatusBadRequest},
	} {
		rec := httptest.NewRecorder()
		testHandler.DeliverWakeupCallback(rec, wakeupCallbackRequest(tc.token, tc.body))
		if rec.Code != tc.want {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	rec = httptest.NewRecorder()
	testHandler.DeliverWakeupCallback(rec, wakeupCallbackRequest(token, `{"status":"exited","exit_code":0,"summary":"exited with code 0"}`))
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), created.ID) {
		t.Fatalf("deliver %d: %s", rec.Code, rec.Body.String())
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1", created.ID); n != 1 {
		t.Fatalf("runs after the callback = %d", n)
	}
	rec = httptest.NewRecorder()
	testHandler.DeliverWakeupCallback(rec, wakeupCallbackRequest(token, `{}`))
	if rec.Code != http.StatusConflict {
		t.Fatalf("replay %d: %s", rec.Code, rec.Body.String())
	}
}
