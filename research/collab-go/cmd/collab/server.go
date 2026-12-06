package main

import (
	"context"
	"errors"
	"log/slog"
	"runtime/metrics"
	"sync"
	"time"

	"github.com/Deln0r/ygo"
)

type Config struct {
	Port                     int
	Secret                   string
	APIURL                   string
	StoreDebounce            time.Duration
	StoreMaxDebounce         time.Duration
	MaxMessageBytes          int
	MaxConnectionsPerActor   int
	MaxDocumentsPerWorkspace int
	MaxHeapBytes             uint64
	CodecWorkers             int
	CodecCmd                 []string
	CodecDir                 string
	CodecTimeout             time.Duration
}

type revocation struct {
	req       RevalidateRequest
	notBefore time.Time
	until     time.Time
}

// Server holds the live documents. Its mutex only guards the room map and
// a few counters for a moment; loading, persisting and converting a
// document happen outside it.
type Server struct {
	cfg         Config
	api         *API
	codec       *CodecPool
	log         *slog.Logger
	mu          sync.Mutex
	rooms       map[string]*Room
	oversized   map[string]time.Time
	revocations []revocation
}

func NewServer(cfg Config, api *API, codec *CodecPool, log *slog.Logger) *Server {
	s := &Server{cfg: cfg, api: api, codec: codec, log: log, rooms: map[string]*Room{}, oversized: map[string]time.Time{}}
	go s.sweep()
	return s
}

// room returns the live room for name, loading it if needed. Concurrent
// callers share one load.
func (s *Server) room(ctx context.Context, name string) (*Room, error) {
	kind, id, ok := parseDocumentName(name)
	if !ok {
		return nil, errGone
	}
	for {
		s.mu.Lock()
		r := s.rooms[name]
		if r == nil {
			r = &Room{srv: s, name: name, kind: kind, id: id, ready: make(chan struct{}),
				conns: map[*Conn]struct{}{}, owners: map[uint64]*Conn{}, claims: map[*Conn]int{},
				contributors: map[string]Actor{}}
			s.rooms[name] = r
			s.mu.Unlock()
			r.loadErr = r.load(ctx)
			if r.loadErr != nil {
				s.mu.Lock()
				delete(s.rooms, name)
				s.mu.Unlock()
			}
			close(r.ready)
			return r, r.loadErr
		}
		s.mu.Unlock()
		select {
		case <-r.ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if r.loadErr != nil {
			return nil, r.loadErr
		}
		r.mu.Lock()
		unloaded := r.doc == nil
		r.mu.Unlock()
		if !unloaded {
			return r, nil
		}
		// Unloaded between the lookup and now: load afresh.
	}
}

// join adds a connection to its document's room.
func (s *Server) join(ctx context.Context, c *Conn) (*Room, error) {
	for {
		r, err := s.room(ctx, c.name)
		if err != nil {
			return nil, err
		}
		r.mu.Lock()
		if r.doc == nil {
			r.mu.Unlock()
			continue
		}
		if r.unloadTimer != nil {
			r.unloadTimer.Stop()
			r.unloadTimer = nil
		}
		r.conns[c] = struct{}{}
		r.mu.Unlock()
		c.mu.Lock()
		c.room = r
		c.mu.Unlock()
		return r, nil
	}
}

// pin keeps a room loaded during a server write.
func (s *Server) pin(ctx context.Context, name string) (*Room, error) {
	for {
		r, err := s.room(ctx, name)
		if err != nil {
			return nil, err
		}
		r.mu.Lock()
		if r.doc == nil {
			r.mu.Unlock()
			continue
		}
		r.pins++
		if r.unloadTimer != nil {
			r.unloadTimer.Stop()
			r.unloadTimer = nil
		}
		r.mu.Unlock()
		return r, nil
	}
}

func (s *Server) unpin(r *Room) {
	r.mu.Lock()
	r.pins--
	r.maybeUnloadLocked()
	r.mu.Unlock()
}

func (s *Server) removeConn(r *Room, c *Conn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.conns[c]; !ok {
		return
	}
	delete(r.conns, c)
	delete(r.claims, c)
	var removed []uint64
	for _, id := range c.awarenessIDs {
		if r.owners[id] == c {
			delete(r.owners, id)
			r.aw.RemoveState(id)
			removed = append(removed, id)
		}
	}
	if len(removed) > 0 {
		r.broadcastAwareness(r.aw.Encode(removed), nil)
	}
	r.maybeUnloadLocked()
}

// maybeUnloadLocked keeps an unused room warm for the debounce window, then
// stores and unloads it. Caller holds r.mu.
func (r *Room) maybeUnloadLocked() {
	if len(r.conns) > 0 || r.pins > 0 || r.unloadTimer != nil {
		return
	}
	r.unloadTimer = time.AfterFunc(r.srv.cfg.StoreDebounce, func() {
		r.writeMu.Lock()
		_, err := r.persist(context.Background(), persistReq{}, 0)
		r.writeMu.Unlock()
		if err != nil && !errors.Is(err, errGone) {
			r.srv.log.Warn("store before unload failed; keeping the document", "name", r.name, "error", err)
			r.mu.Lock()
			r.unloadTimer = nil
			r.mu.Unlock()
			return
		}
		r.srv.mu.Lock()
		r.mu.Lock()
		if len(r.conns) == 0 && r.pins == 0 && r.srv.rooms[r.name] == r {
			delete(r.srv.rooms, r.name)
			r.doc = nil
			if r.debounce != nil {
				r.debounce.Stop()
			}
		}
		r.unloadTimer = nil
		r.mu.Unlock()
		r.srv.mu.Unlock()
	})
}

func (s *Server) markOversized(name string) {
	s.mu.Lock()
	s.oversized[name] = time.Now().Add(10 * time.Minute)
	s.mu.Unlock()
}

func (s *Server) isOversized(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.oversized[name]
	if !ok {
		return false
	}
	if time.Now().Before(until) {
		return true
	}
	delete(s.oversized, name)
	return false
}

// checkCapacity refuses a join the service has no room for (apps/collab
// checkCapacity): connections per actor, documents per workspace, memory.
func (s *Server) checkCapacity(c *Conn, t Ticket) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	held, docs := 0, 0
	for _, r := range s.rooms {
		r.mu.Lock()
		for other := range r.conns {
			if other.actor.Key() == t.Actor.Key() {
				held++
			}
		}
		if r.workspaceID == t.WorkspaceID {
			docs++
		}
		r.mu.Unlock()
	}
	if held >= s.cfg.MaxConnectionsPerActor {
		return &refusal{"busy"}
	}
	if _, ok := s.rooms[c.name]; ok {
		return nil
	}
	if docs >= s.cfg.MaxDocumentsPerWorkspace {
		return &refusal{"busy"}
	}
	if s.cfg.MaxHeapBytes > 0 && heapBytes() > s.cfg.MaxHeapBytes {
		return &refusal{"busy"}
	}
	return nil
}

