package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseTelepathyMarker(t *testing.T) {
	for _, tc := range []struct {
		line string
		want string
		kind string
		ok   bool
	}{
		{"⟪telepathy⟫ What is the code on your phone?", "What is the code on your phone?", "", true},
		{"<<telepathy>> Ship it?", "Ship it?", "", true},
		{"   ⟪telepathy⟫ indented up to three spaces", "indented up to three spaces", "", true},
		{"⟪telepathy⟫\tafter a tab", "after a tab", "", true},
		{"⟪telepathy⟫ trailing CR\r", "trailing CR", "", true},
		{"    ⟪telepathy⟫ four spaces is a code block", "", "", false},
		{"I could write ⟪telepathy⟫ mid-line", "", "", false},
		{"`⟪telepathy⟫ in inline code`", "", "", false},
		{"> ⟪telepathy⟫ in a quote", "", "", false},
		{"- ⟪telepathy⟫ in a list", "", "", false},
		{"⟪telepathy⟫", "", "", false},
		{"⟪telepathy⟫   ", "", "", false},
		{"⟪telepathy⟫no space", "", "", false},
		{"<<telepathy>>", "", "", false},
		{"⟪telepathy:share⟫ The eu-west bucket is 90% full.", "The eu-west bucket is 90% full.", telepathyKindShare, true},
		{"<<telepathy:share>> Heads up: deploying now.", "Heads up: deploying now.", telepathyKindShare, true},
		{"⟪telepathy:share⟫", "", "", false},
		{"⟪telepathy:shared⟫ not a marker", "", "", false},
		{"⟪telepathy:poll⟫ not a kind", "", "", false},
	} {
		got, ok := parseTelepathyMarker(tc.line)
		wantKind := tc.kind
		if tc.ok && wantKind == "" {
			wantKind = telepathyKindAsk
		}
		if got.Content != tc.want || got.Kind != wantKind || ok != tc.ok {
			t.Errorf("parseTelepathyMarker(%q) = %+v, %v; want %q (%s), %v", tc.line, got, ok, tc.want, wantKind, tc.ok)
		}
	}
}

type markerSink struct {
	mu    sync.Mutex
	sent  []string
	kinds map[string]string
}

func (s *markerSink) send(m telepathyMarkerMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, m.Content)
	if s.kinds == nil {
		s.kinds = map[string]string{}
	}
	s.kinds[m.Content] = m.Kind
}

func (s *markerSink) got(r *telepathyMarkerReader) []string {
	r.Wait(5 * time.Second)
	s.mu.Lock()
	defer s.mu.Unlock()
	// Sends run off the drain loop, so their order is not fixed.
	out := append([]string(nil), s.sent...)
	slices.Sort(out)
	return out
}

func TestTelepathyMarkerReaderJoinsChunksAndFiresOnce(t *testing.T) {
	sink := &markerSink{}
	r := newTelepathyMarkerReader(sink.send)
	r.readThinking = true
	// A marker split across streamed chunks fires once the line is complete.
	r.Feed("text", "Working on it.\n⟪tele")
	r.Feed("text", "pathy⟫ Which region")
	if got := sink.got(r); len(got) != 0 {
		t.Fatalf("an incomplete line fired: %v", got)
	}
	r.Feed("text", " should I use?\nMore text.\n")
	// The same message again, or in thinking, does not fire twice.
	r.Feed("thinking", "⟪telepathy⟫ Which region should I use?\n")
	r.Feed("text", "⟪telepathy⟫ Which region should I use?\n")
	if got := sink.got(r); !reflect.DeepEqual(got, []string{"Which region should I use?"}) {
		t.Fatalf("sent %v", got)
	}
}

func TestTelepathyMarkerReaderIgnoresFencedBlocks(t *testing.T) {
	sink := &markerSink{}
	r := newTelepathyMarkerReader(sink.send)
	r.Feed("text", "Example:\n```\n⟪telepathy⟫ inside a fence\n```\n~~~md\n<<telepathy>> inside a tilde fence\n~~~\n⟪telepathy⟫ after the fence\n")
	if got := sink.got(r); !reflect.DeepEqual(got, []string{"after the fence"}) {
		t.Fatalf("sent %v", got)
	}
}

// A partial line is judged when the model moves on to a tool call, and an
// unclosed fence does not swallow later output.
func TestTelepathyMarkerReaderSealsAtToolCalls(t *testing.T) {
	sink := &markerSink{}
	r := newTelepathyMarkerReader(sink.send)
	r.Feed("text", "⟪telepathy⟫ Approve the migration?")
	r.Seal()
	r.Feed("text", "```\nunclosed")
	r.Seal()
	r.Feed("text", "⟪telepathy⟫ Second question\n")
	if got := sink.got(r); !reflect.DeepEqual(got, []string{"Approve the migration?", "Second question"}) {
		t.Fatalf("sent %v", got)
	}
}

