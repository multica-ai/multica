package main

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"

	"github.com/multica-ai/multica/server/internal/handler"
)

const (
	// defaultCollabCallbackAddr is where the collaboration service reaches
	// the API (its MULTICA_API_URL). Deployments keep it off their ingress.
	defaultCollabCallbackAddr = ":8096"
	// defaultCollabMaxSocketsPerClient caps the live-editing sockets one
	// client address holds open at once. A tab uses one socket for all its
	// docs; the cap leaves room for an office behind one NAT address.
	defaultCollabMaxSocketsPerClient = 100
)

// collabCallbackAddr is the listen address for the collaboration service's
// callbacks: COLLAB_CALLBACK_ADDR, a bare port meaning every interface.
func collabCallbackAddr(raw string) string {
	raw = strings.TrimSpace(raw)
	switch {
	case raw == "":
		return defaultCollabCallbackAddr
	case !strings.Contains(raw, ":"):
		return ":" + raw
	}
	return raw
}

// collabCallbackRouter serves the endpoints the collaboration service calls
// to load and store live documents. They read and write any workspace's docs
// with nothing but the shared secret, so they have a listener of their own
// that deployments do not route public traffic to, instead of sharing the
// public router.
func collabCallbackRouter(h *handler.Handler) http.Handler {
	r := chi.NewRouter()
	r.Use(chimw.RequestID)
	r.Use(chimw.Recoverer)
	r.Route("/internal/collab/docs/{id}", func(r chi.Router) {
		r.Use(h.RequireCollabSecret)
		r.Get("/", h.GetCollabDoc)
		r.Post("/store", h.StoreCollabDoc)
	})
	r.Route("/internal/collab/issues/{id}", func(r chi.Router) {
		r.Use(h.RequireCollabSecret)
		r.Get("/", h.GetCollabIssue)
		r.Post("/store", h.StoreCollabIssue)
	})
	return r
}

// newCollabCallbackServer is nil when live editing is off.
func newCollabCallbackServer(h *handler.Handler, addr string) *http.Server {
	if h.Collab == nil {
		return nil
	}
	return &http.Server{
		Addr:              collabCallbackAddr(addr),
		Handler:           collabCallbackRouter(h),
		ReadHeaderTimeout: 5 * time.Second,
		// A store carries the doc and its Yjs state: up to 16 MB.
		ReadTimeout:  60 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}
}
