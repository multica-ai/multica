package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteCollabStoreDecodeError(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want int
	}{
		{"body limit", &http.MaxBytesError{Limit: 32}, http.StatusRequestEntityTooLarge},
		{"wrapped body limit", fmt.Errorf("decode: %w", &http.MaxBytesError{Limit: 32}), http.StatusRequestEntityTooLarge},
		{"malformed JSON", &json.SyntaxError{}, http.StatusBadRequest},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeCollabStoreDecodeError(w, tt.err)
			if w.Code != tt.want {
				t.Fatalf("status = %d, want %d; body = %s", w.Code, tt.want, w.Body)
			}
		})
	}
}

// Both collab store endpoints decode the body before touching the database,
// so an empty Handler is enough to check how the body limit is reported.
func TestCollabStoreBodyErrors(t *testing.T) {
	h := &Handler{}
	oversized := `{"content":"` + strings.Repeat("a", docCollabBodyMaxBytes) + `"}`
	for _, endpoint := range []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"doc", h.StoreCollabDoc},
		{"issue", h.StoreCollabIssue},
	} {
		for _, tt := range []struct {
			name string
			body string
			want int
		}{
			{"over the body limit", oversized, http.StatusRequestEntityTooLarge},
			{"malformed JSON", `{"content":`, http.StatusBadRequest},
		} {
			t.Run(endpoint.name+"/"+tt.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tt.body))
				req = withURLParam(req, "id", "00000000-0000-0000-0000-000000000001")
				w := httptest.NewRecorder()
				endpoint.handler(w, req)
				if w.Code != tt.want {
					t.Fatalf("status = %d, want %d; body = %s", w.Code, tt.want, w.Body)
				}
			})
		}
	}
}
