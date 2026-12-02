package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/collab"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
)

func TestCollabCallbacksStayOffThePublicListener(t *testing.T) {
	t.Setenv("COLLAB_INTERNAL_URL", "http://127.0.0.1:1")
	t.Setenv("COLLAB_SECRET", "s3cret")
	router, h := NewRouterWithOptions(nil, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{})
	if h.Collab == nil {
		t.Fatal("collab must be configured")
	}

	call := func(handler http.Handler, method, path string, secret string) int {
		req := httptest.NewRequest(method, path, nil)
		if secret != "" {
			req.Header.Set(collab.SecretHeader, secret)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/internal/collab/docs/0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"},
		{http.MethodPost, "/internal/collab/issues/0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b/store"},
	} {
		if code := call(router, c.method, c.path, "s3cret"); code != http.StatusForbidden {
			t.Fatalf("public %s %s = %d, want 403 even with the secret", c.method, c.path, code)
		}
	}

	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/docs"},
		{http.MethodGet, "/api/docs/search"},
		{http.MethodGet, "/api/docs/0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"},
		{http.MethodPost, "/api/docs/0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b/collab-ticket"},
		{http.MethodPost, "/api/doc-folders"},
	} {
		if code := call(router, c.method, c.path, ""); code != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", c.method, c.path, code)
		}
	}
	callbacks := newCollabCallbackServer(h, "")
	if callbacks == nil || callbacks.Addr != defaultCollabCallbackAddr {
		t.Fatalf("callback server = %+v", callbacks)
	}
	if code := call(callbacks.Handler, http.MethodGet, "/internal/collab/docs/0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", "s3cret"); code != http.StatusNotFound {
		t.Fatalf("retired callback = %d, want 404", code)
	}
	if code := call(callbacks.Handler, http.MethodGet, "/internal/collab/issues/0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("callback without the secret = %d, want 401", code)
	}
	if code := call(callbacks.Handler, http.MethodGet, "/api/me", "s3cret"); code != http.StatusNotFound {
		t.Fatalf("callback listener must serve only the callbacks, got %d", code)
	}
}

func TestCollabCallbackAddr(t *testing.T) {
	for raw, want := range map[string]string{
		"":               defaultCollabCallbackAddr,
		"9001":           ":9001",
		" :9001 ":        ":9001",
		"127.0.0.1:9001": "127.0.0.1:9001",
	} {
		if got := collabCallbackAddr(raw); got != want {
			t.Fatalf("collabCallbackAddr(%q) = %q, want %q", raw, got, want)
		}
	}
}
