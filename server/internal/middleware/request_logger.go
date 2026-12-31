package middleware

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	chimw "github.com/go-chi/chi/v5/middleware"

	"github.com/multica-ai/multica/server/internal/querycancel"
)

// webhookTriggerIDKeyType is unexported so foreign packages cannot collide on
// the context key — they go through SetWebhookTriggerID instead.
type webhookTriggerIDKeyType struct{}

var webhookTriggerIDKey = webhookTriggerIDKeyType{}

// SetWebhookTriggerID stashes the resolved trigger ID on the request context
// so the request logger can include it in the audit line without revealing
// the bearer token in the URL path. Called by the webhook handler right after
// the trigger row is looked up.
//
// Mutates `*r` in place so the wrapping middleware (which is still holding the
// original `*http.Request`) reads the value back out of context after
// ServeHTTP returns. Reassigning a local `r` variable would not propagate the
// new context back up to the caller, which is the trap a previous version of
// this helper fell into.
func SetWebhookTriggerID(r *http.Request, triggerID string) {
	if triggerID == "" {
		return
	}
	*r = *r.WithContext(context.WithValue(r.Context(), webhookTriggerIDKey, triggerID))
}

// webhookTriggerIDFromContext returns the trigger ID stashed by
// SetWebhookTriggerID, or "" when none was set.
func webhookTriggerIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(webhookTriggerIDKey).(string)
	return v
}

// credentialPathPrefixes are the routes whose next path segment IS a bearer
// credential, so the logger must redact it (see redactCredentialPath): the
// webhook ingress token and the invite code of a share link preview.
var credentialPathPrefixes = []string{
	"/api/webhooks/autopilots/",
	"/api/share-links/",
}

// shareLinkJoinPath shares the preview's prefix but carries the code in its
// body.
const shareLinkJoinPath = "/api/share-links/join"

// redactCredentialPath returns a logger-safe version of a request path. The
// segment after a credential prefix is replaced with "[redacted]"; every
// other path passes through untouched.
//
// Why this exists: r.URL.Path for a successful webhook delivery is
// "/api/webhooks/autopilots/awt_<32-byte-base64>", and the token is the
// only credential gating the route. Without redaction, every successful
// delivery prints a replayable URL into the structured log stream.
func redactCredentialPath(path string) string {
	if path == shareLinkJoinPath {
		return path
	}
	for _, prefix := range credentialPathPrefixes {
		rest, ok := strings.CutPrefix(path, prefix)
		if !ok || rest == "" {
			continue
		}
		// Preserve any sub-path after the credential (currently none, but
		// defensive).
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			return prefix + "[redacted]" + rest[slash:]
		}
		return prefix + "[redacted]"
	}
	return path
}

