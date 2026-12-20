package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

func TestDownloadFileInterruptedBodyIsClassified(t *testing.T) {
	withLang(t, "en_US.UTF-8")
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Length", "71")
		_, _ = io.WriteString(w, "payload")
	}))
	defer srv.Close()

	client := NewAPIClient(srv.URL, "ws-1", "test-token")
	data, err := client.DownloadFile(context.Background(), "/download")
	if string(data) != "payload" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("lost partial body or underlying error: data=%q err=%v", data, err)
	}
	var netErr *NetworkError
	if !errors.As(err, &netErr) || netErr.Kind != KindNetworkIncompleteResponse || netErr.Op != "GET /download" {
		t.Fatalf("expected download NetworkError, got %T: %v", err, err)
	}
	if got := ExitCodeFor(err); got != ExitNetwork {
		t.Errorf("ExitCodeFor = %d, want %d", got, ExitNetwork)
	}
	if msg := FormatError(err, false); !strings.Contains(msg, "response ended before it was complete") {
		t.Errorf("FormatError = %q, want incomplete response guidance", msg)
	}
	if requests.Load() != 1 {
		t.Errorf("download sent %d requests, want one", requests.Load())
	}
}

type downloadRoundTripFunc func(*http.Request) (*http.Response, error)

func (f downloadRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDownloadFileBodyReadErrors(t *testing.T) {
	readerErr := errors.New("synthetic reader failure")
	for _, tc := range []struct {
		name     string
		err      error
		wantExit int
	}{
		{"canceled", context.Canceled, ExitNetwork},
		{"deadline exceeded", context.DeadlineExceeded, ExitNetwork},
		{"non-network reader error", readerErr, ExitGeneric},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := NewAPIClient("https://example.test", "", "")
			client.HTTPClient.Transport = downloadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(iotest.ErrReader(tc.err)),
					Request:    req,
				}, nil
			})
			_, err := client.DownloadFile(context.Background(), "/download")
			if !errors.Is(err, tc.err) || ExitCodeFor(err) != tc.wantExit {
				t.Fatalf("DownloadFile = %v (exit %d), want underlying %v (exit %d)", err, ExitCodeFor(err), tc.err, tc.wantExit)
			}
			var netErr *NetworkError
			if got, want := errors.As(err, &netErr), tc.wantExit == ExitNetwork; got != want {
				t.Errorf("NetworkError = %t, want %t", got, want)
			}
			if tc.err == readerErr && err != readerErr {
				t.Errorf("non-network error changed: %v", err)
			}
		})
	}
}

func TestDownloadFileBodyTimeoutIsClassified(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "payload")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	client := NewAPIClient(srv.URL, "", "")
	client.HTTPClient = &http.Client{Timeout: 200 * time.Millisecond}
	data, err := client.DownloadFile(context.Background(), "/download")
	if string(data) != "payload" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout after reading partial body: data=%q err=%v", data, err)
	}
	if got := ExitCodeFor(err); got != ExitNetwork {
		t.Errorf("ExitCodeFor = %d, want %d; err=%v", got, ExitNetwork, err)
	}
}

