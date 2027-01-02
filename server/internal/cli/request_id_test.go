package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/middleware"
)

func TestAPIRequestIDMatchesServer(t *testing.T) {
	t.Setenv("MULTICA_DEBUG", "")
	ids := make(chan string, 1)
	srv := httptest.NewServer(middleware.RequestMetadata(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ids <- chimw.GetReqID(r.Context())
		if r.Header.Get("X-Request-ID") != "" {
			t.Error("server retained a client-supplied request ID")
		}
		w.WriteHeader(http.StatusUnauthorized)
	})))
	defer srv.Close()

	client := NewAPIClient(srv.URL, "", "")
	err := client.GetJSON(t.Context(), "/api/me", nil)
	var id string
	select {
	case id = <-ids:
	default:
		t.Fatalf("request did not reach the server: %v", err)
	}
	if !strings.HasSuffix(FormatError(err, false), " (HTTP 401, request_id="+id+")") {
		t.Fatalf("diagnostic does not match server log ID %q: %v", id, FormatError(err, false))
	}
}

func TestAPIResponseRequestID(t *testing.T) {
	sent := uuid.NewString()
	req := httptest.NewRequestWithContext(context.WithValue(t.Context(), requestIDKey{}, sent), "GET", "/api/me", nil)
	req.Header.Set(requestIDHeader, sent)
	const serverID = "4c9c1b79-12e8-4f87-8ea5-4c78e2379acd"
	cases := []struct {
		name   string
		values []string
		accept bool
	}{
		{"server UUID", []string{serverID}, true},
		{"old server", nil, false},
		{"empty", []string{""}, false},
		{"arbitrary text", []string{"private-response-text"}, false},
		{"uppercase UUID", []string{strings.ToUpper(serverID)}, false},
		{"compact UUID", []string{strings.ReplaceAll(serverID, "-", "")}, false},
		{"URN", []string{"urn:uuid:" + serverID}, false},
		{"wrong version", []string{"4c9c1b79-12e8-1f87-8ea5-4c78e2379acd"}, false},
		{"wrong variant", []string{"4c9c1b79-12e8-4f87-0ea5-4c78e2379acd"}, false},
		{"duplicate", []string{serverID, serverID}, false},
		{"conflicting", []string{serverID, uuid.NewString()}, false},
		{"comma joined", []string{serverID + ", " + serverID}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{Request: req, Header: make(http.Header)}
			for _, value := range tc.values {
				resp.Header.Add(requestIDHeader, value)
			}
			wantID := sent
			if tc.accept {
				wantID = serverID
			}
			if got := diagnosticRequestID(resp); got != wantID {
				t.Fatalf("diagnostic request ID = %q, want %q", got, wantID)
			}
		})
	}
}