func TestTelepathyMarkerReaderCapsARun(t *testing.T) {
	sink := &markerSink{}
	r := newTelepathyMarkerReader(sink.send)
	var b strings.Builder
	for i := range telepathyMarkerMaxPerRun + 5 {
		b.WriteString("⟪telepathy⟫ message ")
		b.WriteString(strings.Repeat("x", i+1))
		b.WriteString("\n")
	}
	r.Feed("text", b.String())
	if got := sink.got(r); len(got) != telepathyMarkerMaxPerRun {
		t.Fatalf("sent %d, want the cap %d", len(got), telepathyMarkerMaxPerRun)
	}
}

func TestTelepathyMarkerReaderNilIsSafe(t *testing.T) {
	var r *telepathyMarkerReader
	r.Feed("text", "⟪telepathy⟫ hi\n")
	r.Seal()
	r.Wait(time.Millisecond)
	if telepathyMarkersFromContext(t.Context()) != nil {
		t.Fatal("an empty context carried a reader")
	}
}

func TestTelepathyAvailableOnlyForIssueAndChatRuns(t *testing.T) {
	for _, tc := range []struct {
		task Task
		want bool
	}{
		{Task{TelepathyEnabled: true, IssueID: "i"}, true},
		{Task{TelepathyEnabled: true, ChatSessionID: "c"}, true},
		{Task{TelepathyEnabled: true}, false},
		{Task{IssueID: "i"}, false},
	} {
		if got := telepathyAvailable(tc.task); got != tc.want {
			t.Errorf("telepathyAvailable(%+v) = %v, want %v", tc.task, got, tc.want)
		}
	}
}

// fakeTelepathyServer stands in for the Multica server's daemon routes.
type fakeTelepathyServer struct {
	mu      sync.Mutex
	sends   []map[string]any
	waitHit int
	answer  bool
}

func (f *fakeTelepathyServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/telepathy"):
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.sends = append(f.sends, body)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "tp-1"})
	case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/telepathy/tp-1/reply"):
		f.waitHit++
		if f.answer {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "tp-1", "status": "answered",
				"reply": map[string]any{"content": "482913", "author_name": "Sam", "sensitive": true, "delivery": "wait"}})
			return
		}
		// The real server holds the request for ?wait seconds.
		if secs, err := strconv.Atoi(r.URL.Query().Get("wait")); err == nil {
			time.Sleep(time.Duration(secs) * time.Second)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "tp-1", "status": "open", "run_live": true})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func callTelepathyMCP(t *testing.T, s *telepathyMCPServer, body string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var decoded map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return decoded
}

func toolText(t *testing.T, response map[string]any) (string, bool) {
	t.Helper()
	result, ok := response["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in %v", response)
	}
	content := result["content"].([]any)
	return content[0].(map[string]any)["text"].(string), result["isError"] == true
}

// A run without a managed config loads the runtime's own MCP servers. Only
// Claude Code can take ours beside them; elsewhere the tools stay away.
func TestTelepathyToolsNeverReplaceTheRuntimesOwnServers(t *testing.T) {
	for _, tc := range []struct {
		provider, config string
		extra, want      bool
	}{
		{"claude", "", false, true},
		{"codex", "", false, false},
		{"codex", "null", false, false},
		{"codex", `{"mcpServers":{}}`, false, true},
		{"codex", "", true, true},
	} {
		if got := telepathyToolsFit(tc.provider, json.RawMessage(tc.config), tc.extra); got != tc.want {
			t.Errorf("telepathyToolsFit(%s, %q, %t) = %t, want %t", tc.provider, tc.config, tc.extra, got, tc.want)
		}
	}
	if newTelepathyMCPHandler(Task{ID: "task-1", IssueID: "i"}, NewClient("http://127.0.0.1"), discardLogger()) != nil {
		t.Error("a server without Telepathy got the tools")
	}
}

