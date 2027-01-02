package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/multica-ai/multica/server/internal/middleware"
)

type HTTPMetrics struct {
	requests                    *prometheus.CounterVec
	requestsByClient            *prometheus.CounterVec
	daemonRequestsByVersion     *prometheus.CounterVec
	duration                    *prometheus.HistogramVec
	daemonWorkspaceResponseSize *prometheus.HistogramVec
	inFlight                    prometheus.Gauge
}

const daemonWorkspaceRoutePattern = "/api/daemon/workspaces"

// clientRouteOther is the route label for every route outside
// clientRouteAllowList on multica_http_requests_by_client_total.
const clientRouteOther = "other"

// clientRouteAllowList names the high-volume routes that
// multica_http_requests_by_client_total splits by calling client. Every other
// route is counted under "other", so the series count stays at
// platforms x methods x (len(list)+1) however many routes the server grows.
// Add a route here when an API-volume investigation needs it split by client.
var clientRouteAllowList = map[string]struct{}{
	// Daemon polling and reporting.
	"/api/daemon/heartbeat":                        {},
	"/api/daemon/workspaces":                       {},
	"/api/daemon/runtimes/{runtimeId}/tasks/claim": {},
	"/api/daemon/tasks/{taskId}/status":            {},
	"/api/daemon/tasks/{taskId}/messages":          {},
	"/api/daemon/tasks/{taskId}/supplements/claim": {},
	// Issue reads that realtime events and per-row queries refetch.
	"/api/issues/{id}":                {},
	"/api/issues/{id}/children":       {},
	"/api/issues/{id}/comments":       {},
	"/api/issues/{id}/timeline":       {},
	"/api/issues/{id}/task-runs":      {},
	"/api/issues/{id}/wakeups":        {},
	"/api/issues/{id}/system-wakeups": {},
	"/api/issues/{id}/environments":   {},
	"/api/issues/{id}/pull-requests":  {},
	"/api/issues/table/rows":          {},
	"/api/issue-wakeup-summaries":     {},
	"/api/issue-waiting-summaries":    {},
	// Agent and runtime reads that realtime events refetch in every open tab.
	"/api/agents":              {},
	"/api/runtimes":            {},
	"/api/agent-task-snapshot": {},
	// Run transcripts, read when a client opens a run.
	"/api/tasks/{taskId}/messages": {},
	// Local search copies catching up on events and on a timer.
	"/api/search-index/changes": {},
}

// daemonVersionRoutes are the routes a daemon calls on a timer or per running
// task. multica_http_daemon_requests_total splits them by the calling daemon's
// major.minor version (MUL-11328), which says whether a rate comes from old
// releases or from current ones that fell back from the WebSocket. Callers
// that send no X-Client-Version, such as the server's own Qoder bridge and
// daemons older than the identity headers, count as "unknown".
var daemonVersionRoutes = map[string]struct{}{
	"/api/daemon/heartbeat":                        {},
	"/api/daemon/runtimes/{runtimeId}/tasks/claim": {},
	"/api/daemon/tasks/claim":                      {},
	"/api/daemon/claim":                            {},
	"/api/daemon/tasks/{taskId}/status":            {},
	"/api/daemon/tasks/{taskId}/supplements/claim": {},
	"/api/daemon/tasks/{taskId}/messages":          {},
	"/api/daemon/tasks/{taskId}/environments":      {},
	"/api/daemon/workspaces":                       {},

	"/api/daemon/workspaces/{workspaceId}/github/local-prs": {},
}

// DaemonVersionRoutes returns the routes split by daemon version on
// multica_http_daemon_requests_total, so the router can verify each one still
// exists.
func DaemonVersionRoutes() []string {
	routes := make([]string, 0, len(daemonVersionRoutes))
	for route := range daemonVersionRoutes {
		routes = append(routes, route)
	}
	return routes
}

// ClientRouteAllowList returns the routes split by client on
// multica_http_requests_by_client_total, so the router can verify each one
// still exists.
func ClientRouteAllowList() []string {
	routes := make([]string, 0, len(clientRouteAllowList))
	for route := range clientRouteAllowList {
		routes = append(routes, route)
	}
	return routes
}