func TestDocUploadRequiresAttachmentID(t *testing.T) {
	for _, docID := range []string{"", "doc-1"} {
		t.Run(docID, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"url":"https://example.test/file"}`)
			}))
			defer server.Close()
			client := NewAPIClient(server.URL, "ws-1", "test-token")
			if _, err := client.UploadDocAttachment(context.Background(), []byte("file"), "file.txt", docID); err == nil || !strings.Contains(err.Error(), "missing attachment id") {
				t.Fatalf("doc upload without ID = %v", err)
			}
		})
	}
}

func TestUploadResponseErrorsAreClassified(t *testing.T) {
	withLang(t, "en_US.UTF-8")
	helpers := []struct {
		name string
		path string
		call func(*APIClient) (string, string, error)
	}{
		{"issue", "/api/upload-file", func(c *APIClient) (string, string, error) {
			att, err := c.UploadIssueAttachment(context.Background(), []byte("file"), "file.txt", "issue-1")
			return att.ID, att.URL, err
		}},
		{"chat", "/api/upload-file", func(c *APIClient) (string, string, error) {
			att, err := c.UploadChatAttachment(context.Background(), []byte("file"), "file.txt", "task-1")
			return att.ID, att.URL, err
		}},
		{"avatar", "/api/upload-file", func(c *APIClient) (string, string, error) {
			return c.UploadFileWithURL(context.Background(), []byte("file"), "file.txt")
		}},
		{"doc draft", "/api/docs/attachments", func(c *APIClient) (string, string, error) {
			att, err := c.UploadDocAttachment(context.Background(), []byte("file"), "file.txt", "")
			return att.ID, att.URL, err
		}},
		{"doc", "/api/docs/doc-1/attachments", func(c *APIClient) (string, string, error) {
			att, err := c.UploadDocAttachment(context.Background(), []byte("file"), "file.txt", "doc-1")
			return att.ID, att.URL, err
		}},
	}
	cases := []struct {
		name      string
		status    int
		body      string
		truncated bool
		wantExit  int
	}{
		{"success", http.StatusOK, `{"id":"att-1","url":"https://example.test/file"}`, false, 0},
		{"interrupted body", http.StatusOK, `{"id":"att-1","url":"`, true, ExitNetwork},
		{"empty body", http.StatusOK, "", false, ExitGeneric},
		{"invalid JSON", http.StatusOK, `{"id": }`, false, ExitGeneric},
		{"validation", http.StatusBadRequest, `{"error":"invalid upload"}`, false, ExitValidation},
		{"authentication", http.StatusUnauthorized, `{"error":"unauthorized"}`, false, ExitAuth},
	}
	for _, h := range helpers {
		for _, tc := range cases {
			t.Run(h.name+"/"+tc.name, func(t *testing.T) {
				var requests atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					if r.Method != http.MethodPost || r.URL.Path != h.path {
						t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					}
					_, _ = io.Copy(io.Discard, r.Body)
					w.Header().Set("Content-Type", "application/json")
					if tc.truncated {
						// End a real HTTP response before its advertised body is complete.
						w.Header().Set("Content-Length", strconv.Itoa(len(tc.body)+64))
					}
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				}))
				defer srv.Close()
				client := NewAPIClient(srv.URL, "ws-1", "test-token")
				id, url, err := h.call(client)
				if requests.Load() != 1 {
					t.Fatalf("upload sent %d requests, want one", requests.Load())
				}
				if got := ExitCodeFor(err); got != tc.wantExit {
					t.Errorf("ExitCodeFor = %d, want %d; err=%v", got, tc.wantExit, err)
				}
				if tc.wantExit == 0 {
					if err != nil || id != "att-1" || url != "https://example.test/file" {
						t.Fatalf("upload result: id=%q url=%q err=%v", id, url, err)
					}
					return
				}
				if err == nil {
					t.Fatal("expected an upload error")
				}
				var netErr *NetworkError
				isNetwork := errors.As(err, &netErr)
				if isNetwork != tc.truncated {
					t.Errorf("NetworkError = %t, want %t; err=%v", isNetwork, tc.truncated, err)
				}
				if tc.truncated {
					if !errors.Is(err, io.ErrUnexpectedEOF) {
						t.Errorf("lost underlying unexpected EOF: %v", err)
					}
					if msg := FormatError(err, false); !strings.Contains(msg, "response ended before it was complete") {
						t.Errorf("FormatError = %q, want incomplete response guidance", msg)
					}
				} else if tc.status >= 400 {
					var httpErr *HTTPError
					if !errors.As(err, &httpErr) || httpErr.StatusCode != tc.status {
						t.Errorf("HTTP error classification lost: %v", err)
					}
				} else if tc.body == "" {
					if !errors.Is(err, io.EOF) || !strings.HasPrefix(err.Error(), "decode upload response: ") {
						t.Errorf("plain EOF or existing context lost: %v", err)
					}
				} else {
					var syntaxErr *json.SyntaxError
					if !errors.As(err, &syntaxErr) || !strings.HasPrefix(err.Error(), "decode upload response: ") {
						t.Errorf("JSON syntax error or existing context lost: %v", err)
					}
				}
			})
		}
	}
}

