package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkspaceContextHeaderHelpersContract(t *testing.T) {
	withLang(t, "en_US.UTF-8")
	t.Setenv("MULTICA_DEBUG", "")
	for _, helper := range []string{"get_headers", "post_headers", "post_raw"} {
		for _, status := range []int{200, 401, 403, 404, 429, 503} {
			t.Run(fmt.Sprintf("%s/%d", helper, status), func(t *testing.T) {
				calls, requestID := 0, ""
				payload := []byte(`{"ok":true}`)
				if helper == "post_raw" && status == 200 {
					payload = []byte{0, 1, 255, 'z'}
				}
				if status >= 400 {
					payload = bytes.Repeat([]byte("e"), maxErrorBodyBytes+1)
				}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					wantMethod := http.MethodPost
					if helper == "get_headers" {
						wantMethod = http.MethodGet
					}
					if r.Method != wantMethod || r.Header.Get("Authorization") != "Bearer mat_synthetic" || r.Header.Get("X-Workspace-ID") != "synthetic-workspace" {
						t.Errorf("request contract changed: %s %v", r.Method, r.Header)
					}
					if helper != "post_raw" && r.Header.Get("Idempotency-Key") != "synthetic-key" {
						t.Error("idempotency header lost")
					}
					if helper == "post_raw" {
						b, _ := io.ReadAll(r.Body)
						if string(b) != "{}" {
							t.Errorf("nil raw request body=%q", b)
						}
					}
					requestID = r.Header.Get("X-Request-ID")
					w.Header().Set("Idempotent-Replayed", "true")
					w.Header().Set("Retry-After", "17")
					w.WriteHeader(status)
					_, _ = w.Write(payload)
				}))
				defer srv.Close()
				c := NewAPIClient(srv.URL, "synthetic-workspace", "mat_synthetic")
				c.InvocationContext = &InvocationContext{Profile: "fixture"}
				var headers http.Header
				var err error
				var raw []byte
				var out struct {
					OK bool `json:"ok"`
				}
				switch helper {
				case "get_headers":
					headers, err = c.GetJSONWithRequestHeaders(t.Context(), "/api/issues/synthetic", map[string]string{"Idempotency-Key": "synthetic-key"}, &out)
				case "post_headers":
					headers, err = c.PostJSONWithHeaders(t.Context(), "/api/issues/synthetic", nil, map[string]string{"Idempotency-Key": "synthetic-key"}, &out)
				case "post_raw":
					raw, headers, err = c.PostJSONRaw(t.Context(), "/api/squads/synthetic/export", nil)
				}
				if calls != 1 {
					t.Fatalf("request count=%d", calls)
				}
				if status == 200 {
					if err != nil || headers.Get("Idempotent-Replayed") != "true" {
						t.Fatalf("success headers lost: %v %v", headers, err)
					}
					if helper == "post_raw" {
						if !bytes.Equal(raw, payload) {
							t.Fatalf("raw bytes changed: %v", raw)
						}
					} else if !out.OK {
						t.Fatal("JSON payload lost")
					}
					return
				}
				var he *HTTPError
				if !errors.As(err, &he) || he.StatusCode != status || !he.TaskScoped || he.RetryAfter != 17 || len(he.Body) != maxErrorBodyBytes {
					t.Fatalf("HTTP error fields changed: %#v, %v", he, err)
				}
				if headers != nil || raw != nil {
					t.Fatalf("error return contract changed: %v %v", headers, raw)
				}
				if helper != "post_raw" && (requestID == "" || he.requestID != requestID) {
					t.Fatal("final request ID lost")
				}
				for _, locale := range []string{"en_US.UTF-8", "zh_CN.UTF-8"} {
					t.Setenv("LC_ALL", locale)
					msg := FormatError(err, false)
					if strings.Contains(msg, "server=") != (status == 404) {
						t.Fatalf("incorrect context: %s", msg)
					}
					if status == 429 && !strings.Contains(msg, "17") {
						t.Fatal("retry delay lost")
					}
					if helper != "post_raw" && (status == 401 || status == 403 || status == 503) && !strings.Contains(msg, "request_id="+requestID) {
						t.Fatal("request ID diagnostic lost")
					}
					wantCustom := "command guidance"
					if helper != "post_raw" && (status == 401 || status == 403 || status == 503) {
						wantCustom += fmt.Sprintf(" (HTTP %d, request_id=%s)", status, requestID)
					}
					if got := FormatError(WithUserMessage("command guidance", err), false); got != wantCustom {
						t.Fatalf("user message precedence changed: %s", got)
					}
				}
			})
		}
	}
}
