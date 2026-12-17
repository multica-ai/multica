package agent

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestClaudeExecuteReportsCallContexts(t *testing.T) {
	t.Parallel()
	const model = "claude-sonnet-4-6"
	blockIndex := 0
	assistant := func(id, parent string, u *claudeUsage) json.RawMessage {
		blockIndex++
		return mustMarshal(t, map[string]any{
			"type": "assistant", "parent_tool_use_id": parent,
			"message": map[string]any{"id": id, "role": "assistant", "model": model, "usage": u,
				"content": []any{
					map[string]any{"type": "text", "text": "visible text"},
					map[string]any{"type": "tool_use", "id": fmt.Sprintf("tool_%d", blockIndex), "name": "Read", "input": map[string]string{"file_path": "fixture.txt"}},
				}},
		})
	}
	result := mustMarshal(t, map[string]any{"type": "result", "subtype": "success", "result": "done", "model": model})

	// The first call writes the agent's setup and the history to the cache;
	// later calls read it back. Context = input + cache read + cache write.
	first := &claudeUsage{InputTokens: 10, OutputTokens: 1, CacheReadInputTokens: 50_000, CacheCreationInputTokens: 5_000}
	firstRefreshed := &claudeUsage{InputTokens: 12, OutputTokens: 1, CacheReadInputTokens: 50_000, CacheCreationInputTokens: 5_000}
	middle := &claudeUsage{InputTokens: 20, OutputTokens: 1, CacheReadInputTokens: 55_000, CacheCreationInputTokens: 1_000}
	last := &claudeUsage{InputTokens: 5, OutputTokens: 1, CacheReadInputTokens: 56_000, CacheCreationInputTokens: 2_000}
	subagent := &claudeUsage{InputTokens: 900_000, OutputTokens: 1}

	cases := []struct {
		name        string
		events      []json.RawMessage
		first, last int64
	}{
		{
			name: "first_and_last_main_calls",
			events: []json.RawMessage{
				assistant("msg_1", "", first), assistant("msg_1", "", first),
				assistant("msg_2", "", middle),
				assistant("msg_3", "", last), assistant("msg_3", "", last),
			},
			first: 55_010, last: 58_005,
		},
		{
			name: "repeat_of_the_first_call_refreshes_it",
			events: []json.RawMessage{
				assistant("msg_1", "", first), assistant("msg_1", "", firstRefreshed),
				assistant("msg_2", "", middle),
			},
			first: 55_012, last: 56_020,
		},
		{
			name: "subagent_calls_are_ignored",
			events: []json.RawMessage{
				assistant("msg_1", "", first),
				assistant("msg_sub", "tool_1", subagent), assistant("msg_sub2", "tool_1", subagent),
				assistant("msg_2", "", middle),
				assistant("msg_sub3", "tool_1", subagent),
			},
			first: 55_010, last: 56_020,
		},
		{
			name: "single_call_is_first_and_last",
			events: []json.RawMessage{
				assistant("msg_1", "", first), assistant("msg_1", "", first),
			},
			first: 55_010, last: 55_010,
		},
		{
			name: "calls_without_ids_count_each_event",
			events: []json.RawMessage{
				assistant("", "", first), assistant("", "", middle),
			},
			first: 55_010, last: 56_020,
		},
		{
			name:   "no_usage_reports_nothing",
			events: []json.RawMessage{assistant("msg_1", "", nil)},
		},
		{
			name:   "only_subagent_usage_reports_nothing",
			events: []json.RawMessage{assistant("msg_sub", "tool_1", subagent), assistant("msg_1", "", nil)},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			backend := claudeUsageFixtureBackend(t, tt.events, result, false)
			res := executeClaudeUsageFixture(t, backend, len(tt.events))
			if res.Status != "completed" {
				t.Fatalf("status = %q: %s", res.Status, res.Error)
			}
			if res.FirstCallContextTokens != tt.first || res.LastCallContextTokens != tt.last {
				t.Fatalf("call contexts = (%d, %d), want (%d, %d)", res.FirstCallContextTokens, res.LastCallContextTokens, tt.first, tt.last)
			}
		})
	}
}
