package main

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Deln0r/ygo"
	"github.com/Deln0r/ygo/protocol"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

const (
	msgPing = 9
	msgPong = 10
	// Frames a document key may queue before its connection is dropped.
	connInbox = 256
	// Messages a socket may queue before it is closed as too slow.
	socketOutbox = 1024
)

// Session is one WebSocket. The browser multiplexes every open document
// over it (Hocuspocus routing keys); each key gets a Conn with its own
// goroutine, so one document waiting on a load never holds up another.
type Session struct {
	srv    *Server
	ws     *websocket.Conn
	out    chan []byte
	mu     sync.Mutex
	conns  map[string]*Conn
	done   chan struct{}
	closed sync.Once
}

// Conn is one document on a session.
type Conn struct {
	s            *Session
	key, name    string
	id           string
	inbox        chan []byte
	room         *Room
	actor        Actor
	workspaceID  string
	readOnly     bool
	epoch        string
	expiresAt    time.Time
	issuedAt     time.Time
	dueBy        time.Time
	awarenessIDs []uint64
	authed       bool
	mu           sync.Mutex
	gone         bool
}

var upgrader = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

func (srv *Server) serveWS(w http.ResponseWriter, r *http.Request) {
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(int64(srv.cfg.MaxMessageBytes))
	s := &Session{srv: srv, ws: ws, out: make(chan []byte, socketOutbox), conns: map[string]*Conn{}, done: make(chan struct{})}
	go s.writeLoop()
	s.readLoop()
}

func (s *Session) writeLoop() {
	ping := time.NewTicker(10 * time.Second)
	defer ping.Stop()
	for {
		select {
		case msg := <-s.out:
			_ = s.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := s.ws.WriteMessage(websocket.BinaryMessage, msg); err != nil {
				s.shutdown()
				return
			}
		case <-ping.C:
			_ = s.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := s.ws.WriteMessage(websocket.BinaryMessage, []byte{msgPing}); err != nil {
				s.shutdown()
				return
			}
		case <-s.done:
			return
		}
	}
}

func (s *Session) enqueue(msg []byte) {
	select {
	case s.out <- msg:
	case <-s.done:
	default:
		// A socket that cannot keep up is closed rather than buffered
		// without bound; its provider reconnects and resyncs.
		s.srv.log.Warn("closing slow socket")
		s.shutdown()
	}
}

func (s *Session) shutdown() {
	s.closed.Do(func() {
		close(s.done)
		_ = s.ws.Close()
	})
}

func (s *Session) readLoop() {
	defer func() {
		s.shutdown()
		s.mu.Lock()
		conns := s.conns
		s.conns = map[string]*Conn{}
		s.mu.Unlock()
		for _, c := range conns {
			c.leave()
		}
	}()
	for {
		_, data, err := s.ws.ReadMessage()
		if err != nil {
			return
		}
		if len(data) == 1 && (data[0] == msgPong || data[0] == msgPing) {
			continue
		}
		key, rest, err := protocol.ReadRoutingKey(data)
		if err != nil {
			return
		}
		s.mu.Lock()
		c := s.conns[key]
		if c == nil {
			if len(s.conns) >= 200 {
				s.mu.Unlock()
				return
			}
			c = &Conn{s: s, key: key, name: protocol.DocumentName(key), id: uuid.NewString(), inbox: make(chan []byte, connInbox)}
			s.conns[key] = c
			go c.run()
		}
		s.mu.Unlock()
		select {
		case c.inbox <- append([]byte(nil), rest...):
		default:
			return
		}
	}
}

func (c *Conn) send(msg []byte) {
	out, err := protocol.WithRoutingKey(c.key, msg)
	if err != nil {
		return
	}
	c.s.enqueue(out)
}

func (c *Conn) run() {
	for {
		select {
		case frame := <-c.inbox:
			if !c.handle(frame) {
				c.drop()
				return
			}
		case <-c.s.done:
			return
		}
	}
}

// drop forgets this key on its session; a later frame for it starts over.
func (c *Conn) drop() {
	c.s.mu.Lock()
	if c.s.conns[c.key] == c {
		delete(c.s.conns, c.key)
	}
	c.s.mu.Unlock()
	c.leave()
}

// close ends this document's connection with a reason the provider sees
// in onClose (e.g. "reauthenticate", "document-reset").
func (c *Conn) close(reason string) {
	c.send(protocol.EncodeClose(reason))
	c.drop()
}

func (c *Conn) leave() {
	c.mu.Lock()
	if c.gone {
		c.mu.Unlock()
		return
	}
	c.gone = true
	room := c.room
	c.mu.Unlock()
	if room != nil {
		room.srv.removeConn(room, c)
	}
}