// boundedBuffer captures up to Cap bytes from a stream then silently drops the
// rest. Used by RequestLogger so a large response body cannot blow up logger
// memory while we mirror just enough bytes to classify the response.
type boundedBuffer struct {
	buf bytes.Buffer
	cap int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	remain := b.cap - b.buf.Len()
	if remain <= 0 {
		return len(p), nil
	}
	if len(p) > remain {
		b.buf.Write(p[:remain])
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *boundedBuffer) Bytes() []byte { return b.buf.Bytes() }

// softNotFoundBodyCaptureLimit is the maximum number of body bytes the
// request logger inspects to decide whether a 404 is an expected stale-state
// signal (runtime/task deleted server-side). The JSON error envelope is small
// — 256 bytes is enough to see the "error" field — and the cap means an
// unbounded handler body cannot blow up logger memory.
const softNotFoundBodyCaptureLimit = 256

// softNotFoundMarkers are 404 response bodies the daemon emits routinely as
// part of normal lifecycle events: a runtime deleted from the UI, a task GC'd
// after an issue was removed, etc. Logging these at Warn turned production
// stderr into a flood whenever a runtime was deleted (see issue #2391). They
// stay machine-recognizable at Info, while genuine 4xx (wrong path, bad
// auth, real bugs) keep Warn.
var softNotFoundMarkers = []string{
	"runtime not found",
	"task not found",
}

// StatusClientClosedRequest identifies a request abandoned by its client. It is
// distinct from both a successful response and a server-side failure.
const StatusClientClosedRequest = 499

// TrackQueryCancellation attaches a querycancel marker to r unless one is
// already present, so the request logger and HTTP metrics can share it.
func TrackQueryCancellation(r *http.Request) *http.Request {
	ctx := r.Context()
	if tracked := querycancel.Track(ctx); tracked != ctx {
		return r.WithContext(tracked)
	}
	return r
}

// RecordedStatus returns the status the request logger and HTTP metrics
// record for a finished request. A 4xx/5xx written after a database call
// failed because the client went away is recorded as 499: the handler's error
// status describes the disconnect, not a server or client fault. Successful
// statuses are kept, so a download or write that completed still counts as
// one. r must have passed through TrackQueryCancellation.
func RecordedStatus(r *http.Request, status int) int {
	if status >= 400 && querycancel.Observed(r.Context()) {
		return StatusClientClosedRequest
	}
	return status
}

// RequestLogger is a structured HTTP request logger using slog.
// It replaces Chi's built-in chimw.Logger with colored, structured output.
func RequestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Skip the hot liveness endpoint to keep logs readable.
		if r.URL.Path == "/health" {
			next.ServeHTTP(w, r)
			return
		}

		r = TrackQueryCancellation(r)
		start := time.Now()
		ww := chimw.NewWrapResponseWriter(w, r.ProtoMajor)

		// Capture a small body prefix so 404s can be classified by content.
		// chimw.WrapResponseWriter exposes Tee for exactly this — the body
		// keeps flowing to the client; we mirror up to N bytes for inspection.
		bodyPrefix := &boundedBuffer{cap: softNotFoundBodyCaptureLimit}
		ww.Tee(bodyPrefix)

		next.ServeHTTP(ww, r)

		duration := time.Since(start)
		writtenStatus := ww.Status()
		status := RecordedStatus(r, writtenStatus)

		attrs := []any{
			"method", r.Method,
			"path", redactCredentialPath(r.URL.Path),
			"status", status,
			"duration", duration.Round(time.Microsecond).String(),
		}
		if status != writtenStatus {
			attrs = append(attrs, "original_status", writtenStatus)
		}
		if rid := chimw.GetReqID(r.Context()); rid != "" {
			attrs = append(attrs, "request_id", rid)
		}
		if uid := r.Header.Get("X-User-ID"); uid != "" {
			attrs = append(attrs, "user_id", uid)
		}
		if meta := RequestMetaFromContext(r.Context()); meta != nil {
			if meta.ClientIP.IsValid() {
				attrs = append(attrs, "client_ip", meta.ClientIP.String())
			}
			if p, ok := meta.Principal(); ok {
				attrs = append(attrs, "credential_type", string(p.CredentialType))
				if p.Client != "" {
					attrs = append(attrs, "session_client", p.Client)
				}
			}
		}
		if tid := webhookTriggerIDFromContext(r.Context()); tid != "" {
			attrs = append(attrs, "webhook_trigger_id", tid)
		}
		if platform, version, os := ClientMetadataFromContext(r.Context()); platform != "" || version != "" || os != "" {
			if platform != "" {
				attrs = append(attrs, "client_platform", platform)
			}
			if version != "" {
				attrs = append(attrs, "client_version", version)
			}
			if os != "" {
				attrs = append(attrs, "client_os", os)
			}
		}

		switch {
		case status >= 500:
			slog.Error("http request", attrs...)
		case status == StatusClientClosedRequest:
			slog.Info("http request", attrs...)
		case status == http.StatusNotFound && isSoftNotFound(bodyPrefix.Bytes()):
			// Lifecycle 404 — runtime/task was deleted server-side. The daemon
			// catches this exact body and triggers its own self-heal, so it is
			// neither noise nor a bug; logging at Info keeps the signal in
			// structured logs without flooding the warn channel.
			slog.Info("http request", attrs...)
		case status >= 400:
			slog.Warn("http request", attrs...)
		default:
			slog.Info("http request", attrs...)
		}
	})
}

// isSoftNotFound reports whether the captured response body matches one of
// the expected stale-state 404 signals listed in softNotFoundMarkers.
func isSoftNotFound(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	lower := strings.ToLower(string(body))
	for _, marker := range softNotFoundMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
