package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	githubStarRelayStoreRetention = 60 * time.Second
	githubStarRelayClaimTimeout   = 4 * time.Second
	githubStarRelayRunTimeout     = 16 * time.Second
	githubStarRelayWaitTimeout    = 20 * time.Second
)

type GithubStarRelayStatus string

const (
	GithubStarRelayPending   GithubStarRelayStatus = "pending"
	GithubStarRelayRunning   GithubStarRelayStatus = "running"
	GithubStarRelayCompleted GithubStarRelayStatus = "completed"
	GithubStarRelayFailed    GithubStarRelayStatus = "failed"
)

// GithubStarRelayRequest represents one server-mediated check or star request
// scoped strictly to a single user and one of their own online local runtimes.
type GithubStarRelayRequest struct {
	ID         string                `json:"id"`
	UserID     string                `json:"user_id"`
	RuntimeID  string                `json:"runtime_id"`
	Action     string                `json:"action"`
	Status     GithubStarRelayStatus `json:"status"`
	StarStatus string                `json:"star_status,omitempty"`
	OK         bool                  `json:"ok,omitempty"`
	CreatedAt  time.Time             `json:"created_at"`
	UpdatedAt  time.Time             `json:"updated_at"`
}

// GithubStarRelayStore coordinates pending/completed GitHub star relay requests
// across API nodes. Single-node deployments use InMemoryGithubStarRelayStore;
// multi-node deployments use RedisGithubStarRelayStore.
type GithubStarRelayStore interface {
	Create(ctx context.Context, userID, runtimeID, action string) (*GithubStarRelayRequest, error)
	Get(ctx context.Context, id string) (*GithubStarRelayRequest, error)
	PopPending(ctx context.Context, runtimeID string) (*GithubStarRelayRequest, error)
	Complete(ctx context.Context, id, runtimeID, starStatus string, ok bool) error
	Wait(ctx context.Context, id string) (*GithubStarRelayRequest, error)
}

// InMemoryGithubStarRelayStore is the single-node implementation with instant
// channel notification for waiting HTTP callers.
type InMemoryGithubStarRelayStore struct {
	mu       sync.Mutex
	requests map[string]*GithubStarRelayRequest
	waiters  map[string][]chan struct{}
	now      func() time.Time
}

func NewInMemoryGithubStarRelayStore() *InMemoryGithubStarRelayStore {
	return &InMemoryGithubStarRelayStore{
		requests: make(map[string]*GithubStarRelayRequest),
		waiters:  make(map[string][]chan struct{}),
		now:      time.Now,
	}
}

func (s *InMemoryGithubStarRelayStore) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *InMemoryGithubStarRelayStore) Create(_ context.Context, userID, runtimeID, action string) (*GithubStarRelayRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.currentTime()
	for id, existing := range s.requests {
		if now.Sub(existing.CreatedAt) > githubStarRelayStoreRetention {
			delete(s.requests, id)
			delete(s.waiters, id)
		}
	}

	req := &GithubStarRelayRequest{
		ID:        randomID(),
		UserID:    userID,
		RuntimeID: runtimeID,
		Action:    action,
		Status:    GithubStarRelayPending,
		CreatedAt: now,
		UpdatedAt: now,
	}
	s.requests[req.ID] = req
	cp := *req
	return &cp, nil
}

func (s *InMemoryGithubStarRelayStore) Get(_ context.Context, id string) (*GithubStarRelayRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	req, ok := s.requests[id]
	if !ok {
		return nil, nil
	}
	applyGithubStarRelayTimeout(req, s.currentTime())
	cp := *req
	return &cp, nil
}

