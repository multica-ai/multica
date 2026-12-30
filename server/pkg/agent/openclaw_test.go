package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ── Legacy result format tests (processOutput with final JSON blob) ──

func TestOpenclawProcessOutputHappyPath(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	result := openclawResult{
		Payloads: []openclawPayload{{Text: "Hello from openclaw"}},
		Meta: openclawMeta{
			DurationMs: 1234,
			AgentMeta: map[string]any{
				"sessionId": "ses_abc",
				"usage": map[string]any{
					"input":      float64(100),
					"output":     float64(50),
					"cacheRead":  float64(10),
					"cacheWrite": float64(5),
				},
			},
		},
	}
	data, _ := json.Marshal(result)

	res := b.processOutput(strings.NewReader(string(data)), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.output != "Hello from openclaw" {
		t.Errorf("output: got %q, want %q", res.output, "Hello from openclaw")
	}
	if res.sessionID != "ses_abc" {
		t.Errorf("sessionID: got %q, want %q", res.sessionID, "ses_abc")
	}
	if res.usage.InputTokens != 100 {
		t.Errorf("input tokens: got %d, want 100", res.usage.InputTokens)
	}
	if res.usage.OutputTokens != 50 {
		t.Errorf("output tokens: got %d, want 50", res.usage.OutputTokens)
	}

	close(ch)
	var msgs []Message
	for m := range ch {
		msgs = append(msgs, m)
	}
	if len(msgs) != 1 || msgs[0].Type != MessageText {
		t.Errorf("expected 1 text message, got %d", len(msgs))
	}
	if msgs[0].Content != "Hello from openclaw" {
		t.Errorf("message content: got %q", msgs[0].Content)
	}
}

func TestOpenclawProcessOutputMultiplePayloads(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	result := openclawResult{
		Payloads: []openclawPayload{
			{Text: "First"},
			{Text: "Second"},
		},
	}
	data, _ := json.Marshal(result)

	res := b.processOutput(strings.NewReader(string(data)), ch)

	if res.output != "FirstSecond" {
		t.Errorf("output: got %q, want %q", res.output, "FirstSecond")
	}

	close(ch)
	var msgs []Message
	for m := range ch {
		msgs = append(msgs, m)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 text messages, got %d", len(msgs))
	}
	if msgs[0].Content != "First" {
		t.Errorf("msg[0]: got %q, want %q", msgs[0].Content, "First")
	}
	if msgs[1].Content != "Second" {
		t.Errorf("msg[1]: got %q, want %q", msgs[1].Content, "Second")
	}
}

func TestOpenclawProcessOutputEmptyPayloads(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	result := openclawResult{Payloads: []openclawPayload{}}
	data, _ := json.Marshal(result)

	res := b.processOutput(strings.NewReader(string(data)), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.output != "" {
		t.Errorf("output: got %q, want empty", res.output)
	}

	close(ch)
	var msgs []Message
	for m := range ch {
		msgs = append(msgs, m)
	}
	if len(msgs) != 0 {
		t.Errorf("expected 0 messages, got %d", len(msgs))
	}
}

func TestOpenclawProcessOutputWithLeadingLogLines(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	result := openclawResult{
		Payloads: []openclawPayload{{Text: "Done"}},
	}
	data, _ := json.Marshal(result)
	input := "some log line\nanother log\n" + string(data)

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.output != "Done" {
		t.Errorf("output: got %q, want %q", res.output, "Done")
	}

	close(ch)
}

func TestOpenclawProcessOutputIgnoresTrailingLogLinesAfterJSON(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	result := openclawResult{
		Payloads: []openclawPayload{{Text: "Done"}},
	}
	data, _ := json.Marshal(result)
	input := string(data) + "\npost-result log line that should not block parsing"

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.output != "Done" {
		t.Errorf("output: got %q, want %q", res.output, "Done")
	}

	close(ch)
}

func TestOpenclawProcessOutputNoJSON(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	res := b.processOutput(strings.NewReader("not json at all"), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.output != "not json at all" {
		t.Errorf("output: got %q", res.output)
	}

	close(ch)
}

func TestOpenclawProcessOutputEmptyInput(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	res := b.processOutput(strings.NewReader(""), ch)

	if res.status != "failed" {
		t.Errorf("status: got %q, want %q", res.status, "failed")
	}
	if res.errMsg != "openclaw returned no parseable output" {
		t.Errorf("errMsg: got %q", res.errMsg)
	}

	close(ch)
}

func TestOpenclawProcessOutputReadError(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	res := b.processOutput(&ioErrReader{data: ""}, ch)

	if res.status != "failed" {
		t.Errorf("status: got %q, want %q", res.status, "failed")
	}
	if !strings.Contains(res.errMsg, "read stdout") {
		t.Errorf("errMsg: got %q, want it to contain 'read stdout'", res.errMsg)
	}

	close(ch)
}

func TestOpenclawProcessOutputWithBracesInLogLines(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	result := openclawResult{
		Payloads: []openclawPayload{{Text: "Final answer"}},
		Meta:     openclawMeta{DurationMs: 500},
	}
	data, _ := json.Marshal(result)
	// Log line with braces should NOT be parsed as JSON — only lines starting
	// with '{' are considered. The result blob on its own line is still parsed.
	input := `[tools] exec failed: complex interpreter invocation detected. raw_params={"command":"echo hello"}` + "\n" + string(data)

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.output != "Final answer" {
		t.Errorf("output: got %q, want %q", res.output, "Final answer")
	}

	close(ch)
}

func TestOpenclawResultBlobWithLeadingPrefixRejected(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	// A line with a prefix before the JSON should NOT be parsed as a result.
	// This tests that the hardened parser rejects non-'{'-starting lines.
	result := openclawResult{
		Payloads: []openclawPayload{{Text: "Should not match"}},
		Meta:     openclawMeta{DurationMs: 500},
	}
	data, _ := json.Marshal(result)
	input := "some prefix " + string(data)

	res := b.processOutput(strings.NewReader(input), ch)

	// Should fall back to raw output since the JSON has a prefix.
	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.output != input {
		t.Errorf("output: got %q, want raw input back", res.output)
	}

	close(ch)
}

// ── Streaming NDJSON event tests ──

func TestOpenclawStreamingTextEvents(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"text","text":"Hello "}`,
		`{"type":"text","text":"world"}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.output != "Hello world" {
		t.Errorf("output: got %q, want %q", res.output, "Hello world")
	}

	close(ch)
	var msgs []Message
	for m := range ch {
		msgs = append(msgs, m)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	if msgs[0].Type != MessageText || msgs[0].Content != "Hello " {
		t.Errorf("msg[0]: type=%s content=%q", msgs[0].Type, msgs[0].Content)
	}
	if msgs[1].Type != MessageText || msgs[1].Content != "world" {
		t.Errorf("msg[1]: type=%s content=%q", msgs[1].Type, msgs[1].Content)
	}
}

func TestOpenclawStreamingToolUseEvents(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"tool_use","tool":"bash","callId":"call_1","input":{"command":"ls -la"}}`,
		`{"type":"tool_result","tool":"bash","callId":"call_1","text":"total 42\ndrwxr-xr-x"}`,
		`{"type":"text","text":"Listed files."}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}

	close(ch)
	var msgs []Message
	for m := range ch {
		msgs = append(msgs, m)
	}
	if len(msgs) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(msgs))
	}

	// tool_use
	if msgs[0].Type != MessageToolUse {
		t.Errorf("msg[0] type: got %s, want tool-use", msgs[0].Type)
	}
	if msgs[0].Tool != "bash" {
		t.Errorf("msg[0] tool: got %q, want %q", msgs[0].Tool, "bash")
	}
	if msgs[0].CallID != "call_1" {
		t.Errorf("msg[0] callID: got %q, want %q", msgs[0].CallID, "call_1")
	}
	if msgs[0].Input["command"] != "ls -la" {
		t.Errorf("msg[0] input: got %v", msgs[0].Input)
	}

	// tool_result
	if msgs[1].Type != MessageToolResult {
		t.Errorf("msg[1] type: got %s, want tool-result", msgs[1].Type)
	}
	if msgs[1].CallID != "call_1" {
		t.Errorf("msg[1] callID: got %q", msgs[1].CallID)
	}
	if msgs[1].Output != "total 42\ndrwxr-xr-x" {
		t.Errorf("msg[1] output: got %q", msgs[1].Output)
	}

	// text
	if msgs[2].Type != MessageText || msgs[2].Content != "Listed files." {
		t.Errorf("msg[2]: type=%s content=%q", msgs[2].Type, msgs[2].Content)
	}
}

