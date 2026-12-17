package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestChatTopicPath(t *testing.T) {
	for ref, want := range map[string]string{
		"":     "/api/chat/topics/current",
		"  ":   "/api/chat/topics/current",
		"T7":   "/api/chat/topics/T7",
		" t7 ": "/api/chat/topics/t7",
		"a/b":  "/api/chat/topics/a%2Fb",
	} {
		if got := chatTopicPath(ref); got != want {
			t.Errorf("chatTopicPath(%q) = %q, want %q", ref, got, want)
		}
	}
}

// runChatTopicCLI runs one `chat topic` command line against srv.
func runChatTopicCLI(t *testing.T, srv *httptest.Server, args ...string) (string, error) {
	t.Helper()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	cmd := newChatTopicCommand()
	cmd.SetArgs(args)
	return captureStdout(t, cmd.Execute)
}

func TestChatTopicCommandsSendExpectedRequests(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []string
		bodies   []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		bodies = append(bodies, body)
		mu.Unlock()
		if r.URL.Path == "/api/chat/topics" && r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(map[string]any{"topics": []any{}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "topic-1", "ref": "T2"})
	}))
	defer srv.Close()

	cases := []struct {
		args []string
		want string
		body map[string]any
	}{
		{[]string{"list"}, "GET /api/chat/topics?status=open", nil},
		{[]string{"list", "--all"}, "GET /api/chat/topics?status=all", nil},
		{[]string{"create", "Release notes"}, "POST /api/chat/topics", map[string]any{"title": "Release notes"}},
		{[]string{"rename", "T2", "Release"}, "PATCH /api/chat/topics/T2", map[string]any{"title": "Release"}},
		{[]string{"close", "T2"}, "PATCH /api/chat/topics/T2", map[string]any{"status": "closed"}},
		{[]string{"reopen", "T2"}, "PATCH /api/chat/topics/T2", map[string]any{"status": "open"}},
		{[]string{"merge", "T3", "--into", "T2"}, "POST /api/chat/topics/T3/merge", map[string]any{"into": "T2"}},
		{[]string{"move", "msg-1", "general"}, "POST /api/chat/messages/msg-1/topic", map[string]any{"topic": "general"}},
	}
	for _, tc := range cases {
		mu.Lock()
		requests, bodies = nil, nil
		mu.Unlock()
		if _, err := runChatTopicCLI(t, srv, tc.args...); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		mu.Lock()
		if len(requests) != 1 || requests[0] != tc.want {
			t.Errorf("%v sent %v, want %q", tc.args, requests, tc.want)
		}
		for key, want := range tc.body {
			if len(bodies) == 1 && bodies[0][key] != want {
				t.Errorf("%v body %s = %v, want %v", tc.args, key, bodies[0][key], want)
			}
		}
		mu.Unlock()
	}
}

func TestChatTopicNoteEditRetriesOnceOnConflict(t *testing.T) {
	var (
		mu     sync.Mutex
		reads  int
		writes []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/chat/topics/current":
			reads++
			decisions := []any{}
			if reads > 1 {
				decisions = append(decisions, map[string]any{"id": "d1", "text": "Someone else's"})
			}
			json.NewEncoder(w).Encode(map[string]any{
				"topic": map[string]any{"id": "topic-1", "ref": "T1"},
				"note": map[string]any{
					"topic_id": "topic-1", "revision": reads, "summary": "", "status": "",
					"decisions": decisions, "open_questions": []any{}, "links": []any{},
				},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/chat/topics/topic-1/note":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			writes = append(writes, body)
			if len(writes) == 1 {
				w.WriteHeader(http.StatusConflict)
				json.NewEncoder(w).Encode(map[string]any{"error": "the note changed", "code": "chat_topic_note_conflict"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"topic_id": "topic-1", "revision": 3})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if _, err := runChatTopicCLI(t, srv, "note", "decision", "add", "--text", "Ship on Friday"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if reads != 2 || len(writes) != 2 {
		t.Fatalf("reads = %d, writes = %d; want 2 and 2", reads, len(writes))
	}
	retry := writes[1]
	if retry["base_revision"] != float64(2) {
		t.Errorf("retry base_revision = %v, want 2", retry["base_revision"])
	}
	decisions, _ := retry["decisions"].([]any)
	if len(decisions) != 2 {
		t.Fatalf("retry decisions = %v, want the other writer's and ours", decisions)
	}
	if d, _ := decisions[1].(map[string]any); d["text"] != "Ship on Friday" {
		t.Errorf("retry added %v", decisions[1])
	}
}

func TestChatTopicNoteEditGivesUpAfterSecondConflict(t *testing.T) {
	var (
		mu     sync.Mutex
		writes int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(map[string]any{
				"topic": map[string]any{"id": "topic-1"},
				"note":  map[string]any{"topic_id": "topic-1", "revision": 1, "decisions": []any{}, "open_questions": []any{}, "links": []any{}},
			})
			return
		}
		writes++
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]any{"error": "the note changed"})
	}))
	defer srv.Close()

	if _, err := runChatTopicCLI(t, srv, "note", "set", "T1", "--status", "Waiting on review"); err == nil {
		t.Fatal("expected the second conflict to fail the command")
	}
	mu.Lock()
	defer mu.Unlock()
	if writes != 2 {
		t.Fatalf("writes = %d, want 2", writes)
	}
}
