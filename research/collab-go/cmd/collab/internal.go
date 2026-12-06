package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

// WriteRequest / EditRequest are the bodies the Go API sends
// (server/internal/collab/client.go).
type WriteRequest struct {
	Actor        Actor   `json:"actor"`
	BaseRevision *int64  `json:"base_revision,omitempty"`
	BaseContent  *string `json:"base_content,omitempty"`
	Content      *string `json:"content,omitempty"`
	Title        *string `json:"title,omitempty"`
	Message      string  `json:"message,omitempty"`
	Action       string  `json:"action,omitempty"`
	ActionRef    *int64  `json:"action_ref,omitempty"`
	TaskID       string  `json:"task_id,omitempty"`
}

type EditRequest struct {
	Actor   Actor            `json:"actor"`
	Edits   []map[string]any `json:"edits"`
	Message string           `json:"message,omitempty"`
	TaskID  string           `json:"task_id,omitempty"`
}

// codecResult is what the worker's write and edit ops answer.
type codecResult struct {
	Status    string          `json:"status"`
	Update    string          `json:"update"`
	Merged    bool            `json:"merged"`
	Content   string          `json:"content"`
	Conflicts json.RawMessage `json:"conflicts,omitempty"`
	Failure   json.RawMessage `json:"failure,omitempty"`
}

var internalRE = regexp.MustCompile(`^/internal/documents/([^/]+)/(write|edit|flush)$`)

func (s *Server) authorized(r *http.Request) bool {
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Collab-Secret")), []byte(s.cfg.Secret)) == 1
}

func send(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		send(w, 200, map[string]any{"ok": true, "documents": s.documentCount(), "codec_calls": s.codec.calls.Load(), "codec_slow": s.codec.slow.Load()})
	})
	mux.HandleFunc("/internal/revalidate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			send(w, 405, map[string]string{"error": "method not allowed"})
			return
		}
		if !s.authorized(r) {
			send(w, 401, map[string]string{"error": "unauthorized"})
			return
		}
		var req RevalidateRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || req.WorkspaceID == "" {
			send(w, 400, map[string]string{"error": "workspace_id is required"})
			return
		}
		send(w, 200, map[string]int{"asked": s.revalidate(req)})
	})
	mux.HandleFunc("/internal/documents/", s.handleDocument)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" {
			s.serveWS(w, r)
			return
		}
		http.NotFound(w, r)
	})
	return mux
}

