package metrics

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPriceForRuntimeModelParity pins every model row and alias that previously
// lived in packages/views/runtimes/utils.ts before the frontend rate table was
// consolidated onto the server (issue #10818). Keeping this table in Go guards
// against silent price drift when rules are refactored.
func TestPriceForRuntimeModelParity(t *testing.T) {
	rows := []struct {
		provider                             string
		model                                string
		input, output, cacheRead, cacheWrite float64
	}{
		// Anthropic
		{"", "claude-sonnet-5", 2, 10, 0.2, 2.5},
		{"", "claude-sonnet-5-6", 2, 10, 0.1, 2.5},
		{"", "claude-sonnet-5-5", 2, 10, 0.1, 2.5},
		{"", "claude-haiku-5-5", 0.1, 0.5, 0.01, 0.125},
		{"", "claude-fable-5-2", 8, 40, 0.2, 10},
		{"", "claude-fable-5-1", 10, 50, 0.25, 12.5},
		{"", "claude-fable-5", 10, 50, 1, 12.5},
		{"", "claude-opus-5-6", 4, 20, 0.2, 5},
		{"", "claude-opus-5-5", 4, 20, 0.2, 5},
		{"", "claude-opus-5", 5, 25, 0.5, 6.25},
		{"", "claude-haiku-4-5", 1, 5, 0.1, 1.25},
		{"", "claude-sonnet-4-5", 3, 15, 0.3, 3.75},
		{"", "claude-sonnet-4-6", 3, 15, 0.3, 3.75},
		{"", "claude-opus-4-5", 5, 25, 0.5, 6.25},
		{"", "claude-opus-4-6", 5, 25, 0.5, 6.25},
		{"", "claude-opus-4-7", 5, 25, 0.5, 6.25},
		{"", "claude-opus-4-8", 5, 25, 0.5, 6.25},
		{"", "claude-opus-4-1", 15, 75, 1.5, 18.75},
		{"", "claude-opus-4", 15, 75, 1.5, 18.75},
		{"", "claude-sonnet-4", 3, 15, 0.3, 3.75},
		{"", "claude-haiku-3-5", 0.8, 4, 0.08, 1},

		// OpenAI
		{"", "gpt-6-astra", 10, 50, 1, 12.5},
		{"", "gpt-6.3-astra", 8, 40, 0.4, 10},
		{"", "gpt-6.2-astra", 8, 40, 0.4, 10},
		{"", "gpt-6.1-sol", 2, 10, 0.1, 2.5},
		{"", "gpt-6.2-sol", 2, 10, 0.1, 2.5},
		{"", "gpt-6.1-terra", 1, 5, 0.05, 1.25},
		{"", "gpt-6-sol", 2, 10, 0.2, 2.5},
		{"", "gpt-6-luna", 0.1, 0.5, 0.01, 0.125},
		{"", "gpt-5.6-sol", 5, 30, 0.5, 6.25},
		{"", "gpt-5.6-terra", 2, 12, 0.2, 2.5},
		{"", "gpt-5.6-luna", 0.2, 1.2, 0.02, 0.25},
		{"", "gpt-5.5", 5, 30, 0.5, 5},
		{"", "gpt-5.4-mini", 0.75, 4.5, 0.075, 0.75},
		{"", "gpt-5.4", 2.5, 15, 0.25, 2.5},
		{"", "gpt-5.3-codex", 1.75, 14, 0.175, 1.75},
		{"", "gpt-5-codex", 1.25, 10, 0.125, 1.25},
		{"", "gpt-5-mini", 0.25, 2, 0.025, 0.25},
		{"", "gpt-5-nano", 0.05, 0.4, 0.005, 0.05},
		{"", "gpt-5", 1.25, 10, 0.125, 1.25},
		{"", "o3-mini", 1.1, 4.4, 0.55, 1.1},
		{"", "o3", 2, 8, 0.5, 2},
		{"", "o4-mini", 1.1, 4.4, 0.275, 1.1},
		{"", "gpt-4o-mini", 0.15, 0.6, 0.075, 0.15},
		{"", "gpt-4o", 2.5, 10, 1.25, 2.5},

		// Google Gemini & Antigravity GPT-OSS
		{"", "gemini-4-neon", 3, 15, 0.15, 3},
		{"", "gemini-4-hydrogen", 1.5, 7.5, 0.075, 1.5},
		{"", "gemini-4-argon", 4, 20, 0.2, 4},
		{"", "gemini-4-carbon", 4, 20, 0.2, 4},
		{"", "gemini-3.8-flash", 0.75, 3.75, 0.075, 0.75},
		{"", "gemini-3.7-flash", 0.75, 3.75, 0.075, 0.75},
		{"", "gemini-3.6-flash", 0.75, 3.75, 0.075, 0.75},
		{"", "gemini-3.5-flash", 0.75, 3.75, 0.075, 0.75},
		{"", "gemini-3.5-flash-lite", 0.3, 2.5, 0.03, 0.3},
		{"", "gemini-3.1-flash-lite", 0.25, 1.5, 0.025, 0.25},
		{"", "gemini-3.1-pro", 2, 12, 0.2, 2},
		{"", "gemini-3.1-pro-preview", 2, 12, 0.2, 2},
		{"", "gemini-3.1-pro-preview-customtools", 2, 12, 0.2, 2},
		{"", "gemini-3-flash", 0.5, 3, 0.05, 0.5},
		{"", "gemini-3-flash-preview", 0.5, 3, 0.05, 0.5},
		{"", "gemini-2.5-pro", 1.25, 10, 0.125, 1.25},
		{"", "gemini-2.5-flash", 0.3, 2.5, 0.03, 0.3},
		{"", "gemini-2.5-flash-lite", 0.1, 0.4, 0.01, 0.1},
		{"", "gemini-robotics-er-2-preview", 1, 5, 0.1, 1},
		{"", "gemini-robotics-er-2-streaming-preview", 1, 5, 0, 0},
		{"", "gemini-3.8-flash-tts", 0.5, 9, 0, 0},
		{"", "gemini-3.8-flash-lite-tts", 0.5, 6, 0, 0},
		{"", "gemini-3.1-flash-tts-preview", 1, 20, 0, 0},
		{"", "gemini-2.5-flash-preview-tts", 0.5, 10, 0, 0},
		{"", "gemini-2.5-pro-preview-tts", 1, 20, 0, 0},
		{"", "gemini-3.5-transcribe", 2, 12, 0, 0},
		{"", "gemini-3.5-transcribe-live", 3.5, 21, 0, 0},
		{"", "gemini-3.5-live-translate-preview", 3.5, 21, 0, 0},
		{"antigravity", "gpt-oss-120b", 0.09, 0.36, 0.09, 0.09},

		// DeepSeek
		{"", "deepseek-flash", 0.3, 1.2, 0.006, 0.3},
		{"", "deepseek-v4-flash", 0.3, 1.2, 0.006, 0.3},
		{"", "deepseek-v4-flash-vision-exp", 0.3, 1.2, 0.006, 0.3},
		{"", "deepseek-v4.1-flash", 0.3, 1.2, 0.006, 0.3},
		{"", "deepseek-v4.1-flash-1017", 0.3, 1.2, 0.006, 0.3},
		{"", "deepseek-chat", 0.3, 1.2, 0.006, 0.3},
		{"", "deepseek-reasoner", 0.3, 1.2, 0.006, 0.3},
		{"", "deepseek-v4-pro", 1.74, 3.48, 0.0145, 1.74},

		// MiniMax
		{"", "minimax-m4", 0.8, 3.1, 0.05, 0.8},
		{"", "minimax-m3", 0.3, 1.2, 0.06, 0.3},
		{"", "minimax-m3.1-flash", 0.15, 0.6, 0.015, 0.15},
		{"", "minimax-m2.7", 0.3, 1.2, 0.06, 0.375},
		{"", "minimax-m2.7-highspeed", 0.6, 2.4, 0.06, 0.375},

		// Moonshot Kimi
		{"", "kimi-k2.6", 0.95, 4, 0.16, 0.95},
		{"", "kimi-k3", 3, 15, 0.3, 3},
		{"kimi", "k3", 3, 15, 0.3, 3},
		{"", "kimi-k3.1-pro", 2, 10, 0.2, 2},
		{"kimi", "k3.1-pro", 2, 10, 0.2, 2},

		// Zhipu GLM
		{"", "glm-5.3", 1.4, 4.4, 0.26, 1.4},
		{"", "glm-5.3-flash", 0.15, 0.5, 0.03, 0.15},
		{"", "glm-5.1", 1.4, 4.4, 0.26, 1.4},
		{"", "glm-5", 1, 3.2, 0.2, 1},
		{"", "glm-5-turbo", 1.2, 4, 0.24, 1.2},
		{"", "glm-4.7", 0.6, 2.2, 0.11, 0.6},
		{"", "glm-4.7-flashx", 0.07, 0.4, 0.01, 0.07},
		{"", "glm-4.7-flash", 0, 0, 0, 0},
		{"", "glm-4.6", 0.6, 2.2, 0.11, 0.6},
		{"", "glm-4.5", 0.6, 2.2, 0.11, 0.6},
		{"", "glm-4.5-x", 2.2, 8.9, 0.45, 2.2},
		{"", "glm-4.5-air", 0.2, 1.1, 0.03, 0.2},
		{"", "glm-4.5-airx", 1.1, 4.5, 0.22, 1.1},
		{"", "glm-4.5-flash", 0, 0, 0, 0},

		// Alibaba Qwen
		{"", "qwen3.7-plus", 0.4, 1.6, 0.04, 0.5},
		{"", "qwen3.6-flash", 0.25, 1.5, 0.025, 0.3125},
		{"", "qwen3.8-max", 2, 6, 0.17, 2.5},
		{"", "qwen3.8-max-preview", 0, 0, 0, 0},

		// xAI Grok
		{"", "grok-4.6", 2, 6, 0.5, 2},
		{"", "grok-4.5", 2, 6, 0.3, 2},
		{"", "grok-4.3", 1.25, 2.5, 0.2, 1.25},
		{"", "grok-build-0.1", 1, 2, 0.2, 1},
		{"", "grok-4.20-multi-agent-0309", 1.25, 2.5, 0.2, 1.25},
		{"", "grok-4.20-0309-reasoning", 1.25, 2.5, 0.2, 1.25},
		{"", "grok-4.20-0309-non-reasoning", 1.25, 2.5, 0.2, 1.25},

		// Cursor catalog + legacy bare fallback
		{"cursor", "auto", 1.25, 6, 0.25, 0},
		{"cursor", "composer-2.5-fast", 3, 15, 0.5, 0},
		{"cursor", "composer-2.5", 0.5, 2.5, 0.2, 0},
		{"cursor", "composer-2-fast", 1.5, 7.5, 0.35, 0},
		{"cursor", "composer-2", 0.5, 2.5, 0.2, 0},
		{"cursor", "composer-1.5", 3.5, 17.5, 0.35, 0},
		{"cursor", "composer-1", 1.25, 10, 0.125, 0},
		{"cursor", "grok-4.7", 2, 6, 0.5, 0},
		{"cursor", "grok-4.7-fast", 4, 12, 1, 0},
		{"cursor", "grok-4.6", 2, 6, 0.5, 0},
		{"cursor", "grok-4.6-fast", 4, 12, 1, 0},
		{"cursor", "grok-4.5", 2, 6, 0.5, 0},
		{"cursor", "grok-4.5-fast", 4, 18, 1, 0},
		{"cursor", "claude-opus-5-6", 4, 20, 0.2, 5},
		{"cursor", "claude-opus-5-5", 4, 20, 0.2, 5},
		{"cursor", "claude-opus-5-5-fast", 8, 40, 0.4, 10},
		{"cursor", "claude-opus-5", 5, 25, 0.5, 6.25},
		{"cursor", "claude-opus-5-fast", 10, 50, 1, 12.5},
		{"cursor", "claude-opus-4-8", 5, 25, 0.5, 6.25},
		{"cursor", "claude-opus-4-8-fast", 10, 50, 1, 12.5},
		{"cursor", "claude-opus-4-7", 5, 25, 0.5, 6.25},
		{"cursor", "claude-opus-4-7-fast", 30, 150, 3, 37.5},
		{"cursor", "claude-4.6-opus", 5, 25, 0.5, 6.25},
		{"cursor", "claude-4.5-opus", 5, 25, 0.5, 6.25},
		{"cursor", "claude-fable-5-2", 8, 40, 0.2, 10},
		{"cursor", "claude-fable-5-1", 10, 50, 0.25, 12.5},
		{"cursor", "claude-fable-5", 10, 50, 1, 12.5},
		{"cursor", "claude-sonnet-5-6", 2, 10, 0.1, 2.5},
		{"cursor", "claude-sonnet-5-5", 2, 10, 0.1, 2.5},
		{"cursor", "claude-sonnet-5", 2, 10, 0.2, 2.5},
		{"cursor", "claude-4.6-sonnet", 3, 15, 0.3, 3.75},
		{"cursor", "claude-4.5-sonnet", 3, 15, 0.3, 3.75},
		{"cursor", "claude-4-sonnet", 3, 15, 0.3, 3.75},
		{"cursor", "claude-haiku-5-5", 0.1, 0.5, 0.01, 0.125},
		{"cursor", "gpt-5.6-sol", 5, 30, 0.5, 6.25},
		{"cursor", "gpt-5.6-sol-fast", 10, 60, 1, 12.5},
		{"cursor", "gpt-5.6-terra", 2, 12, 0.2, 2.5},
		{"cursor", "gpt-5.6-terra-fast", 4, 24, 0.4, 5},
		{"cursor", "gpt-5.6-luna", 0.2, 1.2, 0.02, 0.25},
		{"cursor", "gpt-5.6-luna-fast", 0.4, 2.4, 0.04, 0.5},
		{"cursor", "gpt-5.5", 5, 30, 0.5, 0},
		{"cursor", "gpt-5.5-fast", 12.5, 75, 1.25, 0},
		{"cursor", "gpt-5.4", 2.5, 15, 0.25, 0},
		{"cursor", "gpt-5.4-fast", 5, 30, 0.5, 0},
		{"cursor", "gpt-5.4-mini", 0.75, 4.5, 0.075, 0},
		{"cursor", "gpt-5.4-nano", 0.2, 1.25, 0.02, 0},
		{"cursor", "gpt-5.3-codex", 1.75, 14, 0.175, 0},
		{"cursor", "gpt-5.3-codex-fast", 3.5, 28, 0.35, 0},
		{"cursor", "gpt-5.2", 1.75, 14, 0.175, 0},
		{"cursor", "gpt-5.2-fast", 3.5, 28, 0.35, 0},
		{"cursor", "gpt-5.1", 1.25, 10, 0.125, 0},
		{"cursor", "gpt-5", 1.25, 10, 0.125, 0},
		{"cursor", "gpt-5-fast", 2.5, 20, 0.25, 0},
		{"cursor", "gpt-5-mini", 0.25, 2, 0.025, 0},
		{"cursor", "gemini-4-argon", 2, 10, 0.1, 0},
		{"cursor", "gemini-4-carbon", 4, 20, 0.2, 0},
		{"cursor", "gemini-4-hydrogen", 1.5, 7.5, 0.075, 0},
		{"cursor", "gemini-3.8-flash", 0.75, 3.75, 0.075, 0},
		{"cursor", "gemini-3.7-flash", 0.75, 3.75, 0.075, 0},
		{"cursor", "gemini-3.6-flash", 1.5, 7.5, 0.15, 0},
		{"cursor", "gemini-3.5-flash", 1.5, 9, 0.15, 0},
		{"cursor", "gemini-3.1-pro", 2, 12, 0.2, 0},
		{"cursor", "gemini-3-flash", 0.5, 3, 0.05, 0},
		{"cursor", "kimi-k3", 3, 15, 0.3, 0},
		{"cursor", "kimi-k2.7-code", 0.95, 4, 0.19, 0},
		{"cursor", "glm-5.2", 1.4, 4.4, 0.26, 0},
		{"cursor", "deepseek-v41-flash-1017", 0.3, 1.2, 0.006, 0},
		{"cursor", "muse-wonder-1.0", 4, 20, 0.2, 0},
		{"cursor", "muse-spark-1.3", 1.25, 4.25, 0.15, 0},
		{"", "cursor", 3, 15, 0.5, 0},
	}

	// Every key from the old web table must resolve both as-is and with one
	// trailing date / `-latest` suffix and/or one `[1m]` context tag, with the
	// exact rates pinned from the old web table above.
	suffixes := []string{
		"",
		"-latest",
		"-2026-01-01",
		"-20260101",
		"[1m]",
		"-latest[1m]",
		"-2026-01-01[1m]",
		"-20260101[1m]",
	}

	for _, tc := range rows {
		for _, suffix := range suffixes {
			modelWithSuffix := tc.model + suffix
			got, ok := PriceForRuntimeModel(tc.provider, modelWithSuffix)
			if !ok {
				t.Errorf("PriceForRuntimeModel(%q, %q) did not resolve", tc.provider, modelWithSuffix)
				continue
			}
			if got.InputPerM != tc.input || got.OutputPerM != tc.output || got.CacheReadPerM != tc.cacheRead || got.CacheWritePerM != tc.cacheWrite {
				t.Errorf("PriceForRuntimeModel(%q, %q) = {in:%v out:%v cr:%v cw:%v}, want {in:%v out:%v cr:%v cw:%v}",
					tc.provider, modelWithSuffix,
					got.InputPerM, got.OutputPerM, got.CacheReadPerM, got.CacheWritePerM,
					tc.input, tc.output, tc.cacheRead, tc.cacheWrite)
			}
			// Provider-qualified model ids must also resolve when provider is empty,
			// and explicit `cursor/…` ids must resolve even when reported by another
			// provider (e.g. `opencode`).
			if tc.provider != "" {
				qualified := tc.provider + "/" + modelWithSuffix
				qGot, qOK := PriceForRuntimeModel("", qualified)
				if !qOK || qGot != got {
					t.Errorf("PriceForRuntimeModel(\"\", %q) = (%+v, %v), want (%+v, true)", qualified, qGot, qOK, got)
				}
				if tc.provider == "cursor" {
					oGot, oOK := PriceForRuntimeModel("opencode", qualified)
					if !oOK || oGot != got {
						t.Errorf("PriceForRuntimeModel(\"opencode\", %q) = (%+v, %v), want (%+v, true)", qualified, oGot, oOK, got)
					}
				}
			}
		}
	}

	// Alias & snapshot forms previously normalized in utils.ts.
	aliases := []struct {
		provider                             string
		model                                string
		input, output, cacheRead, cacheWrite float64
	}{
		{"", "claude-opus-4-1-20250805", 15, 75, 1.5, 18.75},
		{"", "claude-opus-4-20250514", 15, 75, 1.5, 18.75},
		{"", "claude-sonnet-4-20250514", 3, 15, 0.3, 3.75},
		{"", "claude-3-5-haiku-20241022", 0.8, 4, 0.08, 1},
		{"", "claude-3-5-haiku-latest", 0.8, 4, 0.08, 1},
		{"", "claude-sonnet-4-5-20250929", 3, 15, 0.3, 3.75},
		{"", "claude-opus-4.7[1m]", 5, 25, 0.5, 6.25},
		{"", "us.anthropic.claude-sonnet-5", 2, 10, 0.2, 2.5},
		{"", "us.anthropic.claude-sonnet-4-5-20250929-v1:0[1m]", 3, 15, 0.3, 3.75},
		{"", "eu.anthropic.claude-sonnet-5-v1:0[1m]", 2, 10, 0.2, 2.5},
		{"", "custom:bedrock/global.anthropic.claude-opus-4-6-v1:0", 5, 25, 0.5, 6.25},
		{"codex", "gpt-5.6-sol-2026-01-01", 5, 30, 0.5, 6.25},
		{"", "gpt-5.5-latest", 5, 30, 0.5, 5},
		{"", "gpt-5.5-2026-08-01", 5, 30, 0.5, 5},
		{"", "gpt-5-2025-08-07", 1.25, 10, 0.125, 1.25},
		{"", "gpt-5-codex-latest", 1.25, 10, 0.125, 1.25},
		{"", "gpt-4o-2024-11-20", 2.5, 10, 1.25, 2.5},
		{"", "o3-2025-04-16", 2, 8, 0.5, 2},
		{"", "openai/gpt-5-mini", 0.25, 2, 0.025, 0.25},
		{"", "zhipuai/glm-5", 1, 3.2, 0.2, 1},
		{"", "custom:glm-4.7-flash", 0, 0, 0, 0},
		{"", "MiniMax-M3", 0.3, 1.2, 0.06, 0.3},
		{"kimi", "kimi-code/k3", 3, 15, 0.3, 3},
		{"kimi", "kimi-code/k3.1-pro", 2, 10, 0.2, 2},
		{"cursor", "cursor/auto", 1.25, 6, 0.25, 0},
		{"opencode", "cursor/auto", 1.25, 6, 0.25, 0},
		{"cursor", "qwen3.8-max", 2, 6, 0.17, 2.5},
		{"cursor", "qwen3.8-max-latest", 2, 6, 0.17, 2.5},
		{"cursor", "qwen3.8-max-preview", 0, 0, 0, 0},
		{"cursor", "claude-opus-4-8-20260101-thinking", 5, 25, 0.5, 6.25},
		{"cursor", "claude-opus-4-8-20260101-fast", 10, 50, 1, 12.5},
		{"cursor", "us.anthropic.claude-sonnet-4-6-20260101-v1:0", 3, 15, 0.3, 3.75},
		{"cursor", "Gemini 3.6 Flash (High)", 1.5, 7.5, 0.15, 0},
		{"cursor", "google/Gemini 3.6 Flash (High)", 1.5, 7.5, 0.15, 0},
		{"cursor", "google/gemini-3.6-flash", 1.5, 7.5, 0.15, 0},
		{"cursor", "google/gemini-3.6-flash-high", 1.5, 7.5, 0.15, 0},
		{"cursor", "cursor/google/gemini-3.6-flash", 1.5, 7.5, 0.15, 0},
		{"cursor", "claude-opus-4-8-fast", 10, 50, 1, 12.5},
		{"cursor", "claude-opus-4-8[context=1m,effort=high,fast=true]", 10, 50, 1, 12.5},
		{"antigravity", "Claude Opus 5.5 (Thinking)", 4, 20, 0.2, 5},
		{"antigravity", "GPT-OSS 120B (Medium)", 0.09, 0.36, 0.09, 0.09},
	}
	for _, tc := range aliases {
		got, ok := PriceForRuntimeModel(tc.provider, tc.model)
		if !ok {
			t.Errorf("alias PriceForRuntimeModel(%q, %q) did not resolve", tc.provider, tc.model)
			continue
		}
		if got.InputPerM != tc.input || got.OutputPerM != tc.output || got.CacheReadPerM != tc.cacheRead || got.CacheWritePerM != tc.cacheWrite {
			t.Errorf("alias PriceForRuntimeModel(%q, %q) = {in:%v out:%v cr:%v cw:%v}, want {in:%v out:%v cr:%v cw:%v}",
				tc.provider, tc.model,
				got.InputPerM, got.OutputPerM, got.CacheReadPerM, got.CacheWritePerM,
				tc.input, tc.output, tc.cacheRead, tc.cacheWrite)
		}
	}

	// Negative parity cases: generic / unknown SKUs, stacked suffixes, and
	// unsupported variants must stay unmapped rather than borrow a base rate.
	unmapped := []struct {
		provider string
		model    string
	}{
		{"", "auto"},
		{"acme", "auto"},
		{"", "k3"},
		{"acme", "k3"},
		{"codex", "k3-latest"},
		{"", "k3-latest"},
		{"cursor", "k3"},
		{"cursor", "k3-high"},
		{"cursor", "k3-latest"},
		{"", "cursor/k3"},
		{"antigravity", "k3"},
		{"antigravity", "k3-latest"},
		{"", "k3.1-pro"},
		{"acme", "k3.1-pro"},
		{"codex", "k3.1-pro-latest[1m]"},
		{"cursor", "k3.1-pro"},
		{"antigravity", "k3.1-pro"},
		{"", "antigravity/k3.1-pro"},
		{"", "gpt-5.5-latest-latest"},
		{"codex", "gpt-5.5-latest-latest"},
		{"codex", "gpt-5.6-sol-2026-01-01-latest"},
		{"cursor", "gpt-5.5-latest-latest"},
		{"antigravity", "claude-opus-5-5-high-latest"},
		{"antigravity", "gpt-oss-120b-medium-latest"},
		{"antigravity", "gpt-oss-120b-latest-latest"},
		{"claude", "claude-opus-4-8-fast"},
		{"claude", "claude-opus-4-7-fast"},
		{"claude", "claude-opus-4-6-fast"},
		{"claude", "claude-opus-4-5-fast"},
		{"claude", "claude-sonnet-4-6-preview"},
		{"claude", "claude-sonnet-4-5-preview"},
		{"claude", "claude-haiku-4-5-preview"},
		{"claude", "claude-fable-5[1m]-latest"},
		{"codex", "gpt-5.4-mini-preview"},
		{"codex", "gpt-5.4-preview"},
		{"codex", "gpt-5.4-xhigh-extra"},
		{"opencode", "deepseek-v4-pro-preview"},
		{"opencode", "minimax-m2.7-preview"},
		{"opencode", "minimax-m2.7-highspeed-preview"},
		{"cursor", "google/gemini-3.6-flash-fast"},
		{"cursor", "Gemini 3.6 Flash (High)[fast=true]"},
		{"cursor", "qwen3.8-max-fast"},
		{"cursor", "claude-opus-4-8[]"},
		{"cursor", "claude-opus-4-8[1m][2m]"},
		{"kimi", "kimi-for-coding"},
		{"kimi", "kimi-code/kimi-for-coding"},
		{"", "kimi-k3-1"},
		{"kimi", "k3.1-pro-highspeed"},
		{"", "gpt-5.5-mini"},
		{"", "claude-opus-4-9"},
		{"", "claude-sonnet-4-7"},
		{"", "claude-opus-4-1-preview"},
		{"", "gpt-5-extra"},
		{"", "glm-5-extra"},
		{"", "ark-code-latest"},
		{"", "us.amazon.nova-pro-v1:0"},
		{"", "arn:aws:bedrock:us-east-1:123456789012:application-inference-profile/abc123def456"},
		{"", "claude-fable-5[1m][2m]"},
		{"", "gpt-5.5[1m[2m]"},
		{"cursor", "claude-opus-4-8[1m[2m]"},
		{"", "gpt-oss-120b"},
		{"opencode", "custom.foo/k3"},
		{"opencode", "custom.foo/k3-latest"},
		{"opencode", "custom.foo/k3[1m]"},
		{"opencode", "custom.foo/k3-latest[1m]"},
		{"cursor", "custom.foo/k3-latest"},
		{"kimi", "custom.foo/k3-latest"},
		{"cursor", "claude-opus-4-8-20260101-high-20260102"},
	}
	for _, tc := range unmapped {
		if got, ok := PriceForRuntimeModel(tc.provider, tc.model); ok {
			t.Errorf("PriceForRuntimeModel(%q, %q) = %+v, want unmapped", tc.provider, tc.model, got)
		}
	}
}

