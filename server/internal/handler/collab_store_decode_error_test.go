package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