func TestAPIRequestID(t *testing.T) {
	t.Setenv("MULTICA_DEBUG", "")
	const callerID = "10000000-0000-4000-8000-000000000001"
	ids := make(chan string, 1)
	srv := httptest.NewServer(chimw.RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" || id == callerID || id != chimw.GetReqID(r.Context()) || len(r.Header.Values("X-Request-ID")) != 1 {
			t.Errorf("expected one CLI request ID matching chi, got %q", id)
		}
		ids <- id
		status, _ := strconv.Atoi(r.URL.Query().Get("status"))
		w.Header().Set("X-Request-ID", "untrusted-response")
		w.WriteHeader(status)
		io.WriteString(w, "private body")
	})))
	defer srv.Close()

	client := NewAPIClient(srv.URL, "ws", "mat_test")
	headers := map[string]string{"x-request-ID": callerID}
	seen := map[string]bool{}
	for _, status := range []int{200, 401, 403, 404, 429, 500, 503, 599, 600} {
		path := fmt.Sprintf("/private?status=%d", status)
		var err error
		if status == 403 {
			_, err = client.PostJSONWithHeaders(t.Context(), path, nil, headers, nil)
		} else {
			_, err = client.GetJSONWithRequestHeaders(t.Context(), path, headers, nil)
		}
		var id string
		select {
		case id = <-ids:
		default:
			t.Fatalf("request did not arrive: %v", err)
		}
		if parsed, parseErr := uuid.Parse(id); parseErr != nil || parsed.Version() != 4 || seen[id] {
			t.Errorf("expected a fresh UUIDv4, got %q", id)
		}
		seen[id] = true
		if status == 200 {
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		want := &HTTPError{Method: "GET", Path: path, StatusCode: status, Body: "private body", TaskScoped: true}
		if status == 403 {
			want.Method = "POST"
		}
		if err == nil || err.Error() != want.Error() || ExitCodeFor(err) != ExitCodeFor(want) {
			t.Fatalf("unexpected HTTP error: %v", err)
		}
		suffix := ""
		switch status {
		case 401, 403, 500, 503, 599:
			suffix = fmt.Sprintf(" (HTTP %d, request_id=%s)", status, id)
		}
		for _, locale := range []string{"en", "zh"} {
			t.Setenv("LC_ALL", locale)
			msg := FormatError(want, false) + suffix
			if got := FormatError(fmt.Errorf("private context: %w", err), false); got != msg {
				t.Errorf("%d: got %q, want %q", status, got, msg)
			}
			if got := FormatError(err, true); got != msg+"\n\n"+debugDetail(want) {
				t.Errorf("%d: unexpected debug output %q", status, got)
			}
		}
	}
}

func TestRequestIDReplacedByTransport(t *testing.T) {
	t.Setenv("MULTICA_DEBUG", "")
	client := NewAPIClient("https://example.test", "", "")
	client.HTTPClient.Transport = downloadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		req = req.Clone(req.Context())
		req.Header.Set("X-Request-ID", uuid.NewString())
		return &http.Response{StatusCode: 403, Request: req, Body: http.NoBody, Header: http.Header{"X-Request-Id": {uuid.NewString()}}}, nil
	})
	err := client.GetJSON(t.Context(), "/api/me", nil)
	if got := FormatError(err, false); got != messageFor(KindForbidden, DetectLanguage()) {
		t.Errorf("unexpected diagnostic for a replaced ID: %q", got)
	}
}

func TestDownloadRequestID(t *testing.T) {
	t.Setenv("MULTICA_DEBUG", "")
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("X-Request-ID")) != 0 {
			t.Error("sent request ID to signed URL")
		}
		w.Header().Set("X-Request-ID", uuid.NewString())
		w.WriteHeader(503)
	}))
	defer external.Close()
	signed := external.URL + "/file?signature=private"
	ids := make(chan string, 3)
	api := httptest.NewServer(middleware.RequestMetadata(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ids <- chimw.GetReqID(r.Context())
		switch r.URL.Path {
		case "/external":
			http.Redirect(w, r, signed, http.StatusFound)
		case "/redirect":
			http.Redirect(w, r, "/final", http.StatusFound)
		default:
			w.WriteHeader(503)
		}
	})))
	defer api.Close()
	client := NewAPIClient(api.URL, "", "")
	client.HTTPClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		req.Header.Set("X-Request-ID", "redirect-override")
		return nil
	}
	_, err := client.DownloadFile(t.Context(), "/redirect")
	if len(ids) != 2 {
		t.Fatalf("expected two requests, got %v", err)
	}
	first, last := <-ids, <-ids
	if uuid.Validate(first) != nil || uuid.Validate(last) != nil || first == last ||
		!strings.HasSuffix(FormatError(err, false), " (HTTP 503, request_id="+last+")") {
		t.Errorf("expected final request ID after redirect, got %q -> %q: %v", first, last, FormatError(err, false))
	}
	for _, path := range []string{signed, "/external"} {
		_, err := client.DownloadFile(t.Context(), path)
		if got := FormatError(err, false); got != messageFor(KindServerError, DetectLanguage()) {
			t.Errorf("unexpected storage error: %q", got)
		}
	}
}
