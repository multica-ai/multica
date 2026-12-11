package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAgentSuppliedCommentCLIHasNoLegacyWriteFallback(t *testing.T) {
	const issueID = "11111111-1111-4111-8111-111111111111"
	const requestID = "22222222-2222-4222-8222-222222222222"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/api/issues/"+issueID+"/comments/agent-supplied" {
			t.Errorf("unexpected legacy-server request: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Idempotency-Key") != requestID {
			t.Error("missing request receipt key")
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	setCLITestServerEnv(t, server.URL)

	cmd := issueCommentAddAgentSuppliedCmd
	cmd.SetContext(t.Context())
	t.Cleanup(func() {
		cmd.SetContext(nil)
		for _, name := range []string{"request-id", "content"} {
			flag := cmd.Flags().Lookup(name)
			_ = flag.Value.Set(flag.DefValue)
			flag.Changed = false
		}
	})
	_ = cmd.Flags().Set("request-id", requestID)
	_ = cmd.Flags().Set("content", "approved")
	err := cmd.RunE(cmd, []string{issueID})
	if err == nil || !strings.Contains(err.Error(), "operation unavailable") {
		t.Fatalf("old-server result: %v", err)
	}
	if n := requests.Load(); n != 1 {
		t.Fatalf("requests: got %d, want one dedicated route and no fallback", n)
	}
}