func TestTelepathyMCPSendReturnsAtOnce(t *testing.T) {
	fake := &fakeTelepathyServer{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	s := &telepathyMCPServer{taskID: "task-1", client: NewClient(srv.URL)}

	list := callTelepathyMCP(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	tools := list["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 2 || tools[0].(map[string]any)["name"] != "telepathy_send" {
		t.Fatalf("tools = %v", tools)
	}

	text, isErr := toolText(t, callTelepathyMCP(t, s,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"telepathy_send","arguments":{"message":"Code?","sensitive_reply":true}}}`))
	if isErr || !strings.Contains(text, "tp-1") || !strings.Contains(text, "Keep working") {
		t.Fatalf("send result %q (error %v)", text, isErr)
	}
	if len(fake.sends) != 1 || fake.sends[0]["source"] != "tool" || fake.sends[0]["sensitive_reply"] != true || fake.sends[0]["content"] != "Code?" || fake.sends[0]["kind"] != "ask" {
		t.Fatalf("server got %v", fake.sends)
	}
	if fake.waitHit != 0 {
		t.Fatal("send waited for a reply")
	}

	_, isErr = toolText(t, callTelepathyMCP(t, s,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"telepathy_send","arguments":{"message":"  "}}}`))
	if !isErr {
		t.Fatal("an empty message must be a tool error")
	}

	// A share returns at once too, and says a reply is optional.
	text, isErr = toolText(t, callTelepathyMCP(t, s,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"telepathy_send","arguments":{"message":"Heads up: the bucket is 90% full.","kind":"share"}}}`))
	if isErr || !strings.HasPrefix(text, "Shared") || !strings.Contains(text, "if they reply") {
		t.Fatalf("share result %q (error %v)", text, isErr)
	}
	if len(fake.sends) != 2 || fake.sends[1]["kind"] != "share" {
		t.Fatalf("server got %v", fake.sends)
	}
	for _, args := range []string{`{"message":"x","kind":"poll"}`, `{"message":"x","kind":"share","sensitive_reply":true}`} {
		if _, isErr := toolText(t, callTelepathyMCP(t, s,
			`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"telepathy_send","arguments":`+args+`}}`)); !isErr {
			t.Fatalf("%s must be a tool error", args)
		}
	}
	if len(fake.sends) != 2 {
		t.Fatalf("a refused call reached the server: %v", fake.sends)
	}
}

func TestTelepathyMCPWaitReturnsTheReply(t *testing.T) {
	fake := &fakeTelepathyServer{answer: true}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	s := &telepathyMCPServer{taskID: "task-1", client: NewClient(srv.URL)}
	text, isErr := toolText(t, callTelepathyMCP(t, s,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"telepathy_wait","arguments":{"id":"tp-1","timeout_seconds":5}}}`))
	if isErr || !strings.HasPrefix(text, "Reply from Sam (sensitive") || !strings.HasSuffix(text, "482913") {
		t.Fatalf("wait result %q", text)
	}
}

func TestTelepathyMCPWaitTimesOut(t *testing.T) {
	fake := &fakeTelepathyServer{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	s := &telepathyMCPServer{taskID: "task-1", client: NewClient(srv.URL)}
	text, isErr := toolText(t, callTelepathyMCP(t, s,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"telepathy_wait","arguments":{"id":"tp-1","timeout_seconds":1}}}`))
	if isErr || !strings.HasPrefix(text, "No reply within") {
		t.Fatalf("wait result %q", text)
	}
	if fake.waitHit != 1 {
		t.Fatalf("wait made %d requests, want one held request", fake.waitHit)
	}
}

func TestTelepathyMarkersSendThroughTheDaemonRoute(t *testing.T) {
	fake := &fakeTelepathyServer{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	r := newTaskTelepathyMarkers(Task{ID: "task-1", IssueID: "i", TelepathyEnabled: true}, "claude", NewClient(srv.URL), discardLogger())
	r.Feed("text", "⟪telepathy⟫ Which branch?\n")
	r.Wait(5 * time.Second)
	r.Feed("text", "⟪telepathy:share⟫ Tests pass on main.\n")
	r.Wait(5 * time.Second)
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.sends) != 2 || fake.sends[0]["source"] != "marker" || fake.sends[0]["content"] != "Which branch?" || fake.sends[0]["kind"] != "ask" ||
		fake.sends[1]["content"] != "Tests pass on main." || fake.sends[1]["kind"] != "share" {
		t.Fatalf("server got %v", fake.sends)
	}
	if newTaskTelepathyMarkers(Task{ID: "task-2"}, "claude", NewClient(srv.URL), discardLogger()) != nil {
		t.Fatal("a task without Telepathy got a marker reader")
	}
}

// Thinking is read only on runtimes verified to stream it as text. Claude
// Code's thinking arrives empty (signature only), so a marker there must be
// in the written-out text.
func TestTelepathyMarkersReadThinkingOnlyWhereVerbatim(t *testing.T) {
	for _, tc := range []struct {
		provider string
		want     int
	}{
		{"claude", 1},
		{"codex", 1},
		{"omp", 2},
	} {
		fake := &fakeTelepathyServer{}
		srv := httptest.NewServer(fake)
		r := newTaskTelepathyMarkers(Task{ID: "task-1", IssueID: "i", TelepathyEnabled: true}, tc.provider, NewClient(srv.URL), discardLogger())
		r.Feed("thinking", "⟪telepathy⟫ From thinking?\n")
		r.Feed("text", "⟪telepathy⟫ From text?\n")
		r.Wait(5 * time.Second)
		fake.mu.Lock()
		got := len(fake.sends)
		fake.mu.Unlock()
		srv.Close()
		if got != tc.want {
			t.Errorf("%s: sent %d, want %d", tc.provider, got, tc.want)
		}
	}
}
