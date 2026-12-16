package handler

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/wakeupcallback"
)

// DeliverWakeupCallback is POST /api/wakeups/callback: something outside an
// agent run (a command the daemon supervised, a CI step, a hook) reports that
// the work a wakeup waits for has ended, and the wakeup fires with that
// outcome.
//
// The credential is the rule's single-use bearer token in the Authorization
// header, never in the URL. Workspace and rule come from the token, never
// from the request. Status codes:
//
//	202 delivered; the rule wakes its agent
//	400 the body is not a valid outcome
//	401 no bearer token
//	404 no callback has this token
//	409 the token was already used (a replay)
//	410 the wakeup has ended (fired, past its deadline, turned off or deleted)
func (h *Handler) DeliverWakeupCallback(w http.ResponseWriter, r *http.Request) {
	ip := h.clientIPForRateLimit(r)
	if ip != "" && h.WebhookAbsoluteIPRateLimiter != nil && !h.WebhookAbsoluteIPRateLimiter.Allow(r.Context(), ip) {
		writeWebhookRateLimit(w, r, h.WebhookAbsoluteIPRateLimiter, ip, "absolute_ip", h.Metrics)
		return
	}
	if ip != "" && h.WebhookIPRateLimiter != nil && !slidingWindowLimiterCheck(r.Context(), h.WebhookIPRateLimiter, ip) {
		writeWebhookRateLimit(w, r, h.WebhookIPRateLimiter, ip, "bad_credential_ip", h.Metrics)
		return
	}
	// A bad credential counts against the caller's address, as for autopilot
	// webhooks, so tokens cannot be guessed at speed.
	badCredential := func(status int, msg string) {
		if ip != "" && h.WebhookIPRateLimiter != nil {
			h.WebhookIPRateLimiter.Allow(r.Context(), ip)
		}
		writeError(w, status, msg)
	}
	token, ok := strings.CutPrefix(r.Header.Get(wakeupcallback.TokenHeader), "Bearer ")
	token = strings.TrimSpace(token)
	if !ok || token == "" {
		badCredential(http.StatusUnauthorized, "a wakeup callback needs its token as a Bearer credential in the Authorization header")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, wakeupcallback.MaxBodyBytes))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload too large")
			return
		}
		writeError(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	outcome, err := wakeupcallback.Parse(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	svc := service.WakeupCallbackService{Tasks: h.TaskService}
	delivery, err := svc.Deliver(r.Context(), token, outcome)
	switch {
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]any{"status": "delivered", "wakeup_kind": delivery.WakeupKind, "wakeup_id": delivery.WakeupID})
	case errors.Is(err, service.ErrWakeupCallbackNotFound):
		badCredential(http.StatusNotFound, "wakeup callback not found")
	case errors.Is(err, service.ErrWakeupCallbackUsed):
		badCredential(http.StatusConflict, "this wakeup callback was already used; callbacks are single-use")
	case errors.Is(err, service.ErrWakeupCallbackEnded):
		badCredential(http.StatusGone, "the wakeup this callback belongs to has ended, which expires its callback")
	default:
		slog.Error("wakeup callback: delivery failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}
