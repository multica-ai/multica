package agentsapiruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestStreamRecoversWhenHeartbeatsStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		remote, err := newAPI("https://agents.example.test", "test", "")
		if err != nil {
			t.Fatal(err)
		}
		remote.client.Transport = steerRoundTrip(func(req *http.Request) (*http.Response, error) {
			reader, writer := io.Pipe()
			go func() {
				defer writer.Close()
				for range 8 {
					time.Sleep(15 * time.Second)
					if _, err := fmt.Fprint(writer, ": heartbeat\n\n"); err != nil {
						return
					}
				}
				<-req.Context().Done()
			}()
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: reader}, nil
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		start := time.Now()
		err = remote.streamEvents(ctx, "/events/stream", "prior", func(streamFrame) error {
			t.Fatal("heartbeat advanced the event cursor")
			return nil
		})
		if !errors.Is(err, errStreamIdle) || ctx.Err() != nil || time.Since(start) != 3*time.Minute {
			t.Fatalf("stream closed after %s, stream error %v, parent error %v", time.Since(start), err, ctx.Err())
		}
	})
}

func TestSilentStreamHeadersReleaseRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		remote, err := newAPI("https://agents.example.test", "test", "")
		if err != nil {
			t.Fatal(err)
		}
		remote.client.Transport = steerRoundTrip(func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		start := time.Now()
		err = remote.streamEvents(ctx, "/events/stream", "prior", nil)
		if !errors.Is(err, errStreamIdle) || ctx.Err() != nil || time.Since(start) != streamReadTimeout {
			t.Fatalf("waiting for headers took %s, stream error %v, parent error %v", time.Since(start), err, ctx.Err())
		}
	})
}