func (s *Server) handleDocument(w http.ResponseWriter, r *http.Request) {
	m := internalRE.FindStringSubmatch(r.URL.Path)
	if m == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		send(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if !s.authorized(r) {
		send(w, 401, map[string]string{"error": "unauthorized"})
		return
	}
	name, _ := url.PathUnescape(m[1])
	if _, _, ok := parseDocumentName(name); !ok {
		send(w, 400, map[string]string{"error": "unknown document"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	if m[2] == "flush" {
		loaded, rev, err := s.Flush(ctx, name)
		if err != nil {
			send(w, 500, map[string]string{"error": "internal error"})
			return
		}
		out := map[string]any{"loaded": loaded}
		if loaded {
			out["revision"] = rev
		}
		send(w, 200, out)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		send(w, 400, map[string]string{"error": "invalid body"})
		return
	}
	var status int
	var out map[string]any
	if m[2] == "write" {
		var req WriteRequest
		if err := json.Unmarshal(body, &req); err != nil {
			send(w, 400, map[string]string{"error": "invalid body"})
			return
		}
		status, out = s.write(ctx, name, req)
	} else {
		var req EditRequest
		if err := json.Unmarshal(body, &req); err != nil {
			send(w, 400, map[string]string{"error": "invalid body"})
			return
		}
		status, out = s.edit(ctx, name, req)
	}
	send(w, status, out)
}

// withDocument runs fn on the loaded document with its write queue held,
// after persisting what editors typed, so the write gets a version of its
// own (apps/collab withDocument).
func (s *Server) withDocument(ctx context.Context, name string, fn func(r *Room) (int, map[string]any)) (int, map[string]any) {
	r, err := s.pin(ctx, name)
	if errors.Is(err, errGone) {
		return 404, map[string]any{"error": "document not found"}
	}
	if errors.Is(err, errTooLarge) {
		return 413, map[string]any{"error": "content_too_large"}
	}
	if err != nil {
		return 500, map[string]any{"error": "internal error"}
	}
	defer s.unpin(r)
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	if _, err := r.persist(ctx, persistReq{}, 0); err != nil {
		return 500, map[string]any{"error": "internal error"}
	}
	if r.oversized {
		return 413, map[string]any{"error": "content_too_large", "status": "too_large", "revision": r.revision}
	}
	return fn(r)
}

func (s *Server) commit(ctx context.Context, r *Room, actor Actor, req persistReq, res codecResult) (int, map[string]any) {
	if err := r.applyServerUpdate(res.Update, actor); err != nil {
		return 500, map[string]any{"error": "internal error"}
	}
	r.showAgentPresence(actor)
	req.actor = &actor
	rev, err := r.persist(ctx, req, 0)
	if err != nil {
		return 500, map[string]any{"error": "internal error"}
	}
	if r.oversized {
		return 413, map[string]any{"error": "content_too_large", "status": "too_large", "revision": rev}
	}
	return 200, map[string]any{"status": "ok", "revision": rev, "content": r.persisted, "title": r.lastTitle, "merged": res.Merged}
}

func (s *Server) failure(r *Room, res codecResult) (int, map[string]any) {
	out := map[string]any{"status": res.Status, "revision": r.revision}
	switch res.Status {
	case "conflict":
		out["error"], out["content"], out["conflicts"] = "merge_conflict", res.Content, res.Conflicts
		return 409, out
	case "stale":
		out["error"], out["content"] = "revision_conflict", res.Content
		return 409, out
	case "edit_failed":
		out["error"], out["content"], out["failure"] = "edit_failed", res.Content, res.Failure
		return 409, out
	case "too_large":
		out["error"] = "content_too_large"
		return 413, out
	}
	return 500, map[string]any{"error": "internal error"}
}

func (s *Server) write(ctx context.Context, name string, req WriteRequest) (int, map[string]any) {
	return s.withDocument(ctx, name, func(r *Room) (int, map[string]any) {
		var res codecResult
		if err := s.codec.Call("write", map[string]any{
			"state": b64(r.state()), "clientID": r.doc.ClientID(), "revision": r.revision, "persisted": r.persisted,
			"req": req,
		}, &res); err != nil {
			s.log.Error("codec write failed", "name", name, "error", err)
			return 500, map[string]any{"error": "internal error"}
		}
		if res.Status != "ok" {
			return s.failure(r, res)
		}
		return s.commit(ctx, r, req.Actor, persistReq{title: req.Title, message: req.Message, action: req.Action, actionRef: req.ActionRef, taskID: req.TaskID}, res)
	})
}

func (s *Server) edit(ctx context.Context, name string, req EditRequest) (int, map[string]any) {
	return s.withDocument(ctx, name, func(r *Room) (int, map[string]any) {
		r.mu.Lock()
		loadedRaw := r.loadedRaw
		r.mu.Unlock()
		var res codecResult
		if err := s.codec.Call("edit", map[string]any{
			"state": b64(r.state()), "clientID": r.doc.ClientID(), "persisted": r.persisted,
			"loadedRaw": loadedRaw, "edits": req.Edits,
		}, &res); err != nil {
			s.log.Error("codec edit failed", "name", name, "error", err)
			return 500, map[string]any{"error": "internal error"}
		}
		if res.Status != "ok" {
			return s.failure(r, res)
		}
		return s.commit(ctx, r, req.Actor, persistReq{message: req.Message, taskID: req.TaskID}, res)
	})
}