func (s *InMemoryGithubStarRelayStore) PopPending(_ context.Context, runtimeID string) (*GithubStarRelayRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.currentTime()
	var oldest *GithubStarRelayRequest
	for _, req := range s.requests {
		if req.RuntimeID != runtimeID {
			continue
		}
		applyGithubStarRelayTimeout(req, now)
		if req.Status != GithubStarRelayPending {
			continue
		}
		if oldest == nil || req.CreatedAt.Before(oldest.CreatedAt) {
			oldest = req
		}
	}
	if oldest == nil {
		return nil, nil
	}
	oldest.Status = GithubStarRelayRunning
	oldest.UpdatedAt = now
	cp := *oldest
	waiters := s.waiters[oldest.ID]
	delete(s.waiters, oldest.ID)
	for _, ch := range waiters {
		close(ch)
	}
	return &cp, nil
}

func (s *InMemoryGithubStarRelayStore) Complete(_ context.Context, id, runtimeID, starStatus string, ok bool) error {
	s.mu.Lock()
	req, exists := s.requests[id]
	if !exists || req.RuntimeID != runtimeID {
		s.mu.Unlock()
		return nil
	}
	if req.Status == GithubStarRelayCompleted || req.Status == GithubStarRelayFailed {
		s.mu.Unlock()
		return nil
	}
	req.Status = GithubStarRelayCompleted
	req.StarStatus = starStatus
	req.OK = ok
	req.UpdatedAt = s.currentTime()
	waiters := s.waiters[id]
	delete(s.waiters, id)
	s.mu.Unlock()

	for _, ch := range waiters {
		close(ch)
	}
	return nil
}

func (s *InMemoryGithubStarRelayStore) Wait(ctx context.Context, id string) (*GithubStarRelayRequest, error) {
	for {
		s.mu.Lock()
		req, exists := s.requests[id]
		if !exists {
			s.mu.Unlock()
			return nil, nil
		}
		now := s.currentTime()
		applyGithubStarRelayTimeout(req, now)
		if req.Status == GithubStarRelayCompleted || req.Status == GithubStarRelayFailed {
			cp := *req
			s.mu.Unlock()
			return &cp, nil
		}
		remaining := githubStarRelayRunTimeout - now.Sub(req.UpdatedAt)
		if req.Status == GithubStarRelayPending {
			remaining = githubStarRelayClaimTimeout - now.Sub(req.CreatedAt)
		}
		if remaining <= 0 {
			remaining = time.Millisecond
		}
		ch := make(chan struct{})
		s.waiters[id] = append(s.waiters[id], ch)
		s.mu.Unlock()

		timer := time.NewTimer(remaining)
		select {
		case <-ch:
			timer.Stop()
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			s.mu.Lock()
			list := s.waiters[id]
			for i, w := range list {
				if w == ch {
					s.waiters[id] = append(list[:i], list[i+1:]...)
					break
				}
			}
			s.mu.Unlock()
			return nil, ctx.Err()
		}
	}
}

func applyGithubStarRelayTimeout(req *GithubStarRelayRequest, now time.Time) bool {
	if req == nil {
		return false
	}
	if req.Status == GithubStarRelayPending && now.Sub(req.CreatedAt) > githubStarRelayClaimTimeout {
		req.Status = GithubStarRelayFailed
		req.UpdatedAt = now
		return true
	}
	if req.Status == GithubStarRelayRunning && now.Sub(req.UpdatedAt) > githubStarRelayRunTimeout {
		req.Status = GithubStarRelayFailed
		req.UpdatedAt = now
		return true
	}
	return false
}

func runtimeSupportsGithubStar(metadata []byte) bool {
	if len(metadata) == 0 {
		return false
	}
	var m struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(metadata, &m); err != nil {
		return false
	}
	return slices.Contains(m.Capabilities, protocol.DaemonCapabilityGithubStarV1)
}

func isValidGithubStarStatus(status string) bool {
	return status == protocol.GithubStarStatusStarred ||
		status == protocol.GithubStarStatusNotStarred ||
		status == protocol.GithubStarStatusUnavailable
}