func TestReadEventStreamParsesPersistentAndPreviewFrames(t *testing.T) {
	input := strings.Join([]string{
		": heartbeat\r\n\r\n",
		"id: answer\r\nevent: agent.message\r\ndata: {\"id\":\"answer\",\"type\":\"agent.message\"}\r\n\r\n",
		"event: event_start\n",
		"data: {\"type\":\"event_start\",\"event\":{\"id\":\"preview\",\"type\":\"agent.thinking\"}}\n\n",
		"event: event_delta\n",
		"data: {\"type\":\"event_delta\",\"event_id\":\"preview\",\"delta\":{\"type\":\"content_delta\",\"content\":{\"type\":\"text\",\"text\":\"step\"}}}\n\n",
	}, "")

	var frames []streamFrame
	if err := readEventStream(strings.NewReader(input), func(frame streamFrame) error {
		frames = append(frames, frame)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(frames) != 3 {
		t.Fatalf("got %d frames, want 3: %+v", len(frames), frames)
	}
	if frames[0].ID != "answer" || frames[0].Event != "agent.message" ||
		!json.Valid(frames[0].Data) {
		t.Fatalf("invalid persistent frame: %+v", frames[0])
	}
	if frames[1].Event != "event_start" || frames[2].Event != "event_delta" {
		t.Fatalf("preview frame types lost: %+v", frames)
	}
}

func TestAgentStreamUsesAfterCursor(t *testing.T) {
	var requested bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = true
		if r.Header.Get("Authorization") != "Bearer agents-test" ||
			r.Header.Get("Accept") != "text/event-stream" ||
			r.URL.Query().Get("after") != "ack" {
			t.Errorf("unexpected stream request: headers=%v query=%s", r.Header, r.URL.RawQuery)
		}
		if got := r.URL.Query()["event_deltas[]"]; len(got) != 2 ||
			got[0] != "agent.message" || got[1] != "agent.thinking" {
			t.Errorf("unexpected delta subscription: %v", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "id: answer\nevent: agent.message\ndata: {\"id\":\"answer\",\"type\":\"agent.message\"}\n\n")
	}))
	defer server.Close()

	remote, err := newAPI(server.URL, "agents-test", "")
	if err != nil {
		t.Fatal(err)
	}
	var got []streamFrame
	if err := remote.streamEvents(context.Background(), "/sessions/sess/events/stream", "ack", func(frame streamFrame) error {
		got = append(got, frame)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !requested || len(got) != 1 || got[0].ID != "answer" {
		t.Fatalf("requested=%v frames=%+v", requested, got)
	}
}

func TestStreamPreviewAndPersistentSuffixUseRunMessageTypes(t *testing.T) {
	var mu sync.Mutex
	var messages []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/daemon/tasks/task-a/messages" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body struct {
			Messages []map[string]any `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		mu.Lock()
		messages = append(messages, body.Messages...)
		mu.Unlock()
		_, _ = fmt.Fprint(w, `{}`)
	}))
	defer server.Close()

	bridge, err := New(Config{
		MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: "a0000000-0000-4000-8000-000000000001",
		APIURL: server.URL, APIToken: "agents-test", StateDir: t.TempDir(),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	current := &run{
		TaskID: "task-a", SessionID: "sess_a", Phase: "running", Cursor: "input",
	}
	bridge.state = &journal{Runs: []*run{current}}
	bridge.preview = make(map[previewKey]previewBuffer)
	ctx := context.Background()
	for _, tc := range []struct{ eventID, eventType, wantType string }{
		{"thought", "agent.thinking", "thinking"},
		{"answer", "agent.message", "text"},
	} {
		t.Run(tc.wantType, func(t *testing.T) {
			firstSeq := current.Seq + 1
			send := func(name, data string) {
				t.Helper()
				if err := bridge.handleStreamFrame(ctx, current, streamFrame{Event: name, Data: json.RawMessage(data)}); err != nil {
					t.Fatal(err)
				}
			}
			assertMessage := func(seq int, content string) {
				t.Helper()
				mu.Lock()
				defer mu.Unlock()
				if len(messages) != seq || messages[seq-1]["type"] != tc.wantType ||
					messages[seq-1]["content"] != content || messages[seq-1]["seq"] != float64(seq) {
					t.Fatalf("wanted %s at seq %d with content %q, got %+v", tc.wantType, seq, content, messages)
				}
			}
			send("event_start", fmt.Sprintf(`{"event":{"id":%q,"type":%q}}`, tc.eventID, tc.eventType))
			send("event_delta", fmt.Sprintf(`{"event_id":%q,"delta":{"type":"content_delta","content":{"type":"text","text":"hello "}}}`, tc.eventID))
			if err := bridge.flushPreviews(ctx, current.TaskID); err != nil {
				t.Fatal(err)
			}
			assertMessage(firstSeq, "hello ")

			send(tc.eventType, fmt.Sprintf(`{"id":%q,"type":%q,"content":[{"type":"text","text":"hello world"}]}`, tc.eventID, tc.eventType))
			assertMessage(firstSeq+1, "world")
			if _, previewed := current.Preview[tc.eventID]; previewed {
				t.Fatalf("completed event %q still has a preview", tc.eventID)
			}
		})
	}
	if current.Output != "hello world" {
		t.Fatalf("output=%q, want full answer", current.Output)
	}
}

func TestRecoverFromUnrenderedStreamEvent(t *testing.T) {
	var delivered int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sessions/sess/events":
			events := []event{
				{ID: "earlier", Type: "agent.message"},
				{ID: "checkpoint", Type: "session.status_running"},
				{ID: "end", Type: "session.status_idle"},
			}
			events[2].StopReason.Type = "end_turn"
			filter := r.URL.Query()["types[]"]
			var visible []event
			for _, e := range events {
				if len(filter) == 0 || slices.Contains(filter, e.Type) {
					visible = append(visible, e)
				}
			}
			_ = json.NewEncoder(w).Encode(eventPage{Data: visible})
		case "/api/daemon/tasks/task/complete":
			delivered++
			_, _ = fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	remote := &api{base: server.URL, client: server.Client()}
	current := &run{
		TaskID: "task", SessionID: "sess", Phase: "running", Started: true, Output: "original",
		Page: "earlier-snapshot", PageOffset: 1, FoundCursor: true,
	}
	b := &Bridge{
		multica: remote, remote: remote, path: filepath.Join(t.TempDir(), "journal"),
		state: &journal{Runs: []*run{current}},
	}
	frame := streamFrame{ID: "checkpoint", Event: "session.status_running", Data: json.RawMessage(`{"id":"checkpoint","type":"session.status_running"}`)}
	if err := b.handleStreamFrame(context.Background(), current, frame); err != nil {
		t.Fatal(err)
	}
	if current.Page != "" || current.PageOffset != 0 || current.FoundCursor {
		t.Fatal("a newer streamed checkpoint must discard the previous history scan position")
	}
	if err := b.events(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	if delivered != 1 || current.Output != "original" || len(b.state.Runs) != 0 {
		t.Fatalf("delivered=%d output=%q remaining=%d", delivered, current.Output, len(b.state.Runs))
	}
}

func TestLoadFilteredHistoryCheckpoint(t *testing.T) {
	raw := []byte(`{"binding":"b","runs":[{"task_id":"t","session_id":"s","phase":"running","cursor":"ack","page":"filtered-snapshot","page_offset":2,"found_cursor":true}]}`)
	j, err := decodeJournal(raw, "b")
	if err != nil {
		t.Fatal(err)
	}
	r := j.Runs[0]
	if r.Cursor != "ack" || r.Page != "" || r.PageOffset != 0 || r.FoundCursor {
		t.Fatalf("cursor=%q page=%q offset=%d found=%t", r.Cursor, r.Page, r.PageOffset, r.FoundCursor)
	}
}

func TestRunStreamsDeltasAndCompletesWithoutHistoryPolling(t *testing.T) {
	var mu sync.Mutex
	var messages []map[string]any
	var output string
	historyReads := 0
	completed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "POST /api/daemon/register":
			_, _ = fmt.Fprint(w, `{"runtimes":[{"id":"runtime_a","provider":"agents_api"}]}`)
		case "POST /api/daemon/heartbeat", "POST /api/daemon/tasks/task-a/session":
			_, _ = fmt.Fprint(w, `{}`)
		case "GET /api/daemon/tasks/task-a/status":
			_, _ = fmt.Fprint(w, `{"status":"running"}`)
		case "GET /v1/agents-api/sessions/sess_a/events/stream":
			if r.URL.Query().Get("after") != "input" {
				t.Errorf("stream after=%q, want input", r.URL.Query().Get("after"))
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "event: event_start\ndata: {\"type\":\"event_start\",\"event\":{\"id\":\"answer\",\"type\":\"agent.message\"}}\n\n")
			_, _ = fmt.Fprint(w, "event: event_delta\ndata: {\"type\":\"event_delta\",\"event_id\":\"answer\",\"delta\":{\"type\":\"content_delta\",\"content\":{\"type\":\"text\",\"text\":\"hello \"}}}\n\n")
			_, _ = fmt.Fprint(w, "event: event_delta\ndata: {\"type\":\"event_delta\",\"event_id\":\"answer\",\"delta\":{\"type\":\"content_delta\",\"content\":{\"type\":\"text\",\"text\":\"world\"}}}\n\n")
			_, _ = fmt.Fprint(w, "id: answer\nevent: agent.message\ndata: {\"id\":\"answer\",\"type\":\"agent.message\",\"content\":[{\"type\":\"text\",\"text\":\"hello world\"}]}\n\n")
			_, _ = fmt.Fprint(w, "id: idle\nevent: session.status_idle\ndata: {\"id\":\"idle\",\"type\":\"session.status_idle\",\"stop_reason\":{\"type\":\"end_turn\"}}\n\n")
		case "GET /v1/agents-api/sessions/sess_a/events":
			historyReads++
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		case "POST /api/daemon/tasks/task-a/messages":
			var body struct {
				Messages []map[string]any `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			messages = append(messages, body.Messages...)
			_, _ = fmt.Fprint(w, `{}`)
		case "POST /api/daemon/tasks/task-a/complete":
			var body struct {
				Output string `json:"output"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			output = body.Output
			close(completed)
			_, _ = fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	bridge, err := New(Config{
		MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: "a0000000-0000-4000-8000-000000000001",
		APIURL: server.URL, APIToken: "agents-test", StateDir: t.TempDir(),
		PollInterval:       10 * time.Millisecond,
		SSEPreviewInterval: 10 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	current := &run{
		TaskID: "task-a", SessionID: "sess_a", ThreadID: "thread_a", Phase: "running",
		Cursor: "input", InputEventID: "input", Started: true, Deadline: time.Now().Add(time.Minute),
	}
	if err := save(bridge.path, &journal{Binding: bridge.binding(), RuntimeID: "runtime_a", Runs: []*run{current}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bridge.Run(ctx) }()
	select {
	case <-completed:
	case <-time.After(5 * time.Second):
		t.Fatal("streamed run did not complete")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if output != "hello world" || historyReads != 0 {
		t.Fatalf("output=%q historyReads=%d", output, historyReads)
	}
	if len(messages) != 1 || messages[0]["content"] != "hello world" {
		t.Fatalf("预览合并且持久事件只补空后缀，实际消息：%+v", messages)
	}
}

func TestStreamFailureFallsBackToHistoryFromAfterCursor(t *testing.T) {
	var mu sync.Mutex
	var output string
	historyAfter := ""
	completed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "POST /api/daemon/register":
			_, _ = fmt.Fprint(w, `{"runtimes":[{"id":"runtime_a","provider":"agents_api"}]}`)
		case "POST /api/daemon/heartbeat", "POST /api/daemon/tasks/task-a/session", "POST /api/daemon/tasks/task-a/messages":
			_, _ = fmt.Fprint(w, `{}`)
		case "GET /api/daemon/tasks/task-a/status":
			_, _ = fmt.Fprint(w, `{"status":"running"}`)
		case "GET /v1/agents-api/sessions/sess_a/events/stream":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprint(w, `{"error":{"message":"stream unavailable"}}`)
		case "GET /v1/agents-api/sessions/sess_a/events":
			historyAfter = r.URL.Query().Get("page")
			_, _ = fmt.Fprint(w, `{"data":[{"id":"input","type":"user.message"},{"id":"answer","type":"agent.message","content":[{"type":"text","text":"recovered"}]},{"id":"idle","type":"session.status_idle","stop_reason":{"type":"end_turn"}}]}`)
		case "POST /api/daemon/tasks/task-a/complete":
			var body struct {
				Output string `json:"output"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			output = body.Output
			close(completed)
			_, _ = fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	bridge, err := New(Config{
		MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: "a0000000-0000-4000-8000-000000000001",
		APIURL: server.URL, APIToken: "agents-test", StateDir: t.TempDir(),
		PollInterval: 10 * time.Millisecond, SSEPreviewInterval: 10 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	current := &run{
		TaskID: "task-a", SessionID: "sess_a", ThreadID: "thread_a", Phase: "running",
		Cursor: "input", InputEventID: "input", Started: true, Deadline: time.Now().Add(time.Minute),
	}
	if err := save(bridge.path, &journal{Binding: bridge.binding(), RuntimeID: "runtime_a", Runs: []*run{current}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bridge.Run(ctx) }()
	select {
	case <-completed:
	case <-time.After(5 * time.Second):
		t.Fatal("history fallback did not complete the run")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if output != "recovered" || historyAfter != "" {
		t.Fatalf("output=%q page=%q", output, historyAfter)
	}
}

func TestStreamReconnectUsesAdvancedAfterCursor(t *testing.T) {
	var mu sync.Mutex
	streamRequests := 0
	secondAfter := ""
	secondStream := make(chan struct{})
	completed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "POST /api/daemon/register":
			_, _ = fmt.Fprint(w, `{"runtimes":[{"id":"runtime_a","provider":"agents_api"}]}`)
		case "POST /api/daemon/heartbeat", "POST /api/daemon/tasks/task-a/session", "POST /api/daemon/tasks/task-a/messages":
			_, _ = fmt.Fprint(w, `{}`)
		case "GET /api/daemon/tasks/task-a/status":
			_, _ = fmt.Fprint(w, `{"status":"running"}`)
		case "GET /v1/agents-api/sessions/sess_a/events/stream":
			streamRequests++
			if streamRequests == 1 {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = fmt.Fprint(w, `{"error":{"message":"reconnect"}}`)
				return
			}
			secondAfter = r.URL.Query().Get("after")
			close(secondStream)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "id: idle\nevent: session.status_idle\ndata: {\"id\":\"idle\",\"type\":\"session.status_idle\",\"stop_reason\":{\"type\":\"end_turn\"}}\n\n")
		case "GET /v1/agents-api/sessions/sess_a/events":
			_, _ = fmt.Fprint(w, `{"data":[{"id":"input","type":"user.message"},{"id":"answer","type":"agent.message","content":[{"type":"text","text":"from history"}]}]}`)
		case "POST /api/daemon/tasks/task-a/complete":
			close(completed)
			_, _ = fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	bridge, err := New(Config{
		MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: "a0000000-0000-4000-8000-000000000001",
		APIURL: server.URL, APIToken: "agents-test", StateDir: t.TempDir(),
		PollInterval: 10 * time.Millisecond, SSEPreviewInterval: 10 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	current := &run{
		TaskID: "task-a", SessionID: "sess_a", ThreadID: "thread_a", Phase: "running",
		Cursor: "input", InputEventID: "input", Started: true, Deadline: time.Now().Add(time.Minute),
	}
	if err := save(bridge.path, &journal{Binding: bridge.binding(), RuntimeID: "runtime_a", Runs: []*run{current}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bridge.Run(ctx) }()
	select {
	case <-secondStream:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not reconnect after history fallback")
	}
	select {
	case <-completed:
	case <-time.After(5 * time.Second):
		t.Fatal("reconnected stream did not complete the run")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if secondAfter != "answer" {
		t.Fatalf("reconnect after=%q, want answer", secondAfter)
	}
}
