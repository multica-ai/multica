package agentsapiruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestParseAgentConfigUsesAgentsAPIID(t *testing.T) {
	for _, raw := range []string{
		`{"agent_id":"agent_a","environment_id":"env_a"}`,
		`{"agent_id":"agent_a","environment_id":"env_a","qoder_agent_id":"agent_old"}`,
	} {
		cfg, err := ParseAgentConfig(json.RawMessage(raw))
		if err != nil || cfg.AgentID != "agent_a" {
			t.Fatalf("parse %s: got %+v, %v", raw, cfg, err)
		}
	}
	if _, err := ParseAgentConfig(json.RawMessage(`{"qoder_agent_id":"agent_a"}`)); err == nil {
		t.Fatal("foreign ID accepted as an Agents API binding")
	}
}

func TestManagedBridgeRegistersOnlyItsOwnRuntime(t *testing.T) {
	const ws = "a0000000-0000-4000-8000-000000000001"
	const daemonID = "agents-api-managed-" + ws
	for _, tc := range []struct {
		provider, id string
		accepted     bool
	}{
		{Provider, "original", true},
		{"qoder_cloud", "original", false},
		{Provider, "replacement", false},
	} {
		t.Run(tc.provider+"-"+tc.id, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Workspace string `json:"workspace_id"`
					Daemon    string `json:"daemon_id"`
					Runtimes  []struct {
						Type string
						Mode string `json:"runtime_mode"`
					} `json:"runtimes"`
				}
				if r.Method != "POST" || r.URL.Path != "/api/daemon/register" || r.Header.Get("Authorization") != "Bearer service-token" ||
					r.Header.Get("X-Client-Capabilities") != protocol.DaemonCapabilitySourceContextQuickCreateV1 ||
					json.NewDecoder(r.Body).Decode(&body) != nil || body.Workspace != ws || body.Daemon != daemonID ||
					len(body.Runtimes) != 1 || body.Runtimes[0].Type != Provider || body.Runtimes[0].Mode != "cloud" {
					t.Error("incorrect managed runtime registration")
				}
				fmt.Fprintf(w, `{"runtimes":[{"provider":%q,"id":%q}]}`, tc.provider, tc.id)
			}))
			defer server.Close()
			api, err := newAPI(server.URL, "service-token", ws)
			if err != nil {
				t.Fatal(err)
			}
			b := Bridge{cfg: Config{DaemonID: daemonID, WorkspaceID: ws}, multica: api, state: &journal{RuntimeID: "original", Runs: []*run{{TaskID: "active"}}}}
			err = b.register(context.Background(), "")
			if (err == nil) != tc.accepted || b.state.RuntimeID != "original" {
				t.Fatalf("register returned %v, runtime %q", err, b.state.RuntimeID)
			}
		})
	}
}

