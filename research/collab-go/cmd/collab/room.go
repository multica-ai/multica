package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Deln0r/ygo"
	"github.com/Deln0r/ygo/protocol"
)

const (
	maxContentChars     = 65_536
	compactStateMinSize = 1 << 20
	compactStateRatio   = 4
	maxAwarenessIDs     = 4
)

var (
	errGone     = errors.New("document not found")
	errTooLarge = errors.New("content-too-large")
)

var docNameRE = regexp.MustCompile(`(?i)^(doc|issue):([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)

func parseDocumentName(name string) (kind, id string, ok bool) {
	m := docNameRE.FindStringSubmatch(name)
	if m == nil {
		return "", "", false
	}
	return strings.ToLower(m[1]), strings.ToLower(m[2]), true
}

// serverOrigin tags updates the server applies itself (API writes,
// reconciliation): broadcast to every connection, never counted as an
// editor's change.
type serverOrigin struct{ actor Actor }

// Room is one live document. Its own mutex guards the Yjs doc, awareness
// and connections, so documents never wait on each other; writeMu orders
// persistence and server writes of this document only.
type Room struct {
	srv              *Server
	name, kind, id   string
	ready            chan struct{}
	loadErr          error
	mu               sync.Mutex
	doc              *ygo.Doc
	aw               *ygo.Awareness
	conns            map[*Conn]struct{}
	owners           map[uint64]*Conn
	claims           map[*Conn]int
	epoch            string
	workspaceID      string
	dirty            bool
	contributors     map[string]Actor
	firstDirty       time.Time
	debounce         *time.Timer
	pins             int
	unloadTimer      *time.Timer
	presence         *time.Timer
	writeMu          sync.Mutex
	revision         int64
	persisted        string
	loadedRaw        *string
	stateBehind      bool
	oversized        bool
	seenMentions     map[string]bool
	lastTitle        string
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func unb64(s string) ([]byte, error) { return base64.StdEncoding.DecodeString(s) }

// load builds the live document as apps/collab DocumentStore.load does:
// from the saved Yjs state when it is usable, brought up to the stored
// Markdown when the doc was written without the service, otherwise
// rebuilt from Markdown under a new epoch. Runs without any server-wide
// lock: other documents keep loading and syncing.
func (r *Room) load(ctx context.Context) error {
	stored, err := r.srv.api.Load(ctx, r.kind, r.id)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status == 413 {
			return errTooLarge
		}
		return err
	}
	if stored == nil {
		return errGone
	}
	doc := ygo.NewDoc()
	from := "markdown"
	var state []byte
	if stored.YState != nil {
		state, _ = unb64(*stored.YState)
	}
	oversized := len(state) > compactStateMinSize && len(state) > compactStateRatio*len(stored.Content)
	if oversized {
		from = "compacted"
	}
	if state != nil && !oversized && stored.YStateRevision != nil && *stored.YStateRevision <= stored.Revision {
		candidate := ygo.NewDoc()
		if err := ygo.ApplyUpdate(candidate, state); err == nil && epochOf(candidate) != "" {
			doc, from = candidate, "state"
			if *stored.YStateRevision < stored.Revision {
				var res struct {
					Update string `json:"update"`
				}
				if err := r.srv.codec.Call("catchup", map[string]any{"state": b64(state), "content": stored.Content, "clientID": doc.ClientID()}, &res); err != nil {
					return err
				}
				if res.Update != "" {
					upd, _ := unb64(res.Update)
					if err := ygo.ApplyUpdate(doc, upd); err != nil {
						return err
					}
					from = "state+catch-up"
				}
			}
		}
	}
	if from != "state" && from != "state+catch-up" {
		var res struct {
			State string `json:"state"`
		}
		if err := r.srv.codec.Call("create", map[string]any{"markdown": stored.Content}, &res); err != nil {
			return err
		}
		fresh, _ := unb64(res.State)
		doc = ygo.NewDoc()
		if err := ygo.ApplyUpdate(doc, fresh); err != nil {
			return err
		}
	}
	full := ygo.EncodeStateAsUpdate(doc)
	if from != "state" || stored.YStateRevision == nil || *stored.YStateRevision != stored.Revision {
		res, err := r.srv.api.Store(ctx, r.kind, r.id, StoreRequest{
			BaseRevision: stored.Revision, Content: stored.Content, YState: b64(full),
			Contributors: []ActorRef{}, StateOnly: true,
		})
		if err != nil {
			return err
		}
		if res.Status == "gone" {
			return errGone
		}
		if res.Status == "conflict" {
			return fmt.Errorf("%s changed while loading", r.name)
		}
	}
	var md struct {
		Markdown string `json:"markdown"`
	}
	if err := r.srv.codec.Call("markdown", map[string]any{"state": b64(full)}, &md); err != nil {
		return err
	}
	raw := stored.Content
	r.mu.Lock()
	r.doc = doc
	r.aw = ygo.NewAwareness(doc.ClientID())
	r.epoch = epochOf(doc)
	r.workspaceID = stored.WorkspaceID
	r.mu.Unlock()
	r.revision = stored.Revision
	r.persisted = md.Markdown
	r.loadedRaw = &raw
	doc.OnUpdate(r.onUpdate)
	r.srv.log.Info("loaded", "name", r.name, "revision", stored.Revision, "from", from, "state_bytes", len(state))
	return nil
}

func epochOf(doc *ygo.Doc) string {
	v, _ := ygo.NewMap(doc, "meta").Get("epoch").(string)
	return v
}

// onUpdate runs inside every applied transaction, with r.mu held by the
// caller that applied it.
func (r *Room) onUpdate(update []byte, origin any) {
	msg := protocol.EncodeSyncMessage(protocol.EncodeUpdate(update))
	from, _ := origin.(*Conn)
	for c := range r.conns {
		if c != from {
			c.send(msg)
		}
	}
	if from != nil {
		r.contributors[from.actor.Key()] = from.actor
		r.dirty = true
		r.loadedRaw = nil
		r.scheduleStore()
	}
}

// scheduleStore mirrors Hocuspocus' debounce: a store after a quiet
// period, at most maxDebounce after the first unsaved change.
func (r *Room) scheduleStore() {
	now := time.Now()
	if r.firstDirty.IsZero() {
		r.firstDirty = now
	}
	wait := r.srv.cfg.StoreDebounce
	if deadline := r.firstDirty.Add(r.srv.cfg.StoreMaxDebounce); now.Add(wait).After(deadline) {
		wait = deadline.Sub(now)
	}
	if r.debounce != nil {
		r.debounce.Stop()
	}
	r.debounce = time.AfterFunc(wait, func() {
		r.writeMu.Lock()
		defer r.writeMu.Unlock()
		if _, err := r.persist(context.Background(), persistReq{}, 0); err != nil {
			r.srv.log.Warn("autosave failed", "name", r.name, "error", err)
		}
	})
}

type persistReq struct {
	actor     *Actor
	title     *string
	message   string
	action    string
	actionRef *int64
	taskID    string
}

// persist writes the live document back to the API when it changed, or
// when the request carries a title, message or action of its own. The
// Markdown comes from a codec worker; only this document waits for it.
// Caller holds writeMu.
func (r *Room) persist(ctx context.Context, req persistReq, attempt int) (int64, error) {
	explicit := req.actor != nil
	own := req.title != nil || req.action != "" || req.message != ""
	r.mu.Lock()
	if r.doc == nil {
		r.mu.Unlock()
		return r.revision, errGone
	}
	if !explicit && !own && !r.dirty {
		r.mu.Unlock()
		return r.revision, nil
	}
	r.dirty = false
	r.firstDirty = time.Time{}
	state := ygo.EncodeStateAsUpdate(r.doc)
	r.mu.Unlock()

	var md struct {
		Markdown string `json:"markdown"`
	}
	if err := r.srv.codec.Call("markdown", map[string]any{"state": b64(state)}, &md); err != nil {
		r.markDirty()
		return r.revision, err
	}
	content := md.Markdown
	stateOnly := content == r.persisted && !own
	if stateOnly && !r.stateBehind {
		return r.revision, nil
	}
	if !stateOnly && tooLarge(r.persisted, content) {
		return r.refuseOversized(), nil
	}
	var taken map[string]Actor
	if !explicit && !stateOnly {
		r.mu.Lock()
		taken, r.contributors = r.contributors, map[string]Actor{}
		r.mu.Unlock()
	}
	giveBack := func() {
		r.mu.Lock()
		for k, a := range taken {
			if _, ok := r.contributors[k]; !ok {
				r.contributors[k] = a
			}
		}
		r.mu.Unlock()
	}
	contributors := []ActorRef{}
	switch {
	case stateOnly:
	case explicit:
		contributors = append(contributors, ActorRef{Type: req.actor.Type, ID: req.actor.ID})
	default:
		for _, a := range taken {
			contributors = append(contributors, ActorRef{Type: a.Type, ID: a.ID})
		}
	}
	body := StoreRequest{
		BaseRevision: r.revision, Content: content, YState: b64(state), Contributors: contributors,
		StateOnly: stateOnly, Title: req.title, Message: req.message, Action: req.action,
		ActionRef: req.actionRef, TaskID: req.taskID,
	}
	if r.kind == "issue" {
		live := !explicit
		body.Live = &live
		for m := range r.seenMentions {
			body.SeenMentions = append(body.SeenMentions, m)
		}
	}
	res, err := r.srv.api.Store(ctx, r.kind, r.id, body)
	if err != nil {
		giveBack()
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status == 413 {
			return r.refuseOversized(), nil
		}
		r.markDirty()
		return r.revision, err
	}
	switch res.Status {
	case "gone":
		r.closeAll("Unauthorized")
		return r.revision, errGone
	case "conflict":
		giveBack()
		r.markDirty()
		if attempt >= 2 {
			return r.revision, fmt.Errorf("%s: store kept conflicting", r.name)
		}
		note, err := r.reconcile(res.Content)
		if err != nil {
			return r.revision, err
		}
		r.revision = res.Revision
		if note != "" && req.message == "" {
			req.message = note
		}
		return r.persist(ctx, req, attempt+1)
	}
	r.revision = res.Revision
	r.persisted = content
	r.stateBehind = false
	r.mu.Lock()
	r.loadedRaw = nil
	r.mu.Unlock()
	if r.seenMentions == nil {
		r.seenMentions = map[string]bool{}
	}
	for _, m := range res.Mentions {
		r.seenMentions[m] = true
	}
	r.lastTitle = res.Title
	return res.Revision, nil
}

func (r *Room) markDirty() {
	r.mu.Lock()
	r.dirty = true
	r.mu.Unlock()
}

// reconcile folds a change stored without this service into the live
// document (apps/collab DocumentStore.reconcile), in a codec worker.
func (r *Room) reconcile(stored string) (string, error) {
	state := r.state()
	var res struct {
		Update    string `json:"update"`
		Note      string `json:"note"`
		Persisted string `json:"persisted"`
	}
	if err := r.srv.codec.Call("reconcile", map[string]any{
		"state": b64(state), "persisted": r.persisted, "stored": stored, "clientID": r.doc.ClientID(),
	}, &res); err != nil {
		return "", err
	}
	if err := r.applyServerUpdate(res.Update, Actor{Type: "member"}); err != nil {
		return "", err
	}
	r.persisted = res.Persisted
	r.stateBehind = true
	return res.Note, nil
}

func (r *Room) state() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return ygo.EncodeStateAsUpdate(r.doc)
}

func (r *Room) applyServerUpdate(update string, actor Actor) error {
	if update == "" {
		return nil
	}
	raw, err := unb64(update)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return ygo.ApplyUpdateWithOrigin(r.doc, raw, &serverOrigin{actor: actor})
}

// refuseOversized ends the live session of a document typed past what the
// API stores (apps/collab refuseOversized).
func (r *Room) refuseOversized() int64 {
	r.oversized = true
	r.mu.Lock()
	r.dirty = false
	r.contributors = map[string]Actor{}
	r.mu.Unlock()
	r.srv.markOversized(r.name)
	r.srv.log.Warn("live document too large to store; closing its connections", "name", r.name)
	r.closeAll("reauthenticate")
	return r.revision
}

func (r *Room) closeAll(reason string) {
	r.mu.Lock()
	conns := make([]*Conn, 0, len(r.conns))
	for c := range r.conns {
		conns = append(conns, c)
	}
	r.mu.Unlock()
	for _, c := range conns {
		c.close(reason)
	}
}

// showAgentPresence puts the writing agent in everyone's presence list for
// a moment, through the server's own awareness client.
func (r *Room) showAgentPresence(actor Actor) {
	if actor.Type != "agent" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_ = r.aw.SetLocalStateJSON(map[string]any{"user": map[string]any{"name": actor.Name, "color": "#7c3aed", "kind": "agent", "id": actor.ID}})
	r.broadcastAwareness(r.aw.Encode([]uint64{r.aw.ClientID()}), nil)
	if r.presence != nil {
		r.presence.Stop()
	}
	r.presence = time.AfterFunc(5*time.Second, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.aw.RemoveLocalState()
		r.broadcastAwareness(r.aw.Encode([]uint64{r.aw.ClientID()}), nil)
	})
}

// broadcastAwareness sends an awareness update to every connection but
// `except`. Caller holds r.mu.
func (r *Room) broadcastAwareness(update []byte, except *Conn) {
	msg := protocol.EncodeAwareness(update)
	for c := range r.conns {
		if c != except {
			c.send(msg)
		}
	}
}

// applyAwareness relays what a client says about itself. Who it is comes
// from its ticket, and it may only speak for awareness client ids it was
// first to use, a few at most (apps/collab beforeHandleAwareness).
func (r *Room) applyAwareness(c *Conn, payload []byte) {
	entries, err := decodeAwareness(payload)
	if err != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := entries[:0]
	for _, e := range entries {
		if e.ClientID == r.aw.ClientID() {
			continue
		}
		owner, known := r.owners[e.ClientID]
		if known && owner != c {
			continue
		}
		if !known {
			if e.State == "null" || r.claims[c] >= maxAwarenessIDs {
				continue
			}
			r.owners[e.ClientID] = c
			r.claims[c]++
			c.awarenessIDs = append(c.awarenessIDs, e.ClientID)
		}
		e.State = withIdentity(e.State, c.actor)
		kept = append(kept, e)
	}
	if len(kept) == 0 {
		return
	}
	update := encodeAwareness(kept)
	if _, err := r.aw.Apply(update, c); err != nil {
		return
	}
	r.broadcastAwareness(update, c)
}

// tooLarge reports whether the API would refuse to store markdown.
func tooLarge(persisted, markdown string) bool {
	if len(markdown) <= maxContentChars {
		return false
	}
	n := utf8.RuneCountInString(markdown)
	return n > maxContentChars && n > utf8.RuneCountInString(persisted)
}
