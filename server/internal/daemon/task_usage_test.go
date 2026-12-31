package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestFreshRetryCannotConfirmZeroUsage(t *testing.T) {
	first := agent.Result{Status: "failed", SessionID: "old"}
	retry := agent.Result{Status: "failed", SessionID: "new", QuotaRefusedModel: "test-model"}
	got, _ := reconcileFreshRetryResult(first, nil, 0, retry, 0, nil)
	if got.SessionID != "new" || got.QuotaRefusedModel != "" {
		t.Fatalf("retry's refusal must not establish usage for the first attempt: %+v", got)
	}
}

func TestRunTaskQuotaRefusalUsage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	const quota = `{"event":"result","result":{"status":"ERROR","error":"RESOURCE_EXHAUSTED: Quota exceeded for quota group"}}`
	const input = `{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}`
	const refusal = `{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"error_message"}}`
	const unknown = `{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"other"}}`
	const progress = `{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response"}}`
	const usage = `{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"tool","usage":{"input_tokens":120,"output_tokens":12}}}`
	zero := []TaskUsageEntry{{Provider: "antigravity", Model: "unknown", QuotaRefused: true}}
	for _, tc := range []struct {
		name   string
		events []string
		quota  bool
		want   []TaskUsageEntry
	}{
		{"pre-turn refusal", []string{quota}, true, zero},
		{"input only", []string{input, quota}, true, zero},
		{"input and provider error", []string{input, refusal, quota}, true, zero},
		{"incomplete usage", []string{input, `{"event":"result","result":{"status":"ERROR","error":"RESOURCE_EXHAUSTED: Quota exceeded","usage":{"total_tokens":15}}}`}, true, nil},
		{"unknown step", []string{input, unknown, quota}, true, nil},
		{"missing step", []string{`{"event":"step_update"}`, quota}, true, nil},
		{"earlier activity overwritten by error", []string{input, progress, refusal, quota}, true, nil},
		{"refusal with usage", []string{usage, quota}, true, []TaskUsageEntry{{Provider: "antigravity", Model: "unknown", InputTokens: 120, OutputTokens: 12}}},
		{"refusal after progress without usage", []string{progress, quota}, true, nil},
		{"interrupted without usage", []string{progress}, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			fake := filepath.Join(t.TempDir(), "agy")
			script := "#!/bin/sh\n" + `case "$*" in *--version*) echo '1.1.8'; exit 0;; esac` + "\n"
			for _, event := range tc.events {
				script += "printf '%s\\n' '" + event + "'\n"
			}
			writeTestExecutable(t, fake, []byte(script+"exit 1\n"))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			d := &Daemon{
				client: NewClient(srv.URL), logger: logger,
				workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
				runtimeIndex: map[string]Runtime{"test-rt": {ID: "test-rt", Provider: "antigravity"}},
				cfg: Config{
					WorkspacesRoot: t.TempDir(), AgentTimeout: 5 * time.Second, ServerBaseURL: srv.URL,
					Agents: map[string]AgentEntry{"antigravity": {Path: fake}},
				},
			}
			task := Task{
				ID: "test-task", WorkspaceID: "test-ws", RuntimeID: "test-rt", IssueID: "test-issue",
				AgentID: "test-agent", AuthToken: "mat_test_usage", Agent: &AgentData{ID: "test-agent", Name: "test"},
			}
			result, err := d.runTask(context.Background(), task, "antigravity", 0, logger)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != "blocked" || (result.FailureReason == taskfailure.ReasonAgentProviderQuotaLimit.String()) != tc.quota {
				t.Fatalf("unexpected result: %+v", result)
			}
			if !reflect.DeepEqual(result.Usage, tc.want) {
				t.Fatalf("usage = %+v, want %+v", result.Usage, tc.want)
			}
		})
	}
}

