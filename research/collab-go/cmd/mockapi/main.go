// Command mockapi stands in for the Go API's internal collaboration
// endpoints (server/internal/handler/doc_collab.go) in the MUL-10675
// benchmarks and interop test, so the Node and Go collab services can be
// run against the same documents.
//
//	GET  /internal/collab/{docs|issues}/{id}        load
//	POST /internal/collab/{docs|issues}/{id}/store  store (revision-checked)
//	GET  /_debug/doc?name=doc:<id>                   what is stored now
//	POST /_debug/reset                               reload the fixtures
//	GET  /_debug/stats                               store counts and timing
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"sync"
	"time"
	"unicode/utf8"
)

type Doc struct {
	Name           string  `json:"name"`
	WorkspaceID    string  `json:"workspace_id"`
	Title          string  `json:"title"`
	Content        string  `json:"content"`
	Revision       int64   `json:"revision"`
	YState         *string `json:"ystate"`
	YStateRevision *int64  `json:"ystate_revision"`
	Stores         int     `json:"stores"`
	StateOnly      int     `json:"state_only_stores"`
	LastMessage    string  `json:"last_message,omitempty"`
	Contributors   [][]string `json:"contributors,omitempty"`
}

type store struct {
	mu      sync.Mutex
	path    string
	docs    map[string]*Doc
	latency time.Duration
}

func (s *store) reset() error {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var f struct {
		Docs []*Doc `json:"docs"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.docs = map[string]*Doc{}
	for _, d := range f.Docs {
		s.docs[d.Name] = d
	}
	return nil
}

var route = regexp.MustCompile(`^/internal/collab/(docs|issues)/([^/]+)(/store)?$`)

func send(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func main() {
	port := flag.Int("port", 8096, "listen port")
	fixtures := flag.String("fixtures", "fixtures.json", "fixture file from bench/make-fixtures.ts")
	secret := flag.String("secret", "bench-secret", "X-Collab-Secret")
	latency := flag.Duration("latency", 5*time.Millisecond, "added to every request, like a database round trip")
	flag.Parse()
	s := &store{path: *fixtures, latency: *latency}
	if err := s.reset(); err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/_debug/reset", func(w http.ResponseWriter, r *http.Request) {
		if err := s.reset(); err != nil {
			send(w, 500, map[string]string{"error": err.Error()})
			return
		}
		send(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/_debug/doc", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		d := s.docs[r.URL.Query().Get("name")]
		var copy Doc
		if d != nil {
			copy = *d
		}
		s.mu.Unlock()
		if d == nil {
			send(w, 404, map[string]string{"error": "not found"})
			return
		}
		send(w, 200, copy)
	})
	mux.HandleFunc("/_debug/stats", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		out := map[string]any{}
		for name, d := range s.docs {
			out[name] = map[string]any{"revision": d.Revision, "stores": d.Stores, "state_only": d.StateOnly}
		}
		s.mu.Unlock()
		send(w, 200, out)
	})
	mux.HandleFunc("/internal/collab/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Collab-Secret") != *secret {
			send(w, 401, map[string]string{"error": "unauthorized"})
			return
		}
		m := route.FindStringSubmatch(r.URL.Path)
		if m == nil {
			send(w, 404, map[string]string{})
			return
		}
		kind := "doc"
		if m[1] == "issues" {
			kind = "issue"
		}
		name := kind + ":" + m[2]
		time.Sleep(s.latency)
		if r.Method == http.MethodGet && m[3] == "" {
			s.mu.Lock()
			d := s.docs[name]
			var copy Doc
			if d != nil {
				copy = *d
			}
			s.mu.Unlock()
			if d == nil {
				send(w, 404, map[string]string{})
				return
			}
			if kind == "doc" && utf8.RuneCountInString(copy.Content) > 65_536 {
				send(w, 413, map[string]string{"error": "content is too long", "code": "field_too_long"})
				return
			}
			send(w, 200, map[string]any{
				"workspace_id": copy.WorkspaceID, "title": copy.Title, "content": copy.Content,
				"revision": copy.Revision, "ystate": copy.YState, "ystate_revision": copy.YStateRevision,
			})
			return
		}
		if r.Method != http.MethodPost || m[3] == "" {
			send(w, 404, map[string]string{})
			return
		}
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 32<<20))
		var body struct {
			BaseRevision int64  `json:"base_revision"`
			Content      string `json:"content"`
			YState       string `json:"ystate"`
			StateOnly    bool   `json:"state_only"`
			Message      string `json:"message"`
			Contributors []struct {
				Type string `json:"type"`
				ID   string `json:"id"`
			} `json:"contributors"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			send(w, 400, map[string]string{"error": "bad body"})
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		d := s.docs[name]
		if d == nil {
			send(w, 404, map[string]string{})
			return
		}
		if body.BaseRevision != d.Revision {
			send(w, 409, map[string]any{"revision": d.Revision, "content": d.Content})
			return
		}
		ystate := body.YState
		if body.StateOnly {
			rev := d.Revision
			d.YState, d.YStateRevision = &ystate, &rev
			d.StateOnly++
			send(w, 200, map[string]any{"revision": d.Revision, "title": d.Title, "mentions": []string{}})
			return
		}
		if utf8.RuneCountInString(body.Content) > 65_536 && utf8.RuneCountInString(body.Content) > utf8.RuneCountInString(d.Content) {
			send(w, 413, map[string]string{"error": "content is too long", "code": "field_too_long"})
			return
		}
		d.Revision++
		rev := d.Revision
		d.Content, d.YState, d.YStateRevision = body.Content, &ystate, &rev
		d.Stores++
		d.LastMessage = body.Message
		var cs []string
		for _, c := range body.Contributors {
			cs = append(cs, c.Type+":"+c.ID)
		}
		d.Contributors = append(d.Contributors, cs)
		send(w, 200, map[string]any{"revision": d.Revision, "title": d.Title, "mentions": []string{}})
	})
	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	log.Printf("mockapi on %s (%d docs, latency %s)", addr, len(s.docs), s.latency)
	log.Fatal(http.ListenAndServe(addr, mux))
}