// TestHelperStatusErrorsAreClassified is an integration test that drives the
// real client helpers against a fake server and asserts the error they return
// flows correctly through the top-level FormatError / ExitCodeFor. This is the
// coverage the unit tests were missing: it proves that the actual command
// paths (issue update -> PutJSON, comment list -> GetJSONWithHeaders, project
// delete -> DeleteJSON, agent update -> PatchJSON, upload, download) all get
// the friendly copy and the tiered exit code, not the old raw string + exit 1.
func TestHelperStatusErrorsAreClassified(t *testing.T) {
	withLang(t, "en_US.UTF-8")

	// Each helper wraps a real client call onto a fixed path. The server
	// returns whatever status the current case dictates.
	helpers := []struct {
		name string
		call func(c *APIClient, ctx context.Context) error
	}{
		{"GetJSON (issue get)", func(c *APIClient, ctx context.Context) error {
			var out map[string]any
			return c.GetJSON(ctx, "/api/issues/abc", &out)
		}},
		{"GetJSONWithHeaders (comment list)", func(c *APIClient, ctx context.Context) error {
			var out []any
			_, err := c.GetJSONWithHeaders(ctx, "/api/issues/abc/comments", &out)
			return err
		}},
		{"PostJSON (issue create)", func(c *APIClient, ctx context.Context) error {
			return c.PostJSON(ctx, "/api/issues", map[string]any{"title": "t"}, nil)
		}},
		{"PutJSON (issue update)", func(c *APIClient, ctx context.Context) error {
			return c.PutJSON(ctx, "/api/issues/abc", map[string]any{"title": "t"}, nil)
		}},
		{"PatchJSON (agent update)", func(c *APIClient, ctx context.Context) error {
			return c.PatchJSON(ctx, "/api/agents/abc", map[string]any{"name": "n"}, nil)
		}},
		{"DeleteJSON (project delete)", func(c *APIClient, ctx context.Context) error {
			return c.DeleteJSON(ctx, "/api/projects/abc")
		}},
		{"DeleteJSONWithBody (squad member remove)", func(c *APIClient, ctx context.Context) error {
			return c.DeleteJSONWithBody(ctx, "/api/squads/abc/members", map[string]any{"member_id": "x"})
		}},
		{"UploadFile (issue attachment)", func(c *APIClient, ctx context.Context) error {
			_, err := c.UploadFile(ctx, []byte("x"), "x.txt", "abc")
			return err
		}},
		{"UploadFileWithURL (avatar)", func(c *APIClient, ctx context.Context) error {
			_, _, err := c.UploadFileWithURL(ctx, []byte("x"), "x.txt")
			return err
		}},
		{"DownloadFile (attachment)", func(c *APIClient, ctx context.Context) error {
			_, err := c.DownloadFile(ctx, "/uploads/abc")
			return err
		}},
	}

	statusCases := []struct {
		status   int
		wantExit int
		wantCopy string
	}{
		{http.StatusUnauthorized, ExitAuth, "multica login"},
		{http.StatusForbidden, ExitAuth, "permission"},
		{http.StatusNotFound, ExitNotFound, "not found"},
		{http.StatusUnprocessableEntity, ExitValidation, "title is required"},
		{http.StatusInternalServerError, ExitGeneric, "temporarily unavailable"},
	}

	for _, sc := range statusCases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(sc.status)
			// Validation responses carry a server message that FormatError
			// should surface verbatim; other statuses ignore the body.
			io.WriteString(w, `{"error":"title is required"}`)
		}))

		for _, h := range helpers {
			t.Run(http.StatusText(sc.status)+"/"+h.name, func(t *testing.T) {
				client := NewAPIClient(srv.URL, "ws", "token")
				err := h.call(client, context.Background())
				if err == nil {
					t.Fatalf("expected error, got nil")
				}

				// 1. The helper must return a *HTTPError (possibly wrapped).
				var httpErr *HTTPError
				if !errors.As(err, &httpErr) {
					t.Fatalf("expected *HTTPError, got %T: %v", err, err)
				}
				if httpErr.StatusCode != sc.status {
					t.Errorf("status = %d, want %d", httpErr.StatusCode, sc.status)
				}

				// 2. Tiered exit code.
				if got := ExitCodeFor(err); got != sc.wantExit {
					t.Errorf("ExitCodeFor = %d, want %d", got, sc.wantExit)
				}

				// 3. Friendly, localized copy — and no raw path/verb leak.
				msg := FormatError(err, false)
				if !strings.Contains(msg, sc.wantCopy) {
					t.Errorf("FormatError = %q, want it to contain %q", msg, sc.wantCopy)
				}
				if strings.Contains(msg, "/api/") || strings.Contains(msg, "returned") {
					t.Errorf("FormatError leaked raw detail: %q", msg)
				}
			})
		}

		srv.Close()
	}
}

