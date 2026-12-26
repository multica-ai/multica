package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/querycancel"
)

// runCanceledRequest serves a request whose client disconnects mid-handler.
// queryErr is what the handler's database call returned (reported through the
// pgx tracer, as a real pool would); status is what the handler then wrote.
func runCanceledRequest(t *testing.T, queryErr error, status int) string {
	t.Helper()
	logs := withCapturedLogs(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handler := RequestLogger(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		querycancel.Tracer{}.TraceQueryEnd(r.Context(), nil, pgx.TraceQueryEndData{Err: queryErr})
		w.WriteHeader(status)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces/ws-1", nil).WithContext(ctx)
	handler.ServeHTTP(httptest.NewRecorder(), req)
	return logs.String()
}

func TestRequestLogger_CanceledQueryErrorRecordedAs499(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			out := runCanceledRequest(t, context.Canceled, status)
			for _, want := range []string{"status=499", "original_status=" + strconv.Itoa(status), "level=INFO"} {
				if !strings.Contains(out, want) {
					t.Fatalf("want %q in logs, got:\n%s", want, out)
				}
			}
		})
	}
}

func TestRequestLogger_CanceledRequestKeepsSuccessStatus(t *testing.T) {
	// A response already committed as 200/206 (streamed download, completed
	// write) stays a success even if the client left before the end.
	out := runCanceledRequest(t, context.Canceled, http.StatusOK)
	if !strings.Contains(out, "status=200") || strings.Contains(out, "original_status") {
		t.Fatalf("want status=200 unchanged, got:\n%s", out)
	}
}

func TestRequestLogger_RealFailureDuringCancellationKeepsStatus(t *testing.T) {
	out := runCanceledRequest(t, errors.New("connection reset by peer"), http.StatusInternalServerError)
	if !strings.Contains(out, "status=500") || !strings.Contains(out, "level=ERROR") {
		t.Fatalf("want real failure kept as 500 Error, got:\n%s", out)
	}
}