// clientMethodLabel keeps the method label bounded: net/http accepts any
// token as a method.
func clientMethodLabel(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	default:
		return clientRouteOther
	}
}

func clientRouteLabel(route string) string {
	if _, ok := clientRouteAllowList[route]; ok {
		return route
	}
	return clientRouteOther
}

func NewHTTPMetrics() *HTTPMetrics {
	return &HTTPMetrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "http",
			Name:      "requests_total",
			Help:      "Total HTTP requests served by the API server.",
		}, []string{"method", "route", "status"}),
		requestsByClient: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "http",
			Name:      "requests_by_client_total",
			Help:      "HTTP requests by calling client (X-Client-Platform) for a fixed set of high-volume routes; all other routes are counted as route=\"other\". task_bound is whether the request carried X-Task-ID, i.e. came from an agent task rather than a standalone script or app.",
		}, []string{"platform", "method", "route", "task_bound"}),
		daemonRequestsByVersion: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "http",
			Name:      "daemon_requests_total",
			Help:      "HTTP requests on the daemon's polling and reporting routes by the calling daemon's major.minor version (X-Client-Version). Callers without the header count as \"unknown\", unparseable or out-of-range versions as \"other\".",
		}, []string{"route", "daemon_version"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica",
			Subsystem: "http",
			Name:      "request_duration_seconds",
			Help:      "HTTP request duration observed by the API server.",
			Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}, []string{"method", "route", "status"}),
		daemonWorkspaceResponseSize: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica",
			Subsystem: "http",
			Name:      "daemon_workspace_response_size_bytes",
			Help:      "Response bytes written by the daemon workspace-set endpoint.",
			Buckets:   prometheus.ExponentialBuckets(128, 4, 9),
		}, []string{"status"}),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "multica",
			Subsystem: "http",
			Name:      "in_flight_requests",
			Help:      "Current number of in-flight HTTP requests served by the API server.",
		}),
	}
}

func (m *HTTPMetrics) Collectors() []prometheus.Collector {
	return []prometheus.Collector{m.requests, m.requestsByClient, m.daemonRequestsByVersion, m.duration, m.daemonWorkspaceResponseSize, m.inFlight}
}

func (m *HTTPMetrics) Middleware(next http.Handler) http.Handler {
	if m == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isHealthProbePath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}

		m.inFlight.Inc()
		defer m.inFlight.Dec()

		// The CLI sends X-Task-ID while running inside an agent task. Read it
		// before the handler chain: auth rewrites it on the shared header map.
		// Presence only, so the label stays true/false.
		taskBound := strconv.FormatBool(r.Header.Get("X-Task-ID") != "")

		r = middleware.TrackQueryCancellation(r)
		start := time.Now()
		ww := chimw.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)

		status := ww.Status()
		if status == 0 {
			status = http.StatusOK
		}
		status = middleware.RecordedStatus(r, status)
		route := routePattern(r)
		statusLabel := strconv.Itoa(status)
		labels := prometheus.Labels{
			"method": r.Method,
			"route":  route,
			"status": statusLabel,
		}
		m.requests.With(labels).Inc()
		// The header is read directly so the count does not depend on where
		// the ClientMetadata middleware sits relative to this one.
		m.requestsByClient.WithLabelValues(
			NormalizePlatform(r.Header.Get(middleware.HeaderClientPlatform)),
			clientMethodLabel(r.Method),
			clientRouteLabel(route),
			taskBound,
		).Inc()
		if _, ok := daemonVersionRoutes[route]; ok {
			m.daemonRequestsByVersion.WithLabelValues(route, daemonVersionLabel(r.Header.Get(middleware.HeaderClientVersion))).Inc()
		}
		m.duration.With(labels).Observe(time.Since(start).Seconds())
		if route == daemonWorkspaceRoutePattern {
			m.daemonWorkspaceResponseSize.WithLabelValues(statusLabel).Observe(float64(ww.BytesWritten()))
		}
	})
}

func routePattern(r *http.Request) string {
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		if pattern := rctx.RoutePattern(); pattern != "" {
			return pattern
		}
	}
	return "unmatched"
}

func isHealthProbePath(path string) bool {
	switch path {
	case "/health", "/healthz", "/readyz":
		return true
	default:
		return false
	}
}
