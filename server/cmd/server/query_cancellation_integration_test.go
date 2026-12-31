package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/realtime"
)

// A client that abandons a read while its query waits must be recorded as 499
// by the HTTP metrics, whichever handler or middleware issued the query. The
// pool is the production one (newDBPool, with the querycancel tracer) and its
// only connection is held, so the first query of GET /api/workspaces/{id}
// blocks until the client goes away.
func TestClientCanceledReadRecordedAs499(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://multica:multica@localhost:5432/multica?sslmode=disable"
	}
	t.Setenv("DATABASE_MAX_CONNS", "1")
	t.Setenv("DATABASE_MIN_CONNS", "1")
	pool, err := newDBPool(t.Context(), dbURL, 0)
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}
	defer pool.Close()

	registry := obsmetrics.NewRegistry(obsmetrics.RegistryOptions{})
	router, _ := NewRouterWithOptions(pool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{
		HTTPMetrics: registry.HTTP,
	})
	server := httptest.NewServer(router)
	defer server.Close()

	held, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer held.Release()

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/workspaces/"+testWorkspaceID, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
		t.Fatalf("request completed with %d while the pool was exhausted", resp.StatusCode)
	} else if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("request failed: %v", err)
	}

	// The server finishes the request after the client has gone; wait for
	// the metrics middleware to record it.
	want := `multica_http_requests_total{method="GET",route="/api/workspaces/{id}",status="499"} 1`
	deadline := time.Now().Add(10 * time.Second)
	var body string
	for time.Now().Before(deadline) {
		rec := httptest.NewRecorder()
		obsmetrics.NewHandler(registry.Gatherer).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		body = rec.Body.String()
		if strings.Contains(body, want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	var recorded []string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "multica_http_requests_total{") {
			recorded = append(recorded, line)
		}
	}
	t.Fatalf("metrics missing %q; recorded:\n%s", want, strings.Join(recorded, "\n"))
}
