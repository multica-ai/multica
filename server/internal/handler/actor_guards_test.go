package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequireHumanActor_RejectsTaskTokenAndMCP(t *testing.T) {
	for _, tc := range []struct {
		name        string
		actorSource string
		wantStatus  int
	}{
		{name: "human credential", actorSource: "", wantStatus: http.StatusOK},
		{name: "task token", actorSource: "task_token", wantStatus: http.StatusForbidden},
		{name: "external mcp", actorSource: "mcp", wantStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			h := RequireHumanActor(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			}))
			req := httptest.NewRequest(http.MethodPost, "/api/tokens", nil)
			if tc.actorSource != "" {
				req.Header.Set("X-Actor-Source", tc.actorSource)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if wantCalled := tc.wantStatus == http.StatusOK; called != wantCalled {
				t.Fatalf("called = %v, want %v", called, wantCalled)
			}
		})
	}
}