func TestReloadLimitsWithoutRestartingBridge(t *testing.T) {
	bridge := &Bridge{cfg: Config{MaxConcurrency: 2, RunTimeout: time.Hour}}
	calls := 0
	bridge.cfg.ReloadLimits = func(context.Context) (int, time.Duration, error) {
		calls++
		return 5, 90 * time.Minute, nil
	}
	if err := bridge.reloadLimits(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || bridge.cfg.MaxConcurrency != 5 || bridge.cfg.RunTimeout != 90*time.Minute {
		t.Fatalf("limits not refreshed: calls=%d config=%+v", calls, bridge.cfg)
	}
}

func TestMaxConcurrencyLimitAllowsThousand(t *testing.T) {
	if MaxConcurrencyLimit != 1000 {
		t.Fatalf("concurrency limit = %d, want 1000", MaxConcurrencyLimit)
	}
	cfg := Config{
		MulticaURL:     "http://127.0.0.1:1",
		MulticaToken:   "multica-token",
		WorkspaceID:    "a0000000-0000-4000-8000-000000000001",
		APIURL:         "http://127.0.0.1:1",
		APIToken:       "agents-token",
		StateDir:       t.TempDir(),
		MaxConcurrency: 1000,
	}
	if _, err := New(cfg, nil); err != nil {
		t.Fatalf("1000 concurrent runs rejected: %v", err)
	}
	cfg.MaxConcurrency = 1001
	if _, err := New(cfg, nil); err == nil {
		t.Fatal("1001 concurrent runs accepted")
	}
}

func TestReloadLimitsAcceptsThousandAndRejectsOverLimit(t *testing.T) {
	for _, tc := range []struct {
		limit int
		ok    bool
	}{
		{limit: 1000, ok: true},
		{limit: 1001, ok: false},
	} {
		bridge := &Bridge{cfg: Config{MaxConcurrency: 2, RunTimeout: time.Hour}}
		bridge.cfg.ReloadLimits = func(context.Context) (int, time.Duration, error) {
			return tc.limit, time.Hour, nil
		}
		err := bridge.reloadLimits(context.Background())
		if (err == nil) != tc.ok {
			t.Fatalf("reload limit %d: got %v, want ok=%v", tc.limit, err, tc.ok)
		}
		if tc.ok && bridge.cfg.MaxConcurrency != tc.limit {
			t.Fatalf("reload limit %d not applied: %+v", tc.limit, bridge.cfg)
		}
	}
}

func TestRunBridgesAgentsAPIEvents(t *testing.T) {
	const workspace = "a0000000-0000-4000-8000-000000000001"
	var mu sync.Mutex
	var completed string
	var messages []map[string]any
	var sent, pins int
	var live bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		write := func(v string) { _, _ = fmt.Fprint(w, v) }
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/agents-api/sessions":
			var body map[string]any
			if r.Header.Get("Authorization") != "Bearer agents-test" ||
				json.NewDecoder(r.Body).Decode(&body) != nil ||
				body["agent"] != "agent_a" || body["environment_id"] != "env_a" {
				t.Error("unexpected Agents API session request")
			}
			write(`{"id":"sess_a"}`)
		case "POST /v1/agents-api/sessions/sess_a/events":
			sent++
			if r.Header.Get("Idempotency-Key") != "multica:task-a" {
				t.Error("missing stable input idempotency key")
			}
			var body struct {
				Events []event `json:"events"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Events) != 1 ||
				body.Events[0].Type != "user.message" || body.Events[0].text() != "prompt" {
				t.Error("unexpected Agents API input")
			}
			if sent == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			write(`{"data":[{"id":"input","type":"user.message","session_thread_id":"thread_a"}]}`)
		case "GET /v1/agents-api/sessions/sess_a/events":
			q := r.URL.Query()
			if q.Has("after_id") || q.Has("order") {
				t.Error("unsupported Agents API history parameters")
			}
			if q.Get("page") == "" {
				write(`{"data":[{"id":"old-idle","type":"session.status_idle","stop_reason":{"type":"end_turn"}},{"id":"input","type":"user.message"}],"has_more":true,"next_page":"opaque"}`)
				return
			}
			switch q.Get("page") {
			case "opaque":
				if !live {
					write(`{"data":[{"id":"started","type":"session.input_status","input_event_id":"input","status":"started"},{"id":"use","type":"agent.mcp_tool_use","name":"lookup","input":{}}]}`)
					return
				}
				write(`{"data":[
					{"id":"use","type":"agent.mcp_tool_use","name":"lookup","input":{}},
					{"id":"result","type":"agent.mcp_tool_result","mcp_tool_use_id":"use","is_error":false,"structured_content":{"ok":true}}],
					"has_more":true,"next_page":"errors"}`)
			case "errors":
				write(`{"data":[
					{"id":"retry","type":"session.error","error":{"type":"model_overloaded_error","message":"Model service is overloaded."},"retry_status":{"type":"retrying","attempt":1,"next_retry_at":"2026-11-25T00:00:01Z"}},
					{"id":"child-error","type":"session.error","session_thread_id":"thread_child","error":{"message":"child stopped"},"retry_status":{"type":"exhausted"}}],
					"has_more":true,"next_page":"final"}`)
			case "final":
				write(`{"data":[
					{"id":"answer","type":"agent.message","session_thread_id":"thread_a","content":[{"type":"text","text":"done"}]},
					{"id":"idle","type":"session.status_idle","stop_reason":{"type":"end_turn"}}]}`)
			default:
				t.Errorf("unexpected page cursor %s", q.Get("page"))
			}
		case "GET /api/daemon/tasks/task-a/status":
			write(`{"status":"running"}`)
		case "POST /api/daemon/tasks/task-a/session":
			pins++
			if pins == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			write(`{}`)
		case "POST /api/daemon/tasks/task-a/messages":
			var body struct {
				Messages []map[string]any `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			messages = append(messages, body.Messages...)
			write(`{}`)
		case "POST /api/daemon/tasks/task-a/complete":
			var body struct {
				Output string `json:"output"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			completed = body.Output
			write(`{}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	bridge, err := New(Config{
		MulticaURL: server.URL, MulticaToken: "multica-test", WorkspaceID: workspace,
		APIURL: server.URL, APIToken: "agents-test",
		StateDir: t.TempDir(),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	current := &run{TaskID: "task-a", AgentID: "agent_a", EnvironmentID: "env_a", Phase: "prepared", Prompt: "prompt"}
	bridge.state = &journal{Runs: []*run{current}}
	if err := bridge.stepRun(context.Background(), current); err == nil || current.Phase != "created" || sent != 0 {
		t.Fatalf("failed pin must retry before sending: phase=%s posts=%d err=%v", current.Phase, sent, err)
	}

	if err := bridge.stepRun(context.Background(), current); err == nil || current.Phase != "sending" {
		t.Fatalf("first submission should be ambiguous and retryable: %v, %s", err, current.Phase)
	}
	bridge.state, err = readJournal(bridge.path, "")
	if err != nil {
		t.Fatal(err)
	}
	current = bridge.state.Runs[0]
	if err := bridge.stepRun(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if completed != "" || len(messages) != 1 {
		mu.Unlock()
		t.Fatalf("first snapshot completed too early: %q, %v", completed, messages)
	}
	live = true
	mu.Unlock()
	if err := bridge.stepRun(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if pins != 2 {
		t.Fatalf("expected one failed pin and one successful pin, got %d", pins)
	}
	if completed != "done" || sent != 2 || len(messages) != 5 {
		t.Fatalf("output=%q posts=%d messages=%v", completed, sent, messages)
	}
	if messages[0]["type"] != "tool_use" || messages[1]["type"] != "tool_result" ||
		messages[2]["type"] != "error" || messages[2]["idempotency_key"] != "agents-api:retry" ||
		messages[2]["content"] != "Model service is overloaded. (retrying, attempt 1)" ||
		messages[3]["type"] != "error" || messages[3]["content"] != "child stopped (thread_child)" ||
		messages[4]["type"] != "text" {
		t.Fatalf("unexpected event projection: %v", messages)
	}
	if messages[1]["call_id"] != "use" || messages[1]["output"] != `{"ok":true}` ||
		messages[1]["idempotency_key"] != "agents-api:result" {
		t.Fatalf("tool result lost its reference or payload: %v", messages[1])
	}
}
