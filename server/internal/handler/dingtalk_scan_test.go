package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDingTalkScanDisabledByDefault(t *testing.T) {
	h := &Handler{}
	for _, handler := range []http.HandlerFunc{h.BeginDingTalkScan, h.PollDingTalkScan, h.CancelDingTalkScan} {
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest(http.MethodPost, "/", nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("disabled scan status %d", w.Code)
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body["code"] != "dingtalk_scan_not_configured" {
			t.Fatalf("disabled scan response: %v", body)
		}
	}
}

func TestDingTalkScanAuthorizesSameOwnerAndAdminBoundary(t *testing.T) {
	wireDingTalkInstallService(t)
	agentID, ownerID, memberID := privateAgentTestFixture(t)
	for _, tc := range dingTalkAgentPermissionCases(t, "dingtalk-scan", ownerID, memberID) {
		t.Run(tc.name, func(t *testing.T) {
			targetOwnerID := ownerID
			if tc.ownsAgent && tc.userID != "" {
				targetOwnerID = tc.userID
			}
			setDingTalkAgentPermissionFixture(t, agentID, "private", targetOwnerID)
			req := newRequestAs(tc.userID, http.MethodPost, "/api/workspaces/"+testWorkspaceID+"/dingtalk/install/begin?agent_id="+agentID, nil)
			req = withURLParams(req, "id", testWorkspaceID)
			w := httptest.NewRecorder()
			_, ok := testHandler.authorizeDingTalkInstallTarget(w, req, true)
			if tc.denyStatus == 0 {
				if !ok {
					t.Fatalf("authorized actor rejected: %d", w.Code)
				}
			} else if ok || w.Code != tc.denyStatus {
				t.Fatalf("authorization: allowed=%v HTTP=%d, want=%d", ok, w.Code, tc.denyStatus)
			}
		})
	}
}