func heapBytes() uint64 {
	sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(sample)
	return sample[0].Value.Uint64()
}

// RevalidateRequest is POST /internal/revalidate (apps/collab).
type RevalidateRequest struct {
	WorkspaceID string    `json:"workspace_id"`
	Actor       *ActorRef `json:"actor,omitempty"`
	Document    string    `json:"document,omitempty"`
	Type        string    `json:"type,omitempty"`
	NotBefore   *int64    `json:"not_before,omitempty"`
	Close       bool      `json:"close,omitempty"`
}

func (req RevalidateRequest) affects(workspaceID string, actor Actor, name string) bool {
	if workspaceID != req.WorkspaceID {
		return false
	}
	if req.Actor != nil && (actor.Type != req.Actor.Type || actor.ID != req.Actor.ID) {
		return false
	}
	if req.Document != "" && name != req.Document {
		return false
	}
	if req.Type != "" {
		if kind, _, _ := parseDocumentName(name); kind != req.Type {
			return false
		}
	}
	return true
}

func (s *Server) revoked(t Ticket, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, r := range s.revocations {
		if r.until.After(now) && t.IssuedAt.Before(r.notBefore) && r.req.affects(t.WorkspaceID, t.Actor, name) {
			return true
		}
	}
	return false
}

func (s *Server) closedForGood(c *Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.revocations) == 0 {
		return false
	}
	now := time.Now()
	for _, r := range s.revocations {
		if r.req.Close && r.until.After(now) && c.issuedAt.Before(r.notBefore) && r.req.affects(c.workspaceID, c.actor, c.name) {
			return true
		}
	}
	return false
}

func (s *Server) conns() []*Conn {
	s.mu.Lock()
	rooms := make([]*Room, 0, len(s.rooms))
	for _, r := range s.rooms {
		rooms = append(rooms, r)
	}
	s.mu.Unlock()
	var out []*Conn
	for _, r := range rooms {
		r.mu.Lock()
		for c := range r.conns {
			out = append(out, c)
		}
		r.mu.Unlock()
	}
	return out
}

func (s *Server) revalidate(req RevalidateRequest) int {
	now := time.Now()
	notBefore := now
	if req.NotBefore != nil {
		notBefore = time.UnixMilli(*req.NotBefore)
	}
	s.mu.Lock()
	kept := s.revocations[:0]
	for _, r := range s.revocations {
		if r.until.After(now) {
			kept = append(kept, r)
		}
	}
	s.revocations = append(kept, revocation{req: req, notBefore: notBefore, until: now.Add(10 * time.Minute)})
	s.mu.Unlock()
	asked := 0
	for _, c := range s.conns() {
		if !req.affects(c.workspaceID, c.actor, c.name) {
			continue
		}
		if req.Close {
			c.close("reauthenticate")
		} else {
			c.requestToken(now.Add(15 * time.Second))
		}
		asked++
	}
	return asked
}

// sweep closes connections past their ticket or revalidation deadline and
// asks those about to expire for a fresh ticket.
func (s *Server) sweep() {
	for range time.Tick(5 * time.Second) {
		now := time.Now()
		for _, c := range s.conns() {
			c.mu.Lock()
			deadline := c.expiresAt
			if !c.dueBy.IsZero() && c.dueBy.Before(deadline) {
				deadline = c.dueBy
			}
			asked := !c.dueBy.IsZero()
			expires := c.expiresAt
			c.mu.Unlock()
			switch {
			case !now.Before(deadline):
				c.close("reauthenticate")
			case !asked && expires.Sub(now) <= time.Minute:
				c.requestToken(expires)
			}
		}
	}
}

// Flush persists pending editor changes of a loaded document.
func (s *Server) Flush(ctx context.Context, name string) (bool, int64, error) {
	s.mu.Lock()
	r := s.rooms[name]
	s.mu.Unlock()
	if r == nil {
		return false, 0, nil
	}
	select {
	case <-r.ready:
	default:
		return false, 0, nil
	}
	if r.loadErr != nil {
		return false, 0, nil
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	rev, err := r.persist(ctx, persistReq{}, 0)
	return true, rev, err
}

func (s *Server) documentCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rooms)
}

var _ = ygo.NewDoc