// handle processes one frame; false drops the connection.
func (c *Conn) handle(frame []byte) bool {
	m, _, err := protocol.Read(frame)
	if err != nil {
		return false
	}
	if m.Type == protocol.MessageAuth {
		auth, err := protocol.ReadHocuspocusAuth(m.Payload)
		if err != nil || auth.Type != protocol.HocuspocusToken {
			return true
		}
		if c.authed {
			return c.refresh(auth.Value)
		}
		return c.authenticate(auth.Value)
	}
	if !c.authed {
		// The provider sends its token first; anything before it is
		// dropped like Hocuspocus drops frames of unauthenticated keys.
		return true
	}
	if c.s.srv.closedForGood(c) {
		c.close("reauthenticate")
		return false
	}
	r := c.room
	switch m.Type {
	case protocol.MessageSync, protocol.MessageSyncReply:
		switch m.Sync.Type {
		case protocol.SyncStep1:
			r.mu.Lock()
			diff, err := ygo.EncodeDiff(r.doc, m.Sync.Payload)
			sv := ygo.EncodeStateVector(r.doc)
			r.mu.Unlock()
			if err != nil {
				return false
			}
			c.send(protocol.EncodeSyncMessage(protocol.EncodeSyncStep2(diff)))
			c.send(protocol.EncodeSyncMessage(protocol.EncodeSyncStep1(sv)))
		case protocol.SyncStep2, protocol.SyncUpdate:
			if c.readOnly {
				c.send(protocol.EncodeSyncStatus(m.Sync.Type == protocol.SyncStep2))
				return true
			}
			r.mu.Lock()
			err := ygo.ApplyUpdateWithOrigin(r.doc, m.Sync.Payload, c)
			r.mu.Unlock()
			if err != nil {
				return false
			}
			c.send(protocol.EncodeSyncStatus(true))
		}
	case protocol.MessageAwareness:
		r.applyAwareness(c, m.Payload)
	case protocol.MessageQueryAwareness:
		r.mu.Lock()
		update := r.aw.EncodeLive()
		r.mu.Unlock()
		c.send(protocol.EncodeAwareness(update))
	case protocol.MessageClose:
		return false
	}
	return true
}

type refusal struct{ reason string }

func (e *refusal) Error() string { return e.reason }

func (c *Conn) deny(reason string) bool {
	c.send(protocol.EncodeHocuspocusPermissionDenied(reason))
	return false
}

func (c *Conn) authenticate(token string) bool {
	srv := c.s.srv
	raw, epoch, err := parseToken(token)
	if err != nil {
		return c.deny("permission-denied")
	}
	t, err := verifyTicket(raw, srv.cfg.Secret, time.Now())
	if err != nil || t.Document != c.name {
		return c.deny("permission-denied")
	}
	if _, _, ok := parseDocumentName(c.name); !ok {
		return c.deny("permission-denied")
	}
	if srv.revoked(t, c.name) {
		return c.deny("reauthenticate")
	}
	if srv.isOversized(c.name) {
		return c.deny(errTooLarge.Error())
	}
	c.actor, c.workspaceID, c.readOnly, c.epoch = t.Actor, t.WorkspaceID, t.ReadOnly, epoch
	c.expiresAt, c.issuedAt = t.ExpiresAt, t.IssuedAt
	if err := srv.checkCapacity(c, t); err != nil {
		return c.deny(err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	room, err := srv.join(ctx, c)
	switch {
	case errors.Is(err, errTooLarge):
		return c.deny(errTooLarge.Error())
	case err != nil:
		srv.log.Warn("join failed", "name", c.name, "error", err)
		return c.deny("permission-denied")
	}
	if c.epoch != "" && c.epoch != room.epoch {
		// The client's copy belongs to a document since rebuilt from
		// Markdown: it must start over (RESET_CLOSE_CODE in apps/collab).
		c.close("document-reset")
		return false
	}
	c.authed = true
	scope := "read-write"
	if c.readOnly {
		scope = "readonly"
	}
	c.send(protocol.EncodeHocuspocusAuthenticated(scope))
	room.mu.Lock()
	if states := room.aw.States(); len(states) > 0 {
		c.send(protocol.EncodeAwareness(room.aw.EncodeLive()))
	}
	room.mu.Unlock()
	return true
}

// refresh takes a fresh ticket the client sent when asked (onTokenSync).
func (c *Conn) refresh(token string) bool {
	srv := c.s.srv
	raw, _, err := parseToken(token)
	if err != nil {
		c.close("reauthenticate")
		return false
	}
	t, err := verifyTicket(raw, srv.cfg.Secret, time.Now())
	if err != nil || t.Document != c.name || t.WorkspaceID != c.workspaceID || t.Actor.Key() != c.actor.Key() || srv.revoked(t, c.name) {
		c.close("reauthenticate")
		return false
	}
	c.mu.Lock()
	c.readOnly = c.readOnly || t.ReadOnly
	c.expiresAt, c.issuedAt, c.dueBy = t.ExpiresAt, t.IssuedAt, time.Time{}
	c.mu.Unlock()
	scope := "read-write"
	if c.readOnly {
		scope = "readonly"
	}
	c.send(protocol.EncodeHocuspocusAuthenticated(scope))
	return true
}

func (c *Conn) requestToken(dueBy time.Time) {
	c.mu.Lock()
	if c.dueBy.IsZero() || dueBy.Before(c.dueBy) {
		c.dueBy = dueBy
	}
	c.mu.Unlock()
	c.send(protocol.EncodeHocuspocusTokenRequest())
}
