package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
)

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
		return &http.Response{StatusCode: 403, Request: req, Body: http.NoBody}, nil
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
		w.Header().Set("X-Request-ID", "storage-id")
		w.WriteHeader(503)
	}))
	defer external.Close()
	signed := external.URL + "/file?signature=private"
	ids := make(chan string, 3)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ids <- r.Header.Get("X-Request-ID")
		switch r.URL.Path {
		case "/external":
			http.Redirect(w, r, signed, http.StatusFound)
		case "/redirect":
			http.Redirect(w, r, "/final", http.StatusFound)
		default:
			w.WriteHeader(503)
		}
	}))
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
