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
)

// A test-created Qoder CN ACP process carries `_meta.quota` credits through
// the real qoderclicn backend and runTask conversion, matching the real
// qoderclicn --acp payload shape where top-level tokens are zero.
const taskUsageQoderCNFixture = `#!/bin/sh
case "$*" in *--version*) echo '1.2.6'; exit 0;; esac
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1}}\n' "$id";;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_qoder_cn","models":{"currentModelId":"auto","availableModels":[{"modelId":"auto","name":"Auto"},{"modelId":"qmodel_38max","name":"QModel 3.8 Max"}]}}}\n' "$id";;
    *'"method":"session/set_model"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id";;
    *'"method":"session/prompt"'*)
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/notification","params":{"sessionId":"ses_qoder_cn","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}}}'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":FIXTURE_INPUT,"outputTokens":0,"totalTokens":FIXTURE_INPUT,"cachedReadTokens":0,"cachedWriteTokens":0},"_meta":{"quota":{"token_count":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0},"model_usage":[{"model":"FIXTURE_MODEL","token_count":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}],"total_credits":FIXTURE_CREDITS,"credits_by_model":{"FIXTURE_MODEL":FIXTURE_CREDITS}}}}}\n' "$id";;
    *) if [ -n "$id" ]; then printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"; fi;;
  esac
done
`

func TestRunTaskPreservesQoderCreditsWithoutTokens(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	for _, tc := range []struct {
		name           string
		requestedModel string
		actualModel    string
		input          int64
		credits        string
		want           []TaskUsageEntry
		wantCreditsKey bool
	}{
		{
			name:           "credits_only_auto_model",
			requestedModel: "",
			actualModel:    "dfmodel",
			input:          0,
			credits:        "1.001397",
			want:           []TaskUsageEntry{{Provider: "qoderclicn", Model: "dfmodel", CreditsMicros: 1001397}},
			wantCreditsKey: true,
		},
		{
			name:           "credits_explicit_model",
			requestedModel: "qmodel_38max",
			actualModel:    "qmodel_38max",
			input:          0,
			credits:        "12.541945679999998",
			want:           []TaskUsageEntry{{Provider: "qoderclicn", Model: "qmodel_38max", CreditsMicros: 12541946}},
			wantCreditsKey: true,
		},
		{
			name:           "tokens_and_credits",
			requestedModel: "",
			actualModel:    "dfmodel",
			input:          42,
			credits:        "1.5",
			want:           []TaskUsageEntry{{Provider: "qoderclicn", Model: "dfmodel", InputTokens: 42, CreditsMicros: 1500000}},
			wantCreditsKey: true,
		},
		{
			name:           "tokens_only_omits_credits_json",
			requestedModel: "",
			actualModel:    "dfmodel",
			input:          42,
			credits:        "0",
			want:           []TaskUsageEntry{{Provider: "qoderclicn", Model: "dfmodel", InputTokens: 42}},
			wantCreditsKey: false,
		},
		{
			name:           "empty_zero_credits",
			requestedModel: "",
			actualModel:    "dfmodel",
			input:          0,
			credits:        "0",
			want:           nil,
			wantCreditsKey: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			fake := filepath.Join(t.TempDir(), "qoderclicn")
			script := strings.NewReplacer(
				"FIXTURE_INPUT", fmt.Sprint(tc.input),
				"FIXTURE_MODEL", tc.actualModel,
				"FIXTURE_CREDITS", tc.credits,
			).Replace(taskUsageQoderCNFixture)
			writeTestExecutable(t, fake, []byte(script))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			d := &Daemon{
				client: NewClient(srv.URL), logger: logger,
				workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
				runtimeIndex: map[string]Runtime{"test-rt": {ID: "test-rt", Provider: "qoderclicn"}},
				cfg: Config{
					WorkspacesRoot: t.TempDir(), AgentTimeout: 5 * time.Second, ServerBaseURL: srv.URL,
					Agents: map[string]AgentEntry{"qoderclicn": {Path: fake}},
				},
			}
			task := Task{
				ID: "test-task", WorkspaceID: "test-ws", RuntimeID: "test-rt", IssueID: "test-issue",
				AgentID: "test-agent", AuthToken: "mat_" + t.Name(),
				Agent: &AgentData{ID: "test-agent", Name: "test", Model: tc.requestedModel},
			}
			result, err := d.runTask(context.Background(), task, "qoderclicn", 0, logger)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != "completed" || result.Comment != "done" {
				t.Fatalf("unexpected result: %+v", result)
			}
			if !reflect.DeepEqual(result.Usage, tc.want) {
				t.Fatalf("usage = %+v, want %+v", result.Usage, tc.want)
			}
			if len(result.Usage) > 0 {
				wire, err := json.Marshal(result.Usage[0])
				if err != nil {
					t.Fatalf("marshal TaskUsageEntry: %v", err)
				}
				hasCreditsKey := strings.Contains(string(wire), `"credits_micros"`)
				if hasCreditsKey != tc.wantCreditsKey {
					t.Fatalf("wire JSON = %s, has credits_micros = %v, want %v", wire, hasCreditsKey, tc.wantCreditsKey)
				}
				if strings.Contains(string(wire), `"cost_usd_ticks"`) {
					t.Fatalf("wire JSON unexpectedly set cost_usd_ticks for credit-billed run: %s", wire)
				}
			}
		})
	}
}
