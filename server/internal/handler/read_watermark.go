package handler

import (
	"net/http"
	"strconv"
	"time"

	"github.com/multica-ai/multica/server/internal/dbreader"
)

const (
	// HeaderWriteAt is the server time, in Unix milliseconds, at which the
	// response to a request that may write was sent. Handlers respond after
	// their transaction commits, so the write is committed by then.
	HeaderWriteAt = "X-Multica-Write-At"
	// HeaderReadAfter is the newest HeaderWriteAt or realtime event "ts" the
	// client has seen: its read watermark (dbreader.WatermarkGate).
	HeaderReadAfter = "X-Multica-Read-After"
)

// ReadWatermarkHeaders hands the request's watermark to the reads it makes and
// stamps the response of every request that may write.
func ReadWatermarkHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if values := r.Header.Values(HeaderReadAfter); len(values) > 0 {
			r = r.WithContext(dbreader.WithReadAfter(r.Context(), values[0]))
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
		default:
			next.ServeHTTP(&writeStampWriter{ResponseWriter: w}, r)
		}
	})
}

// writeStampWriter sets HeaderWriteAt when the handler starts its response.
type writeStampWriter struct {
	http.ResponseWriter
	stamped bool
}

func (w *writeStampWriter) stamp() {
	if w.stamped {
		return
	}
	w.stamped = true
	w.Header().Set(HeaderWriteAt, strconv.FormatInt(time.Now().UnixMilli(), 10))
}

func (w *writeStampWriter) WriteHeader(code int) {
	w.stamp()
	w.ResponseWriter.WriteHeader(code)
}

func (w *writeStampWriter) Write(b []byte) (int, error) {
	w.stamp()
	return w.ResponseWriter.Write(b)
}

// Flush stamps before a streamed response's headers go out.
func (w *writeStampWriter) Flush() {
	w.stamp()
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *writeStampWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