// selectPersonalLocalGithubStarRuntime returns the caller's most recently active
// online personal local runtime that advertises github-star-v1. Returns "" when
// none is available (never falls back to cloud runtimes or another user's daemon).
func (h *Handler) selectPersonalLocalGithubStarRuntime(r *http.Request, userID string) (string, error) {
	rows, err := h.Queries.ListOnlinePersonalLocalRuntimes(r.Context(), parseUUID(userID))
	if err != nil {
		return "", err
	}
	for _, rt := range rows {
		if rt.RuntimeMode != "local" || rt.Status != "online" {
			continue
		}
		if !rt.OwnerID.Valid || uuidToString(rt.OwnerID) != userID {
			continue
		}
		if patBoundToOtherWorkspace(r, uuidToString(rt.WorkspaceID)) {
			continue
		}
		if !runtimeSupportsGithubStar(rt.Metadata) {
			continue
		}
		return uuidToString(rt.ID), nil
	}
	return "", nil
}

// CheckStarPromptGithubStar handles POST /api/me/star-prompt/github-star/check.
// Relays a hardcoded multica-ai/multica star check to the signed-in user's own
// online local daemon. Degrades cleanly to {"status":"unavailable"} when no
// eligible personal local daemon is online or the probe times out.
func (h *Handler) CheckStarPromptGithubStar(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	if h.GithubStarRelayStore == nil {
		writeJSON(w, http.StatusOK, map[string]string{"status": protocol.GithubStarStatusUnavailable})
		return
	}
	runtimeID, err := h.selectPersonalLocalGithubStarRuntime(r, userID)
	if err != nil {
		slog.Warn("github-star relay runtime lookup failed", append(logger.RequestAttrs(r), "error", err)...)
		writeJSON(w, http.StatusOK, map[string]string{"status": protocol.GithubStarStatusUnavailable})
		return
	}
	if runtimeID == "" {
		writeJSON(w, http.StatusOK, map[string]string{"status": protocol.GithubStarStatusUnavailable})
		return
	}

	req, err := h.GithubStarRelayStore.Create(r.Context(), userID, runtimeID, protocol.GithubStarActionCheck)
	if err != nil {
		slog.Warn("github-star relay enqueue failed", append(logger.RequestAttrs(r), "error", err)...)
		writeJSON(w, http.StatusOK, map[string]string{"status": protocol.GithubStarStatusUnavailable})
		return
	}
	h.requestDaemonPendingWork(runtimeID, protocol.PendingWorkKindGithubStar)

	waitCtx, cancel := context.WithTimeout(r.Context(), githubStarRelayWaitTimeout)
	defer cancel()
	done, err := h.GithubStarRelayStore.Wait(waitCtx, req.ID)
	if err != nil || done == nil || done.Status != GithubStarRelayCompleted || !isValidGithubStarStatus(done.StarStatus) {
		writeJSON(w, http.StatusOK, map[string]string{"status": protocol.GithubStarStatusUnavailable})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": done.StarStatus})
}

// StarStarPromptGithubStar handles POST /api/me/star-prompt/github-star/star.
// Relays a hardcoded multica-ai/multica 1-click star to the signed-in user's
// own online local daemon. Returns {"ok":false} whenever no personal local
// daemon is eligible or starring fails so the client falls back cleanly in place.
func (h *Handler) StarStarPromptGithubStar(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	if h.GithubStarRelayStore == nil {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": false})
		return
	}
	runtimeID, err := h.selectPersonalLocalGithubStarRuntime(r, userID)
	if err != nil {
		slog.Warn("github-star relay runtime lookup failed", append(logger.RequestAttrs(r), "error", err)...)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": false})
		return
	}
	if runtimeID == "" {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": false})
		return
	}

	req, err := h.GithubStarRelayStore.Create(r.Context(), userID, runtimeID, protocol.GithubStarActionStar)
	if err != nil {
		slog.Warn("github-star relay enqueue failed", append(logger.RequestAttrs(r), "error", err)...)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": false})
		return
	}
	h.requestDaemonPendingWork(runtimeID, protocol.PendingWorkKindGithubStar)

	waitCtx, cancel := context.WithTimeout(r.Context(), githubStarRelayWaitTimeout)
	defer cancel()
	done, err := h.GithubStarRelayStore.Wait(waitCtx, req.ID)
	if err != nil || done == nil || done.Status != GithubStarRelayCompleted || !done.OK {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": false})
		return
	}
	// Idempotently retire the prompt server-side on confirmed star so closing
	// the browser tab immediately after clicking cannot drop confirmation.
	if _, markErr := h.Queries.MarkStarPromptStarred(r.Context(), parseUUID(userID)); markErr != nil {
		slog.Warn("github-star relay failed to persist star_prompt_starred_at", append(logger.RequestAttrs(r), "error", markErr)...)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ClaimDaemonGithubStarRequest handles POST /api/daemon/runtimes/{runtimeId}/github-star/claim.
// Strictly enforces that only a local runtime owned by the request's user may
// claim a queued GitHub star request.
func (h *Handler) ClaimDaemonGithubStarRequest(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	rt, ok := h.requireDaemonRuntimeAccess(w, r, runtimeID)
	if !ok {
		return
	}
	if rt.RuntimeMode != "local" || !rt.OwnerID.Valid {
		writeError(w, http.StatusForbidden, "github star relay is restricted to personal local runtimes")
		return
	}
	if h.GithubStarRelayStore == nil {
		writeJSON(w, http.StatusOK, protocol.DaemonGithubStarClaimResponse{})
		return
	}

	ownerID := uuidToString(rt.OwnerID)
	rtID := uuidToString(rt.ID)
	req, err := h.GithubStarRelayStore.PopPending(r.Context(), rtID)
	if err != nil {
		slog.Warn("github-star claim failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to claim github star request")
		return
	}
	if req == nil || req.UserID != ownerID {
		writeJSON(w, http.StatusOK, protocol.DaemonGithubStarClaimResponse{})
		return
	}
	writeJSON(w, http.StatusOK, protocol.DaemonGithubStarClaimResponse{
		Request: &protocol.DaemonGithubStarRequest{
			RequestID: req.ID,
			Action:    req.Action,
		},
	})
}

// CompleteDaemonGithubStarRequest handles POST /api/daemon/runtimes/{runtimeId}/github-star/{requestId}/complete.
func (h *Handler) CompleteDaemonGithubStarRequest(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	rt, ok := h.requireDaemonRuntimeAccess(w, r, runtimeID)
	if !ok {
		return
	}
	if rt.RuntimeMode != "local" || !rt.OwnerID.Valid {
		writeError(w, http.StatusForbidden, "github star relay is restricted to personal local runtimes")
		return
	}
	if h.GithubStarRelayStore == nil {
		writeError(w, http.StatusNotFound, "request not found")
		return
	}
	requestID := strings.TrimSpace(chi.URLParam(r, "requestId"))
	if requestID == "" {
		writeError(w, http.StatusBadRequest, "request_id is required")
		return
	}

	var body protocol.DaemonGithubStarResultRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	rtID := uuidToString(rt.ID)
	ownerID := uuidToString(rt.OwnerID)
	existing, err := h.GithubStarRelayStore.Get(r.Context(), requestID)
	if err != nil {
		slog.Warn("github-star load request failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load github star request")
		return
	}
	if existing == nil || existing.RuntimeID != rtID || existing.UserID != ownerID {
		writeError(w, http.StatusNotFound, "request not found")
		return
	}

	starStatus := ""
	starOK := false
	switch existing.Action {
	case protocol.GithubStarActionCheck:
		if isValidGithubStarStatus(body.Status) {
			starStatus = body.Status
		} else {
			starStatus = protocol.GithubStarStatusUnavailable
		}
	case protocol.GithubStarActionStar:
		starOK = body.OK
	default:
		writeError(w, http.StatusBadRequest, "unsupported action")
		return
	}

	if err := h.GithubStarRelayStore.Complete(r.Context(), requestID, rtID, starStatus, starOK); err != nil {
		slog.Warn("github-star complete failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to complete github star request")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