// TestServerPriceFixtureInSync verifies that the static test fixture used by
// packages/views vitest suites matches the server's canonical pricing resolver.
func TestServerPriceFixtureInSync(t *testing.T) {
	fixturePath := filepath.Join("..", "..", "..", "packages", "views", "runtimes", "test-fixtures", "server-prices.json")
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read %s: %v", fixturePath, err)
	}

	type tier struct {
		Input      float64 `json:"input"`
		Output     float64 `json:"output"`
		CacheRead  float64 `json:"cacheRead"`
		CacheWrite float64 `json:"cacheWrite"`
	}
	var fixture struct {
		Vendor map[string]*tier `json:"vendor"`
		Scoped map[string]*tier `json:"scoped"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse %s: %v", fixturePath, err)
	}
	if len(fixture.Vendor) == 0 || len(fixture.Scoped) == 0 {
		t.Fatalf("fixture %s looks empty: vendor=%d scoped=%d", fixturePath, len(fixture.Vendor), len(fixture.Scoped))
	}

	check := func(provider, model string, want *tier) {
		t.Helper()
		got, ok := PriceForRuntimeModel(provider, model)
		if want == nil {
			if ok {
				t.Errorf("fixture (%q, %q) expects unmapped, server returned %+v", provider, model, got)
			}
			return
		}
		if !ok {
			t.Errorf("fixture (%q, %q) expects %+v, server returned unmapped", provider, model, *want)
			return
		}
		if got.InputPerM != want.Input || got.OutputPerM != want.Output || got.CacheReadPerM != want.CacheRead || got.CacheWritePerM != want.CacheWrite {
			t.Errorf("fixture (%q, %q) = %+v, server = {in:%v out:%v cr:%v cw:%v}",
				provider, model, *want, got.InputPerM, got.OutputPerM, got.CacheReadPerM, got.CacheWritePerM)
		}
	}

	for model, want := range fixture.Vendor {
		check("", model, want)
	}
	for key, want := range fixture.Scoped {
		provider, model, ok := strings.Cut(key, "/")
		if !ok {
			t.Fatalf("scoped fixture key %q missing provider/ prefix", key)
		}
		check(provider, model, want)
	}
}
