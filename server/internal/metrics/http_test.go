package metrics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestHTTPMiddlewareUsesRoutePatternLabels(t *testing.T) {
	registry := NewRegistry(RegistryOptions{
		Version: "v-test",
		Commit:  "abc123",
	})

	r := chi.NewRouter()
	r.Use(registry.HTTP.Middleware)
	r.Get("/api/issues/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("ok"))
	})

	req := httptest.NewRequest(http.MethodGet, "/api/issues/secret-issue-id?token=secret-token", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("request status = %d, want %d", rec.Code, http.StatusCreated)
	}

	metricsRec := httptest.NewRecorder()
	NewHandler(registry.Gatherer).ServeHTTP(metricsRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := metricsRec.Body.String()

	for _, want := range []string{
		`multica_http_requests_total{method="GET",route="/api/issues/{id}",status="201"} 1`,
		`multica_build_info{commit="abc123",version="v-test"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics body missing %q\n%s", want, body)
		}
	}
	for _, leaked := range []string{"secret-issue-id", "secret-token"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("metrics body leaked %q\n%s", leaked, body)
		}
	}
}

func TestHTTPMiddlewareRecordsDaemonWorkspaceResponseSizeByStatus(t *testing.T) {
	registry := NewRegistry(RegistryOptions{})

	r := chi.NewRouter()
	r.Use(registry.HTTP.Middleware)
	r.Get(daemonWorkspaceRoutePattern, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})

	for _, etag := range []string{"", `W/"workspace-v1"`} {
		req := httptest.NewRequest(http.MethodGet, daemonWorkspaceRoutePattern, nil)
		req.Header.Set("If-None-Match", etag)
		r.ServeHTTP(httptest.NewRecorder(), req)
	}

	metricsRec := httptest.NewRecorder()
	NewHandler(registry.Gatherer).ServeHTTP(metricsRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := metricsRec.Body.String()
	for _, want := range []string{
		`multica_http_daemon_workspace_response_size_bytes_count{status="200"} 1`,
		`multica_http_daemon_workspace_response_size_bytes_sum{status="200"} 2`,
		`multica_http_daemon_workspace_response_size_bytes_count{status="304"} 1`,
		`multica_http_daemon_workspace_response_size_bytes_sum{status="304"} 0`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics body missing %q\n%s", want, body)
		}
	}
}

func TestMetricsHandlerOnlyServesMetricsPath(t *testing.T) {
	registry := NewRegistry(RegistryOptions{})
	handler := NewHandler(registry.Gatherer)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/metrics status = %d, want %d", rec.Code, http.StatusOK)
	}
	if body, _ := io.ReadAll(rec.Body); !strings.Contains(string(body), "multica_build_info") {
		t.Fatalf("/metrics body missing build info: %s", body)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/health status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestHTTPMiddlewareSkipsHealthProbePaths(t *testing.T) {
	registry := NewRegistry(RegistryOptions{})

	r := chi.NewRouter()
	r.Use(registry.HTTP.Middleware)
	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	r.Get("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	for _, path := range []string{"/health", "/readyz"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want %d", path, rec.Code, http.StatusOK)
		}
	}

	metricsRec := httptest.NewRecorder()
	NewHandler(registry.Gatherer).ServeHTTP(metricsRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := metricsRec.Body.String()
	for _, skippedRoute := range []string{`route="/health"`, `route="/readyz"`} {
		if strings.Contains(body, skippedRoute) {
			t.Fatalf("metrics body contains skipped health route %q\n%s", skippedRoute, body)
		}
	}
}

func TestHTTPMiddlewareCountsAllowListedRoutesByClient(t *testing.T) {
	registry := NewRegistry(RegistryOptions{})

	r := chi.NewRouter()
	r.Use(registry.HTTP.Middleware)
	r.Route("/api/issues", func(r chi.Router) {
		r.Route("/{id}", func(r chi.Router) {
			r.Get("/", func(w http.ResponseWriter, _ *http.Request) {})
			r.Get("/subscribers", func(w http.ResponseWriter, _ *http.Request) {})
		})
	})

	for _, req := range []struct{ platform, method, path, taskID string }{
		{"web", http.MethodGet, "/api/issues/issue-1", ""},
		{"Desktop", http.MethodGet, "/api/issues/issue-2", ""},
		{"cli", http.MethodGet, "/api/issues/MUL-3", ""},
		{"cli", http.MethodGet, "/api/issues/MUL-3", "task-8"},
		{"", http.MethodGet, "/api/issues/issue-4", ""},
		{"spoofed-client-123", http.MethodGet, "/api/issues/issue-5", ""},
		{"daemon", http.MethodGet, "/api/issues/issue-6/subscribers", ""},
		{"web", "BREW", "/api/issues/issue-7", ""},
	} {
		httpReq := httptest.NewRequest(req.method, req.path, nil)
		if req.platform != "" {
			httpReq.Header.Set("X-Client-Platform", req.platform)
		}
		if req.taskID != "" {
			httpReq.Header.Set("X-Task-ID", req.taskID)
		}
		r.ServeHTTP(httptest.NewRecorder(), httpReq)
	}

	metricsRec := httptest.NewRecorder()
	NewHandler(registry.Gatherer).ServeHTTP(metricsRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := metricsRec.Body.String()
	for _, want := range []string{
		`multica_http_requests_by_client_total{method="GET",platform="web",route="/api/issues/{id}",task_bound="false"} 1`,
		`multica_http_requests_by_client_total{method="GET",platform="desktop",route="/api/issues/{id}",task_bound="false"} 1`,
		// A request carrying X-Task-ID is split from one without it.
		`multica_http_requests_by_client_total{method="GET",platform="cli",route="/api/issues/{id}",task_bound="false"} 1`,
		`multica_http_requests_by_client_total{method="GET",platform="cli",route="/api/issues/{id}",task_bound="true"} 1`,
		// Missing and unrecognized headers share one bucket.
		`multica_http_requests_by_client_total{method="GET",platform="unknown",route="/api/issues/{id}",task_bound="false"} 2`,
		// A route outside the allow list is folded into "other".
		`multica_http_requests_by_client_total{method="GET",platform="daemon",route="other",task_bound="false"} 1`,
		// An unknown method token is bounded too.
		`multica_http_requests_by_client_total{method="other",platform="web",route="other",task_bound="false"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics body missing %q\n%s", want, body)
		}
	}
	for _, leaked := range []string{
		"spoofed-client-123",
		"MUL-3",
		"task-8",
		`requests_by_client_total{method="BREW"`,
		`platform="daemon",route="/api/issues/{id}/subscribers"`,
	} {
		if strings.Contains(body, leaked) {
			t.Fatalf("metrics body leaked %q\n%s", leaked, body)
		}
	}
}