func TestOpenclawStreamingErrorEvent(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"text","text":"Starting..."}`,
		`{"type":"error","text":"model not found: gpt-99"}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "failed" {
		t.Errorf("status: got %q, want %q", res.status, "failed")
	}
	if res.errMsg != "model not found: gpt-99" {
		t.Errorf("errMsg: got %q", res.errMsg)
	}

	close(ch)
	var msgs []Message
	for m := range ch {
		msgs = append(msgs, m)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	if msgs[1].Type != MessageError {
		t.Errorf("msg[1] type: got %s, want error", msgs[1].Type)
	}
}

func TestOpenclawStreamingStepFinishUsage(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"step_start"}`,
		`{"type":"text","text":"Done"}`,
		`{"type":"step_finish","usage":{"input":200,"output":100,"cacheRead":50,"cacheWrite":25}}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.usage.InputTokens != 200 {
		t.Errorf("input tokens: got %d, want 200", res.usage.InputTokens)
	}
	if res.usage.OutputTokens != 100 {
		t.Errorf("output tokens: got %d, want 100", res.usage.OutputTokens)
	}
	if res.usage.CacheReadTokens != 50 {
		t.Errorf("cache read: got %d, want 50", res.usage.CacheReadTokens)
	}
	if res.usage.CacheWriteTokens != 25 {
		t.Errorf("cache write: got %d, want 25", res.usage.CacheWriteTokens)
	}

	close(ch)
}

func TestOpenclawStreamingSessionID(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"text","text":"Hi","sessionId":"ses_stream_123"}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.sessionID != "ses_stream_123" {
		t.Errorf("sessionID: got %q, want %q", res.sessionID, "ses_stream_123")
	}

	close(ch)
}

