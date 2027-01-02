package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCreditsToMicros(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		credits float64
		want    int64
	}{
		{"qoder_cn_dfmodel", 1.001397, 1001397},
		{"qoder_cn_high_precision", 12.541945679999998, 12541946},
		{"smallest_micro", 0.000001, 1},
		{"below_half_micro_rounds_zero", 0.0000004, 0},
		{"zero", 0, 0},
		{"negative", -1.5, 0},
		{"nan", math.NaN(), 0},
		{"pos_inf", math.Inf(1), 0},
		{"neg_inf", math.Inf(-1), 0},
		{"overflow", 1e20, 0},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := creditsToMicros(tc.credits); got != tc.want {
				t.Fatalf("creditsToMicros(%v) = %d, want %d", tc.credits, got, tc.want)
			}
		})
	}
}

func TestParseQoderQuotaFromPromptResult(t *testing.T) {
	t.Parallel()

	t.Run("real qoderclicn dfmodel payload", func(t *testing.T) {
		t.Parallel()
		raw := json.RawMessage(`{
			"stopReason": "end_turn",
			"usage": {
				"inputTokens": 0,
				"outputTokens": 0,
				"totalTokens": 0,
				"cachedReadTokens": 0,
				"cachedWriteTokens": 0
			},
			"_meta": {
				"quota": {
					"token_count": {
						"input_tokens": 0,
						"output_tokens": 0,
						"cache_read_input_tokens": 0,
						"cache_creation_input_tokens": 0
					},
					"model_usage": [
						{
							"model": "dfmodel",
							"token_count": {
								"input_tokens": 0,
								"output_tokens": 0,
								"cache_read_input_tokens": 0,
								"cache_creation_input_tokens": 0
							}
						}
					],
					"total_credits": 1.001397,
					"credits_by_model": {
						"dfmodel": 1.001397
					}
				}
			}
		}`)

		got := parseQoderQuotaFromPromptResult(raw)
		want := qoderQuotaUsage{
			ModelUsage:     []qoderQuotaModelUsage{{Model: "dfmodel"}},
			TotalCredits:   1001397,
			CreditsByModel: map[string]int64{"dfmodel": 1001397},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("quota = %+v, want %+v", got, want)
		}
	})

	t.Run("ignores malformed or negative entries without dropping valid siblings", func(t *testing.T) {
		t.Parallel()
		raw := json.RawMessage(`{
			"stopReason": "end_turn",
			"_meta": {
				"quota": {
					"total_credits": "not-a-number",
					"credits_by_model": {
						"dfmodel": 0.5,
						"bad": "oops",
						"neg": -2.0,
						"zero": 0
					}
				}
			}
		}`)

		got := parseQoderQuotaFromPromptResult(raw)
		want := qoderQuotaUsage{
			CreditsByModel: map[string]int64{"dfmodel": 500000},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("quota = %+v, want %+v", got, want)
		}
	})
}

