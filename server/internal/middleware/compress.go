package middleware

import (
	"bufio"
	"compress/gzip"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
)

const minCompressBytes = 512

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

// Compress provides lightweight streaming gzip compression for JSON and text
// API responses >= 512 bytes when the client advertises gzip support.
// WebSocket upgrades, SSE streams, and binary/pre-compressed responses are
// passed through untouched.
func Compress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !acceptsGzip(r) || isUpgradeOrStream(r) {
			next.ServeHTTP(w, r)
			return
		}

		gw := &gzipResponseWriter{
			ResponseWriter: w,
			statusCode:     http.StatusOK,
		}
		defer gw.finish()
		next.ServeHTTP(gw, r)
	})
}

func acceptsGzip(r *http.Request) bool {
	if r.Method == http.MethodHead {
		return false
	}
	ae := r.Header.Get("Accept-Encoding")
	if ae == "" {
		return false
	}
	for _, part := range strings.Split(ae, ",") {
		enc := strings.TrimSpace(part)
		if enc == "gzip" || strings.HasPrefix(enc, "gzip;") {
			if strings.Contains(enc, "q=0") && !strings.Contains(enc, "q=0.") {
				return false
			}
			return true
		}
	}
	return false
}

func isUpgradeOrStream(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return true
	}
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		return true
	}
	return false
}

func isCompressibleContentType(ct string) bool {
	if ct == "" {
		return true
	}
	lower := strings.ToLower(ct)
	return strings.HasPrefix(lower, "application/json") ||
		strings.HasPrefix(lower, "text/") ||
		strings.HasPrefix(lower, "application/javascript") ||
		strings.HasPrefix(lower, "application/xml") ||
		strings.HasPrefix(lower, "image/svg+xml")
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	buf         []byte
	statusCode  int
	wroteHeader bool
	decided     bool
	compressing bool
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.statusCode = code
	g.wroteHeader = true
	// Empty/no-body responses must not be compressed.
	if code == http.StatusNoContent || code == http.StatusNotModified || (code >= 100 && code < 200) {
		g.decided = true
		g.compressing = false
		g.ResponseWriter.WriteHeader(code)
	}
}

func (g *gzipResponseWriter) decide(chunk []byte) {
	g.decided = true
	h := g.ResponseWriter.Header()
	if h.Get("Content-Encoding") != "" || !isCompressibleContentType(h.Get("Content-Type")) {
		g.compressing = false
		g.ResponseWriter.WriteHeader(g.statusCode)
		return
	}
	// If body is large enough, enable gzip.
	if len(g.buf)+len(chunk) >= minCompressBytes {
		g.compressing = true
		h.Del("Content-Length")
		h.Set("Content-Encoding", "gzip")
		h.Add("Vary", "Accept-Encoding")
		g.ResponseWriter.WriteHeader(g.statusCode)
		gz := gzipWriterPool.Get().(*gzip.Writer)
		gz.Reset(g.ResponseWriter)
		g.gz = gz
		if len(g.buf) > 0 {
			_, _ = g.gz.Write(g.buf)
			g.buf = nil
		}
		return
	}
	// Keep buffering until we reach minCompressBytes or finish().
	g.decided = false
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.wroteHeader = true
	}
	if !g.decided {
		g.decide(p)
		if !g.decided {
			g.buf = append(g.buf, p...)
			return len(p), nil
		}
	}
	if g.compressing {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipResponseWriter) finish() {
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		gzipWriterPool.Put(g.gz)
		g.gz = nil
		return
	}
	if !g.decided && (len(g.buf) > 0 || g.wroteHeader) {
		g.decided = true
		g.ResponseWriter.WriteHeader(g.statusCode)
		if len(g.buf) > 0 {
			_, _ = g.ResponseWriter.Write(g.buf)
			g.buf = nil
		}
	}
}

func (g *gzipResponseWriter) Flush() {
	if !g.decided && len(g.buf) > 0 {
		g.decided = true
		g.compressing = false
		g.ResponseWriter.WriteHeader(g.statusCode)
		_, _ = g.ResponseWriter.Write(g.buf)
		g.buf = nil
	}
	if g.gz != nil {
		_ = g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := g.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}
