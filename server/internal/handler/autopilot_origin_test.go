package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestGetIssue_AutopilotOrigin(t *testing.T) {
	agentID := dbfx.Agent(t, "Autopilot Origin Agent", handlerTestRuntimeID(t))
	marker := fmt.Sprintf("ap-origin-%d", time.Now().UnixNano())

	t.Run("populates autopilot_origin on webhook autopilot issue detail and omits on regular issue", func(t *testing.T) {
		apID := dbfx.Insert(t, "autopilot", testutil.Cols{
			"workspace_id":    testWorkspaceID,
			"title":           "PR risk patrol " + marker,
			"description":     "Check merge conflicts.",
			"assignee_type":   "agent",
			"assignee_id":     agentID,
			"status":          "active",
			"execution_mode":  "create_issue",
			"created_by_type": "member",
			"created_by_id":   testUserID,
		})
		issueID := dbfx.Issue(t, "Autopilot webhook issue "+marker, testutil.Cols{
			"description": "Check merge conflicts.",
			"origin_type": "autopilot",
			"origin_id":   apID,
		})
		triggeredAt := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
		dbfx.Insert(t, "autopilot_run", testutil.Cols{
			"autopilot_id":    apID,
			"source":          "webhook",
			"status":          "issue_created",
			"issue_id":        issueID,
			"triggered_at":    triggeredAt,
			"trigger_payload": `{"event":"github.pull_request.opened","eventPayload":{"number":42}}`,
		})

		req := withAutopilotOriginChiParam(newRequest("GET", "/api/issues/"+issueID, nil), "id", issueID)
		var resp IssueResponse
		testutil.Call(t, testHandler.GetIssue, req).Want(http.StatusOK).JSON(&resp)

		if resp.AutopilotOrigin == nil {
			t.Fatalf("expected autopilot_origin to be populated")
		}
		if resp.AutopilotOrigin.AutopilotID != apID {
			t.Fatalf("autopilot_id = %q, want %q", resp.AutopilotOrigin.AutopilotID, apID)
		}
		if resp.AutopilotOrigin.AutopilotTitle != "PR risk patrol "+marker {
			t.Fatalf("autopilot_title = %q, want %q", resp.AutopilotOrigin.AutopilotTitle, "PR risk patrol "+marker)
		}
		if resp.AutopilotOrigin.TriggerSource != "webhook" {
			t.Fatalf("trigger_source = %q, want webhook", resp.AutopilotOrigin.TriggerSource)
		}
		if resp.AutopilotOrigin.WebhookEvent != "github.pull_request.opened" {
			t.Fatalf("webhook_event = %q, want github.pull_request.opened", resp.AutopilotOrigin.WebhookEvent)
		}
		if resp.AutopilotOrigin.TriggeredAt == "" {
			t.Fatalf("expected triggered_at to be populated")
		}

		// Regular non-autopilot issue must omit autopilot_origin on the wire.
		regularID := dbfx.Issue(t, "Regular issue "+marker, nil)
		regularReq := withAutopilotOriginChiParam(newRequest("GET", "/api/issues/"+regularID, nil), "id", regularID)
		raw := testutil.Call(t, testHandler.GetIssue, regularReq).Want(http.StatusOK).Body
		var rawMap map[string]any
		if err := json.Unmarshal(raw.Bytes(), &rawMap); err != nil {
			t.Fatalf("unmarshal regular issue: %v", err)
		}
		if _, exists := rawMap["autopilot_origin"]; exists {
			t.Fatalf("regular issue must omit autopilot_origin, got %v", rawMap["autopilot_origin"])
		}
	})

	t.Run("redacts autopilot title and id when autopilot belongs to a hidden private project", func(t *testing.T) {
		f := newPrivateProjectFixture(t)
		apID := dbfx.Insert(t, "autopilot", testutil.Cols{
			"workspace_id":    testWorkspaceID,
			"title":           "Secret private automation " + marker,
			"description":     "Run private audit.",
			"assignee_type":   "agent",
			"assignee_id":     agentID,
			"project_id":      f.projectID,
			"status":          "active",
			"execution_mode":  "create_issue",
			"created_by_type": "member",
			"created_by_id":   testUserID,
		})
		// Public issue (not in the private project) originating from the now-private autopilot.
		issueID := dbfx.Issue(t, "Public issue from private autopilot "+marker, testutil.Cols{
			"description": "Run private audit.",
			"origin_type": "autopilot",
			"origin_id":   apID,
		})
		dbfx.Insert(t, "autopilot_run", testutil.Cols{
			"autopilot_id": apID,
			"source":       "schedule",
			"status":       "issue_created",
			"issue_id":     issueID,
			"triggered_at": time.Date(2026, 12, 9, 8, 30, 0, 0, time.UTC),
		})

		// Outsider cannot see the private project -> autopilot_origin still folds
		// the description, but autopilot_id and autopilot_title are redacted.
		outsiderReq := withAutopilotOriginChiParam(newRequestAs(f.outsider, "GET", "/api/issues/"+issueID, nil), "id", issueID)
		var outsiderResp IssueResponse
		testutil.Call(t, testHandler.GetIssue, outsiderReq).Want(http.StatusOK).JSON(&outsiderResp)

		if outsiderResp.AutopilotOrigin == nil {
			t.Fatalf("expected autopilot_origin to still be set for folding")
		}
		if outsiderResp.AutopilotOrigin.AutopilotID != "" || outsiderResp.AutopilotOrigin.AutopilotTitle != "" {
			t.Fatalf("hidden autopilot metadata leaked to outsider: %+v", outsiderResp.AutopilotOrigin)
		}
		if outsiderResp.AutopilotOrigin.TriggerSource != "schedule" {
			t.Fatalf("trigger_source = %q, want schedule", outsiderResp.AutopilotOrigin.TriggerSource)
		}

		// Insider can see the private project -> receives full autopilot link & title.
		insiderReq := withAutopilotOriginChiParam(newRequestAs(f.insider, "GET", "/api/issues/"+issueID, nil), "id", issueID)
		var insiderResp IssueResponse
		testutil.Call(t, testHandler.GetIssue, insiderReq).Want(http.StatusOK).JSON(&insiderResp)

		if insiderResp.AutopilotOrigin == nil || insiderResp.AutopilotOrigin.AutopilotID != apID || insiderResp.AutopilotOrigin.AutopilotTitle != "Secret private automation "+marker {
			t.Fatalf("insider should see autopilot origin, got %+v", insiderResp.AutopilotOrigin)
		}
	})
}

func withAutopilotOriginChiParam(r *http.Request, key, value string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(key, value)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}