func TestBuildQoderUsageMap(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		effectiveModel  string
		promptMetaModel string
		accumulated     TokenUsage
		quota           qoderQuotaUsage
		want            map[string]TokenUsage
	}{
		{
			name:           "auto model uses actual dfmodel from credits_by_model",
			effectiveModel: "auto",
			quota: qoderQuotaUsage{
				ModelUsage:     []qoderQuotaModelUsage{{Model: "dfmodel"}},
				TotalCredits:   1001397,
				CreditsByModel: map[string]int64{"dfmodel": 1001397},
			},
			want: map[string]TokenUsage{
				"dfmodel": {CreditsMicros: 1001397},
			},
		},
		{
			name:           "empty requested model resolves via model_usage when only total_credits is set",
			effectiveModel: "",
			quota: qoderQuotaUsage{
				ModelUsage:   []qoderQuotaModelUsage{{Model: "dfmodel"}},
				TotalCredits: 1001397,
			},
			want: map[string]TokenUsage{
				"dfmodel": {CreditsMicros: 1001397},
			},
		},
		{
			name:           "explicit model with high-precision credits",
			effectiveModel: "qmodel_38max",
			quota: qoderQuotaUsage{
				ModelUsage:     []qoderQuotaModelUsage{{Model: "qmodel_38max"}},
				TotalCredits:   12541946,
				CreditsByModel: map[string]int64{"qmodel_38max": 12541946},
			},
			want: map[string]TokenUsage{
				"qmodel_38max": {CreditsMicros: 12541946},
			},
		},
		{
			name:           "multi-model credits_by_model keeps per-model breakdown without double counting total_credits",
			effectiveModel: "auto",
			quota: qoderQuotaUsage{
				ModelUsage:     []qoderQuotaModelUsage{{Model: "dfmodel"}, {Model: "qmodel_38max"}},
				TotalCredits:   1750000,
				CreditsByModel: map[string]int64{"dfmodel": 500000, "qmodel_38max": 1250000},
			},
			want: map[string]TokenUsage{
				"dfmodel":      {CreditsMicros: 500000},
				"qmodel_38max": {CreditsMicros: 1250000},
			},
		},
		{
			name:           "combines top-level tokens with single-model credits on actual model",
			effectiveModel: "auto",
			accumulated:    TokenUsage{InputTokens: 100, OutputTokens: 25},
			quota: qoderQuotaUsage{
				ModelUsage:     []qoderQuotaModelUsage{{Model: "dfmodel"}},
				TotalCredits:   1001397,
				CreditsByModel: map[string]int64{"dfmodel": 1001397},
			},
			want: map[string]TokenUsage{
				"dfmodel": {InputTokens: 100, OutputTokens: 25, CreditsMicros: 1001397},
			},
		},
		{
			name:           "per-model tokens in model_usage are not double counted with aggregate tokens",
			effectiveModel: "auto",
			accumulated:    TokenUsage{InputTokens: 150, OutputTokens: 40},
			quota: qoderQuotaUsage{
				ModelUsage: []qoderQuotaModelUsage{
					{Model: "dfmodel", Tokens: TokenUsage{InputTokens: 50, OutputTokens: 10}},
					{Model: "qmodel_38max", Tokens: TokenUsage{InputTokens: 100, OutputTokens: 30}},
				},
				TotalCredits:   1750000,
				CreditsByModel: map[string]int64{"dfmodel": 500000, "qmodel_38max": 1250000},
			},
			want: map[string]TokenUsage{
				"dfmodel":      {InputTokens: 50, OutputTokens: 10, CreditsMicros: 500000},
				"qmodel_38max": {InputTokens: 100, OutputTokens: 30, CreditsMicros: 1250000},
			},
		},
		{
			name:           "quota token_count fills in when top-level usage is zero",
			effectiveModel: "auto",
			quota: qoderQuotaUsage{
				TokenCount: TokenUsage{InputTokens: 80, OutputTokens: 20, CacheReadTokens: 10, CacheWriteTokens: 5},
				ModelUsage: []qoderQuotaModelUsage{{Model: "dfmodel"}},
			},
			want: map[string]TokenUsage{
				"dfmodel": {InputTokens: 80, OutputTokens: 20, CacheReadTokens: 10, CacheWriteTokens: 5},
			},
		},
		{
			name:           "zero tokens and zero credits produce nil usage map",
			effectiveModel: "auto",
			quota: qoderQuotaUsage{
				ModelUsage: []qoderQuotaModelUsage{{Model: "dfmodel"}},
			},
			want: nil,
		},
		{
			name:           "tokens-only without quota keeps existing behavior",
			effectiveModel: "qoder-model",
			accumulated:    TokenUsage{InputTokens: 17, OutputTokens: 5, CacheReadTokens: 3, CacheWriteTokens: 2, CostUSDTicks: 900},
			want: map[string]TokenUsage{
				"qoder-model": {InputTokens: 17, OutputTokens: 5, CacheReadTokens: 3, CacheWriteTokens: 2, CostUSDTicks: 900},
			},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := buildQoderUsageMap(tc.effectiveModel, tc.promptMetaModel, tc.accumulated, tc.quota)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("buildQoderUsageMap() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

const fakeQoderQuotaACPScript = `#!/bin/sh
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
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":0,"outputTokens":0,"totalTokens":0,"cachedReadTokens":0,"cachedWriteTokens":0},"_meta":{"quota":{"token_count":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0},"model_usage":[{"model":"FIXTURE_MODEL","token_count":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}],"total_credits":FIXTURE_CREDITS,"credits_by_model":{"FIXTURE_MODEL":FIXTURE_CREDITS}}}}}\n' "$id";;
    *)
      if [ -n "$id" ]; then printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"; fi;;
  esac
done
`

func TestQoderBackendRecordsQuotaCredits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	t.Parallel()

	for _, tc := range []struct {
		name           string
		provider       string
		requestedModel string
		actualModel    string
		creditsLiteral string
		want           map[string]TokenUsage
	}{
		{
			name:           "qoderclicn auto resolves dfmodel and records credits",
			provider:       "qoderclicn",
			requestedModel: "",
			actualModel:    "dfmodel",
			creditsLiteral: "1.001397",
			want:           map[string]TokenUsage{"dfmodel": {CreditsMicros: 1001397}},
		},
		{
			name:           "qoderclicn explicit qmodel_38max rounds precision cleanly",
			provider:       "qoderclicn",
			requestedModel: "qmodel_38max",
			actualModel:    "qmodel_38max",
			creditsLiteral: "12.541945679999998",
			want:           map[string]TokenUsage{"qmodel_38max": {CreditsMicros: 12541946}},
		},
		{
			name:           "qoder international backend also parses quota credits",
			provider:       "qoder",
			requestedModel: "auto",
			actualModel:    "dfmodel",
			creditsLiteral: "2.5",
			want:           map[string]TokenUsage{"dfmodel": {CreditsMicros: 2500000}},
		},
		{
			name:           "zero credits stays unreported",
			provider:       "qoderclicn",
			requestedModel: "",
			actualModel:    "dfmodel",
			creditsLiteral: "0",
			want:           nil,
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fakePath := filepath.Join(t.TempDir(), tc.provider)
			script := strings.NewReplacer(
				"FIXTURE_MODEL", tc.actualModel,
				"FIXTURE_CREDITS", tc.creditsLiteral,
			).Replace(fakeQoderQuotaACPScript)
			writeTestExecutable(t, fakePath, []byte(script))

			backend, err := New(tc.provider, Config{ExecutablePath: fakePath, Logger: slog.Default()})
			if err != nil {
				t.Fatalf("New(%q): %v", tc.provider, err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			session, err := backend.Execute(ctx, "hello", ExecOptions{
				Timeout: 10 * time.Second,
				Model:   tc.requestedModel,
			})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			go func() {
				for range session.Messages {
				}
			}()

			result := <-session.Result
			if result.Status != "completed" {
				t.Fatalf("status = %q, error = %q, want completed", result.Status, result.Error)
			}
			if !reflect.DeepEqual(result.Usage, tc.want) {
				t.Fatalf("result.Usage = %+v, want %+v", result.Usage, tc.want)
			}
		})
	}
}