// TestCommandContextNotTruncatedBelowHTTPTimeout proves the must-fix: a
// command-level context derived from APIContext never cancels a request before
// the configured transport timeout. Previously commands hardcoded a 15s
// context that truncated a longer MULTICA_HTTP_TIMEOUT.
func TestCommandContextNotTruncatedBelowHTTPTimeout(t *testing.T) {
	withLang(t, "en_US.UTF-8")
	// Use a short transport timeout so the test runs fast; the command budget
	// (transport + grace) is what we assert is NOT the limiting factor.
	t.Setenv("MULTICA_HTTP_TIMEOUT", "400ms")

	if APITimeout() <= httpTimeout() {
		t.Fatalf("APITimeout (%v) must be strictly greater than httpTimeout (%v)", APITimeout(), httpTimeout())
	}

	t.Run("request within transport budget completes (context does not fire first)", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(120 * time.Millisecond) // < 400ms transport timeout
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
		}))
		defer srv.Close()

		client := NewAPIClient(srv.URL, "", "")
		ctx, cancel := APIContext(context.Background())
		defer cancel()

		var out map[string]string
		if err := client.GetJSON(ctx, "/x", &out); err != nil {
			t.Fatalf("expected success within transport budget, got %v", err)
		}
	})

	t.Run("transport timeout governs and yields a friendly timeout error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(900 * time.Millisecond) // > 400ms transport timeout
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		client := NewAPIClient(srv.URL, "", "")
		ctx, cancel := APIContext(context.Background())
		defer cancel()

		start := time.Now()
		err := client.GetJSON(ctx, "/x", nil)
		elapsed := time.Since(start)

		if err == nil {
			t.Fatal("expected a timeout error")
		}
		// Must fail near the 400ms transport timeout, not the ~5.4s command
		// context deadline. A generous 3s ceiling keeps the test non-flaky
		// while still proving the context did not govern.
		if elapsed > 3*time.Second {
			t.Errorf("request took %v; the command context likely truncated/governed instead of the transport timeout", elapsed)
		}
		if msg := FormatError(err, false); !strings.Contains(msg, "timed out") {
			t.Errorf("expected friendly timeout copy, got %q", msg)
		}
		if got := ExitCodeFor(err); got != ExitNetwork {
			t.Errorf("ExitCodeFor = %d, want ExitNetwork(%d)", got, ExitNetwork)
		}
	})
}

// TestAPITimeoutRespectsEnv verifies the command budget tracks
// MULTICA_HTTP_TIMEOUT and the AtLeast floor.
func TestAPITimeoutRespectsEnv(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		t.Setenv("MULTICA_HTTP_TIMEOUT", "")
		if got, want := APITimeout(), defaultHTTPTimeout+apiContextGrace; got != want {
			t.Errorf("APITimeout = %v, want %v", got, want)
		}
	})
	t.Run("env override raises both transport and command budget", func(t *testing.T) {
		t.Setenv("MULTICA_HTTP_TIMEOUT", "90s")
		if got, want := APITimeout(), 90*time.Second+apiContextGrace; got != want {
			t.Errorf("APITimeout = %v, want %v", got, want)
		}
	})
	t.Run("AtLeast floor wins when larger", func(t *testing.T) {
		t.Setenv("MULTICA_HTTP_TIMEOUT", "10s")
		if got, want := AtLeastAPITimeout(60*time.Second), 60*time.Second; got != want {
			t.Errorf("AtLeastAPITimeout = %v, want %v", got, want)
		}
	})
	t.Run("AtLeast budget wins when larger than floor", func(t *testing.T) {
		t.Setenv("MULTICA_HTTP_TIMEOUT", "120s")
		if got, want := AtLeastAPITimeout(60*time.Second), 120*time.Second+apiContextGrace; got != want {
			t.Errorf("AtLeastAPITimeout = %v, want %v", got, want)
		}
	})
	// The login workspace-creation poll uses a short 10s floor to stay
	// responsive, but it must still honor MULTICA_HTTP_TIMEOUT (it is not a
	// silent exception to the env-override promise). With the env unset the
	// budget is at least the 10s floor; with the env raised it scales up.
	t.Run("login poll 10s floor honors env override", func(t *testing.T) {
		t.Setenv("MULTICA_HTTP_TIMEOUT", "")
		if got := AtLeastAPITimeout(10 * time.Second); got < 10*time.Second {
			t.Errorf("AtLeastAPITimeout(10s) = %v, want >= 10s floor", got)
		}
		t.Setenv("MULTICA_HTTP_TIMEOUT", "90s")
		if got, want := AtLeastAPITimeout(10*time.Second), 90*time.Second+apiContextGrace; got != want {
			t.Errorf("AtLeastAPITimeout(10s) with env=90s = %v, want %v", got, want)
		}
	})
}

// A 429 shows the limit the server names and how long to wait, and the CLI
// sends the request once: it never retries a rate limit on its own.
func TestRateLimitedShowsServerMessageAndWait(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Retry-After", "42")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error": "Rate limit exceeded: personal access tokens are limited to 2500 requests per hour",
			"code":  "RATELIMITED",
		})
	}))
	defer srv.Close()

	client := NewAPIClient(srv.URL, "ws-1", "mul_test")
	err := client.GetJSON(context.Background(), "/api/issues", &struct{}{})
	if requests.Load() != 1 {
		t.Fatalf("sent %d requests, want one", requests.Load())
	}

	withLang(t, "en_US.UTF-8")
	if got := FormatError(err, false); got != "Rate limit exceeded: personal access tokens are limited to 2500 requests per hour (you can retry in 42 seconds)" {
		t.Errorf("FormatError = %q", got)
	}
	withLang(t, "zh_CN.UTF-8")
	if got := FormatError(err, false); !strings.Contains(got, "2500 requests per hour") || !strings.Contains(got, "42 秒后可重试") {
		t.Errorf("FormatError zh = %q", got)
	}
}
