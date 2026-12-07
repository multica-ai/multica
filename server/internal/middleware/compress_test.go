package middleware

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompressGzipLargeJSONAndSkipSmall(t *testing.T) {
	largeBody := `{"data":"` + strings.Repeat("multica-performance-test-", 80) + `"}`
	h := Compress(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/small" {
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		_, _ = w.Write([]byte(largeBody))
	}))

	// Large JSON with Accept-Encoding: gzip -> compressed
	req := httptest.NewRequest(http.MethodGet, "/large", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip Content-Encoding, got %q", rec.Header().Get("Content-Encoding"))
	}
	if rec.Body.Len() >= len(largeBody)/2 {
		t.Fatalf("expected strong compression, got %d vs %d", rec.Body.Len(), len(largeBody))
	}
	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	decoded, _ := io.ReadAll(gr)
	if string(decoded) != largeBody {
		t.Fatalf("decoded mismatch")
	}

	// Small JSON -> left uncompressed
	req2 := httptest.NewRequest(http.MethodGet, "/small", nil)
	req2.Header.Set("Accept-Encoding", "gzip")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Header().Get("Content-Encoding") != "" {
		t.Fatalf("small body should not be gzipped")
	}
	if rec2.Body.String() != `{"ok":true}` {
		t.Fatalf("unexpected small body: %q", rec2.Body.String())
	}
}