// A test-created Grok ACP process carries provider cost through the real
// backend and runTask conversion, without an installed CLI or model account.
const taskUsageGrokFixture = `#!/bin/sh
case "$*" in *--version*) echo '1.0.0'; exit 0;; esac
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"authMethods":[{"id":"cached_token","name":"Test authentication"}],"agentCapabilities":{"mcpCapabilities":{"http":true,"sse":true}}}}\n' "$id";;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"test-session","models":{"currentModelId":"grok-4.6","availableModels":[{"modelId":"grok-4.6","name":"Test model"}]}}}\n' "$id";;
    *'"method":"session/prompt"'*)
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}}}'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","_meta":{"modelId":"grok-4.6","usage":{"inputTokens":FIXTURE_INPUT,"costUsdTicks":FIXTURE_COST}}}}\n' "$id";;
    *) if [ -n "$id" ]; then printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"; fi;;
  esac
done
`

func TestRunTaskPreservesProviderCostWithoutTokens(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	for _, tc := range []struct {
		name        string
		input, cost int64
		want        []TaskUsageEntry
	}{
		{"cost_only", 0, 100000000, []TaskUsageEntry{{Provider: "grok", Model: "grok-4.6", CostUSDTicks: 100000000}}},
		{"tokens_and_cost", 10, 100000000, []TaskUsageEntry{{Provider: "grok", Model: "grok-4.6", InputTokens: 10, CostUSDTicks: 100000000}}},
		{"tokens_only", 10, 0, []TaskUsageEntry{{Provider: "grok", Model: "grok-4.6", InputTokens: 10}}},
		{"empty", 0, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			fake := filepath.Join(t.TempDir(), "grok-fixture")
			script := strings.NewReplacer("FIXTURE_INPUT", fmt.Sprint(tc.input), "FIXTURE_COST", fmt.Sprint(tc.cost)).Replace(taskUsageGrokFixture)
			writeTestExecutable(t, fake, []byte(script))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			d := &Daemon{
				client: NewClient(srv.URL), logger: logger,
				workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
				runtimeIndex: map[string]Runtime{"test-rt": {ID: "test-rt", Provider: "grok"}},
				cfg: Config{
					WorkspacesRoot: t.TempDir(), AgentTimeout: 5 * time.Second, ServerBaseURL: srv.URL,
					Agents: map[string]AgentEntry{"grok": {Path: fake}},
				},
			}
			task := Task{
				ID: "test-task", WorkspaceID: "test-ws", RuntimeID: "test-rt", IssueID: "test-issue",
				AgentID: "test-agent", AuthToken: "mat_test_usage",
				Agent: &AgentData{ID: "test-agent", Name: "test", Model: "grok-4.6"},
			}
			result, err := d.runTask(context.Background(), task, "grok", 0, logger)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != "completed" || result.Comment != "done" {
				t.Fatalf("unexpected result: %+v", result)
			}
			if !reflect.DeepEqual(result.Usage, tc.want) {
				t.Fatalf("usage = %+v, want %+v", result.Usage, tc.want)
			}
		})
	}
}

func TestTaskUsageEntriesPreserveQoderCredits(t *testing.T) {
	first := map[string]agent.TokenUsage{"dfmodel": {CreditsMicros: new(int64(1_001_397))}}
	next := map[string]agent.TokenUsage{
		"dfmodel": {CreditsMicros: new(int64(12_541_946))},
		"free":    {CreditsMicros: new(int64(0))},
		"empty":   {},
	}
	entries := taskUsageEntries("qoderclicn", mergeUsage(first, next))
	if len(entries) != 2 || entries[0].Model != "dfmodel" || entries[1].Model != "free" {
		t.Fatalf("unexpected usage entries: %+v", entries)
	}
	if *first["dfmodel"].CreditsMicros != 1_001_397 {
		t.Fatal("merge modified the prior usage snapshot")
	}
	data, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Credits *int64 `json:"credits_micros"`
		Cost    *int64 `json:"cost_usd_ticks"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	if rows[0].Credits == nil || *rows[0].Credits != 13_543_343 || rows[0].Cost != nil ||
		rows[1].Credits == nil || *rows[1].Credits != 0 {
		t.Fatalf("expected provider credits independent of USD, got %s", data)
	}
}

func TestMergeUsageRejectsCreditOverflow(t *testing.T) {
	usage := map[string]agent.TokenUsage{"m": {CreditsMicros: new(int64(1 << 62)), OutputTokens: 1}}
	got := mergeUsage(usage, usage)["m"]
	if got.CreditsMicros != nil || got.OutputTokens != 2 {
		t.Fatalf("overflow should drop only the invalid total: %+v", got)
	}
}
