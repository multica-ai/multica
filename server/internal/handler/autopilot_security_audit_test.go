package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/securityaudit"
)

type automationAuditRow struct {
	ActorType string
	ActorID   string
	Details   map[string]any
	RawJSON   string
}

// automationAuditRows returns the audit rows for one action and target, oldest first.
// Fixture ids are fresh per test, so the shared database needs no cleanup.
func automationAuditRows(t *testing.T, action, targetID string) []automationAuditRow {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `
		SELECT actor_type, COALESCE(actor_id::text, ''), details::text
		FROM security_audit_event
		WHERE action = $1 AND target_id = $2
		ORDER BY occurred_at, id`, action, targetID)
	if err != nil {
		t.Fatalf("query audit rows: %v", err)
	}
	defer rows.Close()
	var out []automationAuditRow
	for rows.Next() {
		var r automationAuditRow
		if err := rows.Scan(&r.ActorType, &r.ActorID, &r.RawJSON); err != nil {
			t.Fatalf("scan audit row: %v", err)
		}
		if err := json.Unmarshal([]byte(r.RawJSON), &r.Details); err != nil {
			t.Fatalf("decode details: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("audit rows: %v", err)
	}
	return out
}

func requireOneAutomationAuditRow(t *testing.T, action, targetID string) automationAuditRow {
	t.Helper()
	rows := automationAuditRows(t, action, targetID)
	if len(rows) != 1 {
		t.Fatalf("%s rows for %s = %d, want 1", action, targetID, len(rows))
	}
	return rows[0]
}

// asAutomationAuditMember attaches the server-side principal the auth middleware
// would record for the test user's session.
func asAutomationAuditMember(req *http.Request) *http.Request {
	return req.WithContext(securityAuditCtx(req.Context(), middleware.CredentialSessionCookie, testUserID))
}

func TestAutopilotSecurityAudit_Lifecycle(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "ap-audit-agent", nil)

	// Create.
	w := httptest.NewRecorder()
	req := asAutomationAuditMember(newRequest("POST", "/api/autopilots?workspace_id="+testWorkspaceID, map[string]any{
		"title":          "ap-audit",
		"assignee_id":    agentID,
		"execution_mode": "create_issue",
	}))
	testHandler.CreateAutopilot(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateAutopilot: %d %s", w.Code, w.Body.String())
	}
	var ap AutopilotResponse
	if err := json.NewDecoder(w.Body).Decode(&ap); err != nil {
		t.Fatalf("decode autopilot: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		testPool.Exec(ctx, `DELETE FROM autopilot_trigger WHERE autopilot_id = $1`, ap.ID)
		testPool.Exec(ctx, `DELETE FROM autopilot WHERE id = $1`, ap.ID)
	})

	created := requireOneAutomationAuditRow(t, securityaudit.ActionAutopilotCreated, ap.ID)
	if created.ActorType != securityaudit.ActorMember || created.ActorID != testUserID {
		t.Fatalf("created actor = %s/%s, want member/%s", created.ActorType, created.ActorID, testUserID)
	}
	if created.Details["autopilot_id"] != ap.ID || created.Details["assignee_id"] != agentID ||
		created.Details["acting_user_id"] != testUserID || created.Details["title"] != "ap-audit" {
		t.Fatalf("created details = %s", created.RawJSON)
	}

	update := func(body map[string]any) {
		t.Helper()
		w := httptest.NewRecorder()
		req := withURLParam(asAutomationAuditMember(newRequest("PATCH", "/api/autopilots/"+ap.ID, body)), "id", ap.ID)
		testHandler.UpdateAutopilot(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("UpdateAutopilot: %d %s", w.Code, w.Body.String())
		}
	}

	// A real change records the changed field names.
	update(map[string]any{"title": "ap-audit-renamed", "status": "paused"})
	updated := requireOneAutomationAuditRow(t, securityaudit.ActionAutopilotUpdated, ap.ID)
	fields, _ := updated.Details["changed_fields"].([]any)
	if len(fields) != 2 || fields[0] != "title" || fields[1] != "status" {
		t.Fatalf("changed_fields = %v, want [title status]", updated.Details["changed_fields"])
	}

	// A save that changes nothing records nothing.
	update(map[string]any{"title": "ap-audit-renamed"})
	if n := len(automationAuditRows(t, securityaudit.ActionAutopilotUpdated, ap.ID)); n != 1 {
		t.Fatalf("no-op update wrote an audit row: %d rows", n)
	}

	// Webhook trigger: created, token rotated, signing secret set.
	w = httptest.NewRecorder()
	req = withURLParam(asAutomationAuditMember(newRequest("POST", "/api/autopilots/"+ap.ID+"/triggers", map[string]any{"kind": "webhook"})), "id", ap.ID)
	testHandler.CreateAutopilotTrigger(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateAutopilotTrigger: %d %s", w.Code, w.Body.String())
	}
	var trigger AutopilotTriggerResponse
	if err := json.NewDecoder(w.Body).Decode(&trigger); err != nil {
		t.Fatalf("decode trigger: %v", err)
	}
	firstToken := ""
	if trigger.WebhookToken != nil {
		firstToken = *trigger.WebhookToken
	}
	if firstToken == "" {
		t.Fatal("webhook trigger returned no token")
	}
	triggerCreated := requireOneAutomationAuditRow(t, securityaudit.ActionWebhookTriggerCreated, trigger.ID)
	if triggerCreated.Details["autopilot_id"] != ap.ID || triggerCreated.Details["kind"] != "webhook" ||
		triggerCreated.Details["trigger_id"] != trigger.ID {
		t.Fatalf("trigger created details = %s", triggerCreated.RawJSON)
	}

	w = httptest.NewRecorder()
	req = withURLParams(asAutomationAuditMember(newRequest("POST", "/api/autopilots/"+ap.ID+"/triggers/"+trigger.ID+"/rotate-webhook-token", nil)),
		"id", ap.ID, "triggerId", trigger.ID)
	testHandler.RotateAutopilotTriggerWebhookToken(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("RotateAutopilotTriggerWebhookToken: %d %s", w.Code, w.Body.String())
	}
	var rotated AutopilotTriggerResponse
	if err := json.NewDecoder(w.Body).Decode(&rotated); err != nil {
		t.Fatalf("decode rotated trigger: %v", err)
	}
	tokenRotated := requireOneAutomationAuditRow(t, securityaudit.ActionWebhookTriggerTokenRotated, trigger.ID)
	for _, token := range []string{firstToken, automationAuditDeref(rotated.WebhookToken)} {
		if token != "" && strings.Contains(tokenRotated.RawJSON, token) {
			t.Fatalf("token rotation details leak a webhook token: %s", tokenRotated.RawJSON)
		}
	}

	w = httptest.NewRecorder()
	req = withURLParams(asAutomationAuditMember(newRequest("PUT", "/api/autopilots/"+ap.ID+"/triggers/"+trigger.ID+"/signing-secret",
		map[string]any{"signing_secret": testSigningSecret})), "id", ap.ID, "triggerId", trigger.ID)
	testHandler.SetAutopilotTriggerSigningSecret(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("SetAutopilotTriggerSigningSecret: %d %s", w.Code, w.Body.String())
	}
	secretRotated := requireOneAutomationAuditRow(t, securityaudit.ActionWebhookTriggerSecretRotated, trigger.ID)
	if secretRotated.Details["has_signing_secret"] != true || secretRotated.Details["had_signing_secret"] != false {
		t.Fatalf("secret rotation details = %s", secretRotated.RawJSON)
	}
	hint := signingSecretHint(testSigningSecret)
	for _, secret := range []string{testSigningSecret, hint, automationAuditDeref(rotated.WebhookToken)} {
		if secret != "" && strings.Contains(secretRotated.RawJSON, secret) {
			t.Fatalf("secret rotation details leak a secret value %q: %s", secret, secretRotated.RawJSON)
		}
	}

	// Delete.
	w = httptest.NewRecorder()
	req = withURLParam(asAutomationAuditMember(newRequest("DELETE", "/api/autopilots/"+ap.ID, nil)), "id", ap.ID)
	testHandler.DeleteAutopilot(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DeleteAutopilot: %d %s", w.Code, w.Body.String())
	}
	deleted := requireOneAutomationAuditRow(t, securityaudit.ActionAutopilotDeleted, ap.ID)
	if deleted.ActorType != securityaudit.ActorMember || deleted.ActorID != testUserID {
		t.Fatalf("deleted actor = %s/%s", deleted.ActorType, deleted.ActorID)
	}
}

func automationAuditDeref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