func TestOpenclawStreamingMixedWithLogLines(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		"[info] initializing agent...",
		`{"type":"text","text":"Hello"}`,
		"[debug] tool exec completed",
		`{"type":"text","text":" world"}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.output != "Hello world" {
		t.Errorf("output: got %q, want %q", res.output, "Hello world")
	}

	close(ch)
	var msgs []Message
	for m := range ch {
		msgs = append(msgs, m)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 text messages, got %d", len(msgs))
	}
}

// ── Lifecycle event tests ──

func TestOpenclawLifecycleErrorPhase(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"text","text":"Working..."}`,
		`{"type":"lifecycle","phase":"error","text":"agent crashed unexpectedly"}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "failed" {
		t.Errorf("status: got %q, want %q", res.status, "failed")
	}
	if res.errMsg != "agent crashed unexpectedly" {
		t.Errorf("errMsg: got %q", res.errMsg)
	}

	close(ch)
	var msgs []Message
	for m := range ch {
		msgs = append(msgs, m)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	if msgs[1].Type != MessageError {
		t.Errorf("msg[1] type: got %s, want error", msgs[1].Type)
	}
}

func TestOpenclawLifecycleFailedPhase(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"lifecycle","phase":"failed","message":"timeout exceeded"}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "failed" {
		t.Errorf("status: got %q, want %q", res.status, "failed")
	}
	if res.errMsg != "timeout exceeded" {
		t.Errorf("errMsg: got %q, want %q", res.errMsg, "timeout exceeded")
	}

	close(ch)
}

func TestOpenclawLifecycleCancelledPhase(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"lifecycle","phase":"cancelled"}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "failed" {
		t.Errorf("status: got %q, want %q", res.status, "failed")
	}
	// With no text/message/error, should get the default.
	if res.errMsg != "unknown openclaw error" {
		t.Errorf("errMsg: got %q", res.errMsg)
	}

	close(ch)
}

func TestOpenclawLifecycleRunningPhaseIgnored(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"lifecycle","phase":"running"}`,
		`{"type":"text","text":"Hello"}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}

	close(ch)
}

// ── Structured error tests ──

func TestOpenclawStructuredErrorObject(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"error","error":{"name":"ModelNotFoundError","data":{"message":"model gpt-99 not available"}}}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "failed" {
		t.Errorf("status: got %q, want %q", res.status, "failed")
	}
	if res.errMsg != "model gpt-99 not available" {
		t.Errorf("errMsg: got %q, want %q", res.errMsg, "model gpt-99 not available")
	}

	close(ch)
}

func TestOpenclawStructuredErrorNameOnly(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"error","error":{"name":"AuthenticationError"}}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.errMsg != "AuthenticationError" {
		t.Errorf("errMsg: got %q, want %q", res.errMsg, "AuthenticationError")
	}

	close(ch)
}

func TestOpenclawStructuredErrorMessageField(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"error","error":{"message":"rate limit exceeded"}}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.errMsg != "rate limit exceeded" {
		t.Errorf("errMsg: got %q, want %q", res.errMsg, "rate limit exceeded")
	}

	close(ch)
}

// ── Usage field name variant tests ──

func TestOpenclawUsageAlternativeFieldNames(t *testing.T) {
	t.Parallel()

	// Test PaperClip-style field names (inputTokens, outputTokens, etc.)
	data := map[string]any{
		"inputTokens":       float64(500),
		"outputTokens":      float64(200),
		"cachedInputTokens": float64(100),
	}
	usage := parseOpenclawUsage(data)

	if usage.InputTokens != 500 {
		t.Errorf("InputTokens: got %d, want 500", usage.InputTokens)
	}
	if usage.OutputTokens != 200 {
		t.Errorf("OutputTokens: got %d, want 200", usage.OutputTokens)
	}
	if usage.CacheReadTokens != 100 {
		t.Errorf("CacheReadTokens: got %d, want 100", usage.CacheReadTokens)
	}
}

func TestOpenclawUsageSnakeCaseFieldNames(t *testing.T) {
	t.Parallel()

	// Test snake_case field names (Anthropic API style)
	data := map[string]any{
		"input_tokens":                float64(300),
		"output_tokens":               float64(150),
		"cache_read_input_tokens":     float64(80),
		"cache_creation_input_tokens": float64(40),
	}
	usage := parseOpenclawUsage(data)

	if usage.InputTokens != 300 {
		t.Errorf("InputTokens: got %d, want 300", usage.InputTokens)
	}
	if usage.OutputTokens != 150 {
		t.Errorf("OutputTokens: got %d, want 150", usage.OutputTokens)
	}
	if usage.CacheReadTokens != 80 {
		t.Errorf("CacheReadTokens: got %d, want 80", usage.CacheReadTokens)
	}
	if usage.CacheWriteTokens != 40 {
		t.Errorf("CacheWriteTokens: got %d, want 40", usage.CacheWriteTokens)
	}
}

func TestOpenclawUsageOriginalFieldNames(t *testing.T) {
	t.Parallel()

	// Test the original short field names (input, output, cacheRead, cacheWrite)
	data := map[string]any{
		"input":      float64(100),
		"output":     float64(50),
		"cacheRead":  float64(10),
		"cacheWrite": float64(5),
	}
	usage := parseOpenclawUsage(data)

	if usage.InputTokens != 100 {
		t.Errorf("InputTokens: got %d, want 100", usage.InputTokens)
	}
	if usage.OutputTokens != 50 {
		t.Errorf("OutputTokens: got %d, want 50", usage.OutputTokens)
	}
	if usage.CacheReadTokens != 10 {
		t.Errorf("CacheReadTokens: got %d, want 10", usage.CacheReadTokens)
	}
	if usage.CacheWriteTokens != 5 {
		t.Errorf("CacheWriteTokens: got %d, want 5", usage.CacheWriteTokens)
	}
}

func TestOpenclawUsageAccumulationAcrossSteps(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	lines := []string{
		`{"type":"step_finish","usage":{"inputTokens":100,"outputTokens":50}}`,
		`{"type":"step_finish","usage":{"inputTokens":200,"outputTokens":80,"cachedInputTokens":60}}`,
	}
	input := strings.Join(lines, "\n")

	res := b.processOutput(strings.NewReader(input), ch)

	if res.usage.InputTokens != 300 {
		t.Errorf("InputTokens: got %d, want 300", res.usage.InputTokens)
	}
	if res.usage.OutputTokens != 130 {
		t.Errorf("OutputTokens: got %d, want 130", res.usage.OutputTokens)
	}
	if res.usage.CacheReadTokens != 60 {
		t.Errorf("CacheReadTokens: got %d, want 60", res.usage.CacheReadTokens)
	}

	close(ch)
}

func TestOpenclawUsageFinalResultAlternativeFields(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	result := openclawResult{
		Payloads: []openclawPayload{{Text: "Done"}},
		Meta: openclawMeta{
			DurationMs: 1000,
			AgentMeta: map[string]any{
				"usage": map[string]any{
					"inputTokens":       float64(400),
					"outputTokens":      float64(180),
					"cachedInputTokens": float64(90),
				},
			},
		},
	}
	data, _ := json.Marshal(result)

	res := b.processOutput(strings.NewReader(string(data)), ch)

	if res.usage.InputTokens != 400 {
		t.Errorf("InputTokens: got %d, want 400", res.usage.InputTokens)
	}
	if res.usage.OutputTokens != 180 {
		t.Errorf("OutputTokens: got %d, want 180", res.usage.OutputTokens)
	}
	if res.usage.CacheReadTokens != 90 {
		t.Errorf("CacheReadTokens: got %d, want 90", res.usage.CacheReadTokens)
	}

	close(ch)
}

func TestOpenclawProcessOutputMultilineJSON(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	result := openclawResult{
		Payloads: []openclawPayload{{Text: "Pretty printed response"}},
		Meta: openclawMeta{
			DurationMs: 4764,
			AgentMeta: map[string]any{
				"sessionId": "test-session",
				"usage": map[string]any{
					"input":  float64(100),
					"output": float64(34),
				},
			},
		},
	}
	// Marshal with indentation to simulate openclaw's pretty-printed output.
	data, _ := json.MarshalIndent(result, "", "  ")

	res := b.processOutput(strings.NewReader(string(data)), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.output != "Pretty printed response" {
		t.Errorf("output: got %q, want %q", res.output, "Pretty printed response")
	}
	if res.sessionID != "test-session" {
		t.Errorf("sessionID: got %q, want %q", res.sessionID, "test-session")
	}

	close(ch)
	var msgs []Message
	for m := range ch {
		msgs = append(msgs, m)
	}
	if len(msgs) != 1 || msgs[0].Content != "Pretty printed response" {
		t.Errorf("expected 1 text message with content, got %d msgs", len(msgs))
	}
}

func TestOpenclawProcessOutputMultilineJSONWithLeadingLogs(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	result := openclawResult{
		Payloads: []openclawPayload{{Text: "Answer after logs"}},
		Meta:     openclawMeta{DurationMs: 100},
	}
	data, _ := json.MarshalIndent(result, "", "  ")
	input := "some startup log\nanother log line\n" + string(data)

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.output != "Answer after logs" {
		t.Errorf("output: got %q, want %q", res.output, "Answer after logs")
	}

	close(ch)
}

func TestOpenclawProcessOutputMultilineJSONWithTrailingAndJSONLogs(t *testing.T) {
	t.Parallel()

	result := openclawResult{
		Payloads: []openclawPayload{{Text: "Pretty answer"}},
		Meta: openclawMeta{
			DurationMs: 321,
			AgentMeta: map[string]any{
				"sessionId": "ses-pretty-1",
				"model":     "deepseek-chat",
				"usage": map[string]any{
					"input":  float64(50),
					"output": float64(25),
				},
			},
		},
	}
	pretty, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		input string
	}{
		{
			name:  "trailing log line after pretty-printed result",
			input: string(pretty) + "\n[plugin] shutdown complete\n",
		},
		{
			name:  "leading structured JSON log line before pretty-printed result",
			input: `{"level":"info","msg":"plugin initialized"}` + "\n" + string(pretty) + "\n",
		},
		{
			name:  "both leading JSON log and trailing log around pretty-printed result",
			input: `{"level":"debug","msg":"boot"}` + "\n" + string(pretty) + "\n(node:1234) DeprecationWarning: cleanup\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Also verify parseWholeBufferOpenclawResult directly since
			// readOpenclawStdout relies on it to detect completion on lingering
			// processes.
			if parsed, ok := parseWholeBufferOpenclawResult([]byte(tc.input)); !ok || len(parsed.Payloads) != 1 || parsed.Payloads[0].Text != "Pretty answer" {
				t.Fatalf("parseWholeBufferOpenclawResult = (%+v, ok=%v), want Pretty answer", parsed, ok)
			}

			b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
			ch := make(chan Message, 16)
			res := b.processOutput(strings.NewReader(tc.input), ch)
			close(ch)

			if res.status != "completed" {
				t.Errorf("status = %q, want completed", res.status)
			}
			if res.output != "Pretty answer" {
				t.Errorf("output = %q, want %q", res.output, "Pretty answer")
			}
			if res.sessionID != "ses-pretty-1" {
				t.Errorf("sessionID = %q, want ses-pretty-1", res.sessionID)
			}
			if res.model != "deepseek-chat" {
				t.Errorf("model = %q, want deepseek-chat", res.model)
			}
			if res.usage.InputTokens != 50 || res.usage.OutputTokens != 25 {
				t.Errorf("usage = %+v, want input=50 output=25", res.usage)
			}
		})
	}

	t.Run("same-line trailing junk after JSON object is rejected", func(t *testing.T) {
		t.Parallel()
		if _, ok := parseWholeBufferOpenclawResult([]byte(string(pretty) + "trailing-junk\n")); ok {
			t.Fatal("expected same-line trailing junk to be rejected")
		}
	})

	t.Run("streaming NDJSON events are not bypassed by a trailing result blob", func(t *testing.T) {
		t.Parallel()
		stream := `{"type":"text","sessionId":"s1","text":"streamed "}` + "\n" +
			`{"payloads":[{"text":"final"}],"meta":{"durationMs":10}}` + "\n"
		if _, ok := parseWholeBufferOpenclawResult([]byte(stream)); ok {
			t.Fatal("expected NDJSON stream with events to defer to line scanner")
		}
	})
}

// ── openclawInt64 tests ──

func TestOpenclawInt64Float(t *testing.T) {
	t.Parallel()
	data := map[string]any{"count": float64(42)}
	if got := openclawInt64(data, "count"); got != 42 {
		t.Errorf("got %d, want 42", got)
	}
}

func TestOpenclawInt64Missing(t *testing.T) {
	t.Parallel()
	data := map[string]any{}
	if got := openclawInt64(data, "count"); got != 0 {
		t.Errorf("got %d, want 0", got)
	}
}

func TestOpenclawInt64Nil(t *testing.T) {
	t.Parallel()
	data := map[string]any{"count": "not a number"}
	if got := openclawInt64(data, "count"); got != 0 {
		t.Errorf("got %d, want 0", got)
	}
}

// ── buildOpenclawArgs tests ──

// indexOf returns the first index of s in args, or -1 if absent.
func indexOf(args []string, s string) int {
	for i, a := range args {
		if a == s {
			return i
		}
	}
	return -1
}

func TestBuildOpenclawArgsMinimal(t *testing.T) {
	t.Parallel()

	args := buildOpenclawArgs("do work", "ses-1", ExecOptions{}, slog.Default())
	expected := []string{"agent", "--local", "--json", "--session-id", "ses-1", "--message", "do work"}

	if len(args) != len(expected) {
		t.Fatalf("expected %d args, got %d: %v", len(expected), len(args), args)
	}
	for i, want := range expected {
		if args[i] != want {
			t.Errorf("args[%d] = %q, want %q", i, args[i], want)
		}
	}
}

func TestBuildOpenclawArgsMapsModelToAgent(t *testing.T) {
	t.Parallel()

	// For openclaw, agent.model stores the pre-registered agent name;
	// the daemon must translate that to `--agent <name>` because the
	// CLI rejects `--model` entirely. `--system-prompt` is also
	// rejected and must not be emitted as a flag.
	args := buildOpenclawArgs("task", "ses-2", ExecOptions{
		Model:        "deepseek-v4-agent",
		SystemPrompt: "You are a helpful agent.",
	}, slog.Default())

	if idx := indexOf(args, "--model"); idx != -1 {
		t.Fatalf("unexpected --model flag at %d: %v", idx, args)
	}
	if idx := indexOf(args, "--system-prompt"); idx != -1 {
		t.Fatalf("unexpected --system-prompt flag at %d: %v", idx, args)
	}

	agentIdx := indexOf(args, "--agent")
	if agentIdx == -1 || agentIdx+1 >= len(args) {
		t.Fatalf("expected --agent <value> in args: %v", args)
	}
	if got := args[agentIdx+1]; got != "deepseek-v4-agent" {
		t.Errorf("--agent value = %q, want %q", got, "deepseek-v4-agent")
	}
}

func TestBuildOpenclawArgsKeepsAgentAndModelOverrideSeparate(t *testing.T) {
	t.Parallel()

	// The registered OpenClaw agent (--agent) keeps identity/workspace/session
	// state while the agent model override (--model) selects the underlying LLM.
	// Both must be emitted, in that order, and never collapsed into one flag.
	args := buildOpenclawArgs("task", "ses-model-override", ExecOptions{
		Model:                 "main",
		OpenclawModelOverride: "openrouter/@preset/agent-reasoning",
	}, slog.Default())

	agentIdx := indexOf(args, "--agent")
	if agentIdx == -1 || agentIdx+1 >= len(args) || args[agentIdx+1] != "main" {
		t.Fatalf("expected --agent main, got: %v", args)
	}
	modelIdx := indexOf(args, "--model")
	if modelIdx == -1 || modelIdx+1 >= len(args) || args[modelIdx+1] != "openrouter/@preset/agent-reasoning" {
		t.Fatalf("expected managed agent model override, got: %v", args)
	}
	if modelIdx <= agentIdx {
		t.Errorf("expected the model override after agent selection, got: %v", args)
	}
}

func TestOpenclawUsageModelFallback(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		reported string
		override string
		want     string
	}{
		{name: "prefers the runtime-reported model", reported: "deepseek-chat", override: "openrouter/@preset/agent-reasoning", want: "deepseek-chat"},
		{name: "falls back to the agent model override", reported: "", override: "openrouter/@preset/agent-reasoning", want: "openrouter/@preset/agent-reasoning"},
		{name: "trims whitespace", reported: "  ", override: "  openrouter/@preset/agent-reasoning  ", want: "openrouter/@preset/agent-reasoning"},
		{name: "falls back to unknown, never the agent id", reported: "", override: "", want: "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := openclawUsageModel(tc.reported, tc.override); got != tc.want {
				t.Errorf("openclawUsageModel(%q, %q) = %q, want %q", tc.reported, tc.override, got, tc.want)
			}
		})
	}
}

func TestBuildOpenclawArgsCustomAgentWinsOverModel(t *testing.T) {
	t.Parallel()

	// If the user already configured --agent via custom_args, their
	// value wins — we don't double-inject. This keeps existing configs
	// working when they later set agent.model.
	args := buildOpenclawArgs("task", "ses-2b", ExecOptions{
		Model:      "from-dropdown",
		CustomArgs: []string{"--agent", "from-custom-args"},
	}, slog.Default())

	count := 0
	for _, a := range args {
		if a == "--agent" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one --agent flag, got %d: %v", count, args)
	}
	agentIdx := indexOf(args, "--agent")
	if args[agentIdx+1] != "from-custom-args" {
		t.Errorf("custom --agent should win, got %q", args[agentIdx+1])
	}
}

func TestBuildOpenclawArgsPrependsSystemPromptToMessage(t *testing.T) {
	t.Parallel()

	args := buildOpenclawArgs("do the thing", "ses-3", ExecOptions{
		SystemPrompt: "You are a read-only agent.",
	}, slog.Default())

	msgIdx := indexOf(args, "--message")
	if msgIdx == -1 || msgIdx+1 >= len(args) {
		t.Fatalf("expected --message <value> in args: %v", args)
	}
	got := args[msgIdx+1]
	want := "You are a read-only agent.\n\ndo the thing"
	if got != want {
		t.Errorf("--message payload mismatch:\n got:  %q\n want: %q", got, want)
	}
}

func TestBuildOpenclawArgsEmptySystemPromptLeavesMessageUnchanged(t *testing.T) {
	t.Parallel()

	args := buildOpenclawArgs("just do it", "ses-4", ExecOptions{}, slog.Default())

	msgIdx := indexOf(args, "--message")
	if msgIdx == -1 || msgIdx+1 >= len(args) {
		t.Fatalf("expected --message <value> in args: %v", args)
	}
	if got := args[msgIdx+1]; got != "just do it" {
		t.Errorf("--message payload: got %q, want %q", got, "just do it")
	}
}

func TestBuildOpenclawArgsTimeout(t *testing.T) {
	t.Parallel()

	args := buildOpenclawArgs("task", "ses-5", ExecOptions{
		Timeout: 90 * time.Second,
	}, slog.Default())

	idx := indexOf(args, "--timeout")
	if idx == -1 || idx+1 >= len(args) {
		t.Fatalf("expected --timeout <value> in args: %v", args)
	}
	if got := args[idx+1]; got != "90" {
		t.Errorf("--timeout value: got %q, want %q", got, "90")
	}
}

func TestBuildOpenclawArgsFiltersBlockedCustomArgs(t *testing.T) {
	t.Parallel()

	// Users must not be able to re-introduce the banned flags via custom_args —
	// they would crash `openclaw agent` just like the direct forward did.
	args := buildOpenclawArgs("task", "ses-6", ExecOptions{
		OpenclawModelOverride: "openrouter/@preset/agent-long",
		CustomArgs: []string{
			"--agent", "research-bot",
			"--model", "gpt-4o",
			"--system-prompt", "You are helpful",
			"--session-id", "hijacked",
			"--message", "hijacked",
		},
	}, slog.Default())

	if count := countOccurrences(args, "--model"); count != 1 {
		t.Errorf("expected only the managed --model override, got: %v", args)
	} else if idx := indexOf(args, "--model"); idx+1 >= len(args) || args[idx+1] != "openrouter/@preset/agent-long" {
		t.Errorf("custom --model should be filtered in favor of the managed override: %v", args)
	}
	if idx := indexOf(args, "--system-prompt"); idx != -1 {
		t.Errorf("--system-prompt should be filtered from custom_args: %v", args)
	}
	// Whitelisted pass-through flag must survive filtering.
	if idx := indexOf(args, "--agent"); idx == -1 || idx+1 >= len(args) || args[idx+1] != "research-bot" {
		t.Errorf("expected --agent research-bot to survive filtering: %v", args)
	}
	// --session-id and --message appear exactly once — the daemon-managed ones.
	if count := countOccurrences(args, "--session-id"); count != 1 {
		t.Errorf("expected 1 --session-id (daemon-managed), got %d: %v", count, args)
	}
	if count := countOccurrences(args, "--message"); count != 1 {
		t.Errorf("expected 1 --message (daemon-managed), got %d: %v", count, args)
	}
}

// ── Mode matrix (issue #3260) ──
//
// `openclaw agent` runs through the Gateway by default; `--local` is the
// embedded-mode escape hatch. Multica historically hard-coded `--local` so
// every spawn went embedded. The OpenclawMode field lets a user-configured
// agent opt into Gateway routing by setting mode="gateway" in runtime_config.

func TestBuildOpenclawArgsLocalModeIsDefault(t *testing.T) {
	t.Parallel()

	// Both empty and explicit "local" must keep the historical --local
	// behaviour so existing agents do not silently change routing.
	for _, mode := range []string{"", "local"} {
		args := buildOpenclawArgs("do work", "ses-local", ExecOptions{
			OpenclawMode: mode,
		}, slog.Default())
		if idx := indexOf(args, "--local"); idx == -1 {
			t.Errorf("mode=%q: expected --local in args, got %v", mode, args)
		}
	}
}

func TestBuildOpenclawArgsGatewayModeDropsLocal(t *testing.T) {
	t.Parallel()

	args := buildOpenclawArgs("do work", "ses-gw", ExecOptions{
		OpenclawMode: "gateway",
	}, slog.Default())

	if idx := indexOf(args, "--local"); idx != -1 {
		t.Errorf("gateway mode must not append --local, got %v", args)
	}
	// Daemon-managed flags must still be present so the run is well-formed.
	for _, want := range []string{"agent", "--json", "--session-id", "--message"} {
		if idx := indexOf(args, want); idx == -1 {
			t.Errorf("gateway mode dropped daemon-managed flag %q: %v", want, args)
		}
	}
}

func TestBuildOpenclawArgsGatewayModeStillFiltersLocalFromCustomArgs(t *testing.T) {
	t.Parallel()

	// Mode is the single source of truth for local/gateway routing. A user
	// trying to re-introduce --local via custom_args under gateway mode is
	// expressing contradictory intent; the filter wins so the run actually
	// reaches the gateway as the agent config requested.
	args := buildOpenclawArgs("do work", "ses-mix", ExecOptions{
		OpenclawMode: "gateway",
		CustomArgs:   []string{"--local"},
	}, slog.Default())

	if idx := indexOf(args, "--local"); idx != -1 {
		t.Errorf("gateway mode must filter custom_args --local, got %v", args)
	}
}

func TestOpenclawProcessOutputExtractsModelFromAgentMeta(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	// Mirrors a real openclaw `--json` blob captured locally: agentMeta
	// carries the actual LLM identifier under `model`, alongside the
	// session id, provider, and usage. The dashboard previously bucketed
	// usage under `unknown` because this field wasn't read; we now want
	// it surfaced as the runtime's reported model string.
	result := openclawResult{
		Payloads: []openclawPayload{{Text: "ok"}},
		Meta: openclawMeta{
			DurationMs: 9501,
			AgentMeta: map[string]any{
				"sessionId": "multica-1776752018613706000",
				"provider":  "deepseek",
				"model":     "deepseek-chat",
				"usage": map[string]any{
					"input":      float64(414),
					"output":     float64(163),
					"cacheRead":  float64(33280),
					"cacheWrite": float64(0),
				},
			},
		},
	}
	data, _ := json.Marshal(result)

	res := b.processOutput(strings.NewReader(string(data)), ch)

	if res.model != "deepseek-chat" {
		t.Errorf("model: got %q, want %q", res.model, "deepseek-chat")
	}
	if res.sessionID != "multica-1776752018613706000" {
		t.Errorf("sessionID: got %q", res.sessionID)
	}
	if res.usage.InputTokens != 414 {
		t.Errorf("input tokens: got %d, want 414", res.usage.InputTokens)
	}
}

func TestOpenclawProcessOutputModelEmptyWhenAgentMetaOmitsIt(t *testing.T) {
	t.Parallel()

	// Older openclaw versions / partial outputs may not include `model`
	// in agentMeta. processOutput must surface "" so the Execute loop
	// can fall back to opts.Model (the agent name) and ultimately the
	// daemon's "unknown" placeholder, preserving prior behavior for
	// runtimes that haven't been upgraded.
	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	result := openclawResult{
		Payloads: []openclawPayload{{Text: "ok"}},
		Meta: openclawMeta{
			AgentMeta: map[string]any{
				"sessionId": "ses_xyz",
				"usage": map[string]any{
					"input":  float64(10),
					"output": float64(5),
				},
			},
		},
	}
	data, _ := json.Marshal(result)

	res := b.processOutput(strings.NewReader(string(data)), ch)

	if res.model != "" {
		t.Errorf("model: got %q, want empty", res.model)
	}
}

// TestOpenclawProcessOutputWholeBufferPrettyJSON is the regression test for
// the WOR-10 follow-up. Before this fix, processOutput scanned line-by-line
// and only attempted a whole-buffer parse from a fragile fallback path that
// could fail under partial / chunked reads. This test feeds a heavily
// pretty-printed result blob (deeply indented, with nested objects and
// arrays spanning many lines) through processOutput and asserts it parses
// cleanly via the new whole-buffer fast path.
func TestOpenclawProcessOutputWholeBufferPrettyJSON(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	// Hand-crafted, indented JSON that exercises the multi-line path
	// every byte: opening brace alone on a line, deeply indented inner
	// keys, multi-payload array, nested agentMeta with a usage map.
	input := `{
  "payloads": [
    {
      "text": "Pretty printed answer line 1.\n"
    },
    {
      "text": "Pretty printed answer line 2."
    }
  ],
  "meta": {
    "durationMs": 9501,
    "agentMeta": {
      "sessionId": "ses_pretty_printed",
      "provider": "openrouter",
      "model": "anthropic/claude-opus-4.7",
      "usage": {
        "input": 414,
        "output": 163,
        "cacheRead": 33280,
        "cacheWrite": 0
      }
    }
  }
}
`

	res := b.processOutput(strings.NewReader(input), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.errMsg != "" {
		t.Errorf("errMsg: got %q, want empty", res.errMsg)
	}
	wantOutput := "Pretty printed answer line 1.\nPretty printed answer line 2."
	if res.output != wantOutput {
		t.Errorf("output: got %q, want %q", res.output, wantOutput)
	}
	if res.sessionID != "ses_pretty_printed" {
		t.Errorf("sessionID: got %q, want %q", res.sessionID, "ses_pretty_printed")
	}
	if res.model != "anthropic/claude-opus-4.7" {
		t.Errorf("model: got %q, want %q", res.model, "anthropic/claude-opus-4.7")
	}
	if res.usage.InputTokens != 414 {
		t.Errorf("input tokens: got %d, want 414", res.usage.InputTokens)
	}
	if res.usage.OutputTokens != 163 {
		t.Errorf("output tokens: got %d, want 163", res.usage.OutputTokens)
	}
	if res.usage.CacheReadTokens != 33280 {
		t.Errorf("cache read: got %d, want 33280", res.usage.CacheReadTokens)
	}

	close(ch)
	var msgs []Message
	for m := range ch {
		msgs = append(msgs, m)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 text messages, got %d", len(msgs))
	}
}

// TestOpenclawProcessOutputDeeplyIndentedFixture re-runs the recorded
// stdout fixture from openclaw 2026.5.5 specifically through the
// whole-buffer fast path. The fixture is 1070 lines of pretty-printed
// JSON — exactly the shape that misfired in production when the daemon's
// line-by-line scanner saw partial reads. Asserts the result parses on
// the first attempt without falling through to NDJSON scanning.
func TestOpenclawProcessOutputDeeplyIndentedFixture(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("testdata/openclaw-2026.5.5-stdout.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	// Sanity-check we're actually exercising multi-line input. If someone
	// rewrites the fixture as a single-line blob, this test stops covering
	// the bug it was written for.
	if !strings.Contains(string(data), "\n  ") {
		t.Fatalf("fixture is not pretty-printed; this test must run against multi-line JSON")
	}

	result, ok := parseWholeBufferOpenclawResult(data)
	if !ok {
		t.Fatalf("parseWholeBufferOpenclawResult failed; the whole-buffer fast path is broken")
	}
	if result.Payloads == nil {
		t.Errorf("expected payloads to populate from whole-buffer parse")
	}
	if result.Meta.DurationMs == 0 {
		t.Errorf("expected meta.durationMs to populate from whole-buffer parse")
	}
}

// TestOpenclawProcessOutputEmptyBufferCanonicalError pins the empty-buffer
// failure path: the canonical "openclaw returned no parseable output"
// string is preserved verbatim so existing dashboards and log-grep tooling
// keep matching. Any change to the wording must be coordinated with those
// consumers (see the openclawNoParseableOutput constant).
func TestOpenclawProcessOutputEmptyBufferCanonicalError(t *testing.T) {
	t.Parallel()

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	res := b.processOutput(strings.NewReader(""), ch)

	if res.status != "failed" {
		t.Errorf("status: got %q, want %q", res.status, "failed")
	}
	if res.errMsg != "openclaw returned no parseable output" {
		t.Errorf("errMsg: got %q, want canonical empty-buffer message", res.errMsg)
	}

	close(ch)
}

func countOccurrences(args []string, s string) int {
	n := 0
	for _, a := range args {
		if a == s {
			n++
		}
	}
	return n
}

// TestOpenclawProcessOutputStdoutFixture is the regression test for WOR-10.
// It feeds a recorded `openclaw agent --local --json` blob (captured from
// openclaw 2026.5.5 at the time of the fix) into processOutput exactly as
// the swapped pipe would deliver it, and asserts the result + messages parse.
//
// Before the fix, the daemon read this same byte stream from stderr (where
// nothing was written), produced "openclaw returned no parseable output",
// and surfaced a system-typed comment to users. After the fix, processOutput
// reads from stdout and this fixture parses cleanly.
func TestOpenclawProcessOutputStdoutFixture(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("testdata/openclaw-2026.5.5-stdout.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	if len(data) < 1000 {
		t.Fatalf("fixture too small (%d bytes); did the file get truncated?", len(data))
	}

	b := &openclawBackend{cfg: Config{Logger: slog.Default()}}
	ch := make(chan Message, 256)

	res := b.processOutput(strings.NewReader(string(data)), ch)

	if res.status != "completed" {
		t.Errorf("status: got %q, want %q", res.status, "completed")
	}
	if res.errMsg != "" {
		t.Errorf("errMsg: got %q, want empty", res.errMsg)
	}
	if res.output != "hi" {
		t.Errorf("output: got %q, want %q", res.output, "hi")
	}
	if res.sessionID == "" {
		t.Errorf("sessionID: got empty, want non-empty")
	}
	if res.model != "anthropic/claude-opus-4.7" {
		t.Errorf("model: got %q, want %q", res.model, "anthropic/claude-opus-4.7")
	}
	if res.usage.InputTokens != 34620 {
		t.Errorf("usage.InputTokens: got %d, want %d", res.usage.InputTokens, 34620)
	}
	if res.usage.OutputTokens != 6 {
		t.Errorf("usage.OutputTokens: got %d, want %d", res.usage.OutputTokens, 6)
	}
	if res.usage.CacheWriteTokens != 46482 {
		t.Errorf("usage.CacheWriteTokens: got %d, want %d", res.usage.CacheWriteTokens, 46482)
	}

	close(ch)

	// At least one MessageText event should have been emitted carrying "hi".
	var gotText bool
	for msg := range ch {
		if msg.Type == MessageText && strings.Contains(msg.Content, "hi") {
			gotText = true
		}
	}
	if !gotText {
		t.Errorf("expected a MessageText event containing %q", "hi")
	}
}

// ── Version gate tests (MUL-1803) ──

func TestParseOpenclawVersion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{"bare", "2026.5.5", "2026.5.5", true},
		{"with prefix", "openclaw 2026.5.5", "2026.5.5", true},
		{"with v prefix", "openclaw v2026.5.5", "2026.5.5", true},
		{"with commit suffix", "openclaw 2026.5.5 c37871e", "2026.5.5", true},
		{"trailing newline", "openclaw 2026.5.5\n", "2026.5.5", true},
		{"two segments rejected", "openclaw 2026.5", "", false},
		{"no version at all", "openclaw build info", "", false},
		{"empty", "", "", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := parseOpenclawVersion(c.in)
			if ok != c.ok {
				t.Fatalf("ok = %v, want %v (input=%q)", ok, c.ok, c.in)
			}
			if got != c.want {
				t.Errorf("got %q, want %q (input=%q)", got, c.want, c.in)
			}
		})
	}
}

func TestCompareOpenclawVersion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		a, b string
		want int
	}{
		{"2026.5.5", "2026.5.5", 0},
		{"2026.5.4", "2026.5.5", -1},
		{"2026.5.6", "2026.5.5", 1},
		{"2026.4.99", "2026.5.0", -1},
		{"2027.0.0", "2026.99.99", 1},
		{"0.0.0", "2026.5.5", -1},
	}

	for _, c := range cases {
		got := compareOpenclawVersion(c.a, c.b)
		if got != c.want {
			t.Errorf("compareOpenclawVersion(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// TestOpenclawExecuteRejectsOldVersion verifies that an openclaw build
// older than minOpenclawVersion is blocked at task-start with a
// user-facing error naming the detected version and the upgrade
// command. Without this gate, the task would silently fail with
// "openclaw returned no parseable output" because pre-2026.5 builds
// emit JSON on stderr (see PR #2101).
func TestOpenclawExecuteRejectsOldVersion(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}

	fakePath := filepath.Join(t.TempDir(), "openclaw")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then\n" +
		"  echo 'openclaw 2026.4.9 abc123'\n" +
		"  exit 0\n" +
		"fi\n" +
		"echo 'fake openclaw should not have been invoked' >&2\n" +
		"exit 99\n"
	writeTestExecutable(t, fakePath, []byte(script))

	backend, err := New("openclaw", Config{ExecutablePath: fakePath, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("new openclaw backend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = backend.Execute(ctx, "prompt-ignored", ExecOptions{Timeout: 5 * time.Second})
	if err == nil {
		t.Fatal("expected Execute to return a version error, got nil")
	}
	msg := err.Error()
	for _, want := range []string{"2026.4.9", "2026.5.5", "openclaw update"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error message missing %q: %s", want, msg)
		}
	}
}

// TestOpenclawExecuteAllowsCurrentVersion verifies that an openclaw
// build at or above minOpenclawVersion clears the version gate and
// proceeds to the actual run. The fake exits without producing JSON,
// so the eventual Result is a downstream failure — but the failure
// must NOT be the version-gate error.
func TestOpenclawExecuteAllowsCurrentVersion(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}

	fakePath := filepath.Join(t.TempDir(), "openclaw")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then\n" +
		"  echo 'openclaw 2026.5.5 c37871e'\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 0\n"
	writeTestExecutable(t, fakePath, []byte(script))

	backend, err := New("openclaw", Config{ExecutablePath: fakePath, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("new openclaw backend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "prompt-ignored", ExecOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("Execute returned synchronous error past the version gate: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	select {
	case result := <-session.Result:
		if strings.Contains(result.Error, "openclaw update") {
			t.Errorf("version gate fired for a current version: %q", result.Error)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for result")
	}
}

func TestClassifyOpenclawStateLockFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		message string
		want    openclawStateLockFailure
	}{
		{
			name:    "ownership acquisition timeout",
			message: `GatewayLockError("failed to acquire gateway state ownership; waited 10000ms for Gateway state ownership")`,
			want:    openclawStateLockOwnership,
		},
		{
			name:    "resident gateway refusal",
			message: `GatewayLockError("A Gateway is running for this state directory (pid 123, port 18789). Run without --local to use it, or stop the Gateway first (openclaw gateway stop).")`,
			want:    openclawStateLockResidentGateway,
		},
		{
			name:    "state directory ownership lock",
			message: "OpenClaw could not acquire the state-directory ownership lock",
			want:    openclawStateLockOwnership,
		},
		{
			name:    "state dir ownership lock",
			message: "failed to acquire state dir ownership lock",
			want:    openclawStateLockOwnership,
		},
		{
			name:    "unrelated lock error",
			message: "failed to acquire workspace ownership lock",
			want:    openclawStateLockNone,
		},
		{
			name:    "unrelated openclaw error",
			message: "openclaw returned no parseable output",
			want:    openclawStateLockNone,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := classifyOpenclawStateLockFailure(tt.message); got != tt.want {
				t.Fatalf("classifyOpenclawStateLockFailure(%q) = %v, want %v", tt.message, got, tt.want)
			}
		})
	}
}

func TestOpenclawStateLockGuidance(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		message        string
		wantContains   []string
		wantNotContain []string
	}{
		{
			name:    "resident gateway recommends gateway mode",
			message: `GatewayLockError("A Gateway is running for this state directory (pid 123, port 18789). Run without --local to use it, or stop the Gateway first (openclaw gateway stop).")`,
			wantContains: []string{
				"runtime_config.mode",
				"gateway",
				"openclaw gateway stop",
			},
		},
		{
			name:    "ownership lock recommends dedicated directory",
			message: `GatewayLockError("failed to acquire gateway state ownership; waited 10000ms for Gateway state ownership")`,
			wantContains: []string{
				"backends.openclaw.state_dir",
				"OPENCLAW_STATE_DIR",
				"separate credentials and sessions",
			},
			wantNotContain: []string{"runtime_config.mode"},
		},
		{
			name:    "unrelated error",
			message: "openclaw returned no parseable output",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			guidance, ok := openclawStateLockGuidance(tt.message)
			if len(tt.wantContains) == 0 && len(tt.wantNotContain) == 0 {
				if ok || guidance != "" {
					t.Fatalf("openclawStateLockGuidance(%q) = %q, %v; want no guidance", tt.message, guidance, ok)
				}
				return
			}
			if !ok {
				t.Fatalf("openclawStateLockGuidance(%q) returned no guidance", tt.message)
			}
			for _, want := range tt.wantContains {
				if !strings.Contains(guidance, want) {
					t.Errorf("guidance missing %q: %s", want, guidance)
				}
			}
			for _, unwanted := range tt.wantNotContain {
				if strings.Contains(guidance, unwanted) {
					t.Errorf("guidance unexpectedly contains %q: %s", unwanted, guidance)
				}
			}
		})
	}
}

func TestOpenclawExecuteReportsStateOwnershipLockAction(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}

	tests := []struct {
		name         string
		mode         string
		stderr       string
		wantContains []string
		wantAbsent   []string
	}{
		{
			name:   "local ownership timeout",
			stderr: `GatewayLockError("failed to acquire gateway state ownership; waited 10000ms for Gateway state ownership")`,
			wantContains: []string{
				"backends.openclaw.state_dir",
				"OPENCLAW_STATE_DIR",
				"failed to acquire gateway state ownership",
			},
		},
		{
			name:   "local resident gateway",
			stderr: `GatewayLockError("A Gateway is running for this state directory (pid 123, port 18789). Run without --local to use it, or stop the Gateway first (openclaw gateway stop).")`,
			wantContains: []string{
				"runtime_config.mode",
				"openclaw gateway stop",
				"A Gateway is running for this state directory",
			},
		},
		{
			name:       "gateway mode unchanged",
			mode:       "gateway",
			stderr:     `GatewayLockError("A Gateway is running for this state directory (pid 123, port 18789). Run without --local to use it, or stop the Gateway first (openclaw gateway stop).")`,
			wantAbsent: []string{"runtime_config.mode", "backends.openclaw.state_dir", "openclaw gateway stop"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fakePath := filepath.Join(t.TempDir(), "openclaw")
			script := "#!/bin/sh\n" +
				"if [ \"$1\" = \"--version\" ]; then\n" +
				"  echo 'openclaw 2026.5.5 c37871e'\n" +
				"  exit 0\n" +
				"fi\n" +
				"echo '" + tt.stderr + "' >&2\n" +
				"exit 1\n"
			writeTestExecutable(t, fakePath, []byte(script))

			backend, err := New("openclaw", Config{ExecutablePath: fakePath, Logger: slog.Default()})
			if err != nil {
				t.Fatalf("new openclaw backend: %v", err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			session, err := backend.Execute(ctx, "prompt", ExecOptions{
				Timeout:      5 * time.Second,
				OpenclawMode: tt.mode,
			})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			go func() {
				for range session.Messages {
				}
			}()

			select {
			case result := <-session.Result:
				if result.Status != "failed" {
					t.Fatalf("status = %q, want failed", result.Status)
				}
				for _, want := range tt.wantContains {
					if !strings.Contains(result.Error, want) {
						t.Errorf("error missing %q: %s", want, result.Error)
					}
				}
				for _, unwanted := range tt.wantAbsent {
					if strings.Contains(result.Error, unwanted) {
						t.Errorf("error unexpectedly contains %q: %s", unwanted, result.Error)
					}
				}
			case <-time.After(10 * time.Second):
				t.Fatal("timeout waiting for result")
			}
		})
	}
}
