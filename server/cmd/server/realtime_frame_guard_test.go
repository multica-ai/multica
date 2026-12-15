package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type frameGuardCaptureBroadcaster struct {
	frames [][]byte
}

func (c *frameGuardCaptureBroadcaster) BroadcastToScope(_, _ string, msg []byte) {
	c.frames = append(c.frames, append([]byte(nil), msg...))
}
func (c *frameGuardCaptureBroadcaster) BroadcastToWorkspace(_ string, msg []byte) {
	c.frames = append(c.frames, append([]byte(nil), msg...))
}
func (c *frameGuardCaptureBroadcaster) SendToUser(_ string, msg []byte, _ ...string) {
	c.frames = append(c.frames, append([]byte(nil), msg...))
}
func (c *frameGuardCaptureBroadcaster) Broadcast(msg []byte) {
	c.frames = append(c.frames, append([]byte(nil), msg...))
}

func TestRealtimeTaskMessageGuard_PreservesInProcessAndBoundsOutbound(t *testing.T) {
	realtime.M.Reset()
	t.Cleanup(realtime.M.Reset)

	bus := events.New()
	capBroadcaster := &frameGuardCaptureBroadcaster{}

	// Simulate an in-process channel subscriber (Telegram/WeCom) registered on
	// the same bus: it MUST continue receiving the complete untruncated payload.
	var inProcessReceived protocol.TaskMessagePayload
	bus.Subscribe(protocol.EventTaskMessage, func(e events.Event) {
		if p, ok := e.Payload.(protocol.TaskMessagePayload); ok {
			inProcessReceived = p
		}
	})
	registerListeners(bus, capBroadcaster)

	largeOutput := strings.Repeat("输出日志LINE-0123456789\n", 45000) // > 1 MiB
	largeChineseContent := strings.Repeat("中文回复内容测试代码块```go\nfmt.Println(\"hi\")\n```\n", 500)
	largeInput := map[string]any{
		"command": strings.Repeat("echo 中文参数 && ", 600),
		"nested": map[string]any{
			"blob": strings.Repeat("数据块", 3000),
		},
	}
	originalCommand := largeInput["command"].(string)
	originalBlob := largeInput["nested"].(map[string]any)["blob"].(string)

	payload := protocol.TaskMessagePayload{
		CallID:  "call-1",
		TaskID:  "task-1",
		IssueID: "issue-1",
		Seq:     7,
		Type:    "tool_result",
		Tool:    "bash",
		Content: largeChineseContent,
		Input:   largeInput,
		Output:  largeOutput,
	}

	bus.Publish(events.Event{
		Type:        protocol.EventTaskMessage,
		WorkspaceID: "ws-1",
		TaskID:      "task-1",
		ActorID:     "agent-1",
		ActorType:   "agent",
		Payload:     payload,
	})

	// 1. In-process subscriber and original map remain 100% lossless & unmutated.
	if len(inProcessReceived.Output) != len(largeOutput) {
		t.Fatalf("in-process subscriber output len = %d, want %d", len(inProcessReceived.Output), len(largeOutput))
	}
	if len(inProcessReceived.Content) != len(largeChineseContent) {
		t.Fatalf("in-process subscriber content len = %d, want %d", len(inProcessReceived.Content), len(largeChineseContent))
	}
	if largeInput["command"].(string) != originalCommand {
		t.Fatal("original input map command was mutated")
	}
	if largeInput["nested"].(map[string]any)["blob"].(string) != originalBlob {
		t.Fatal("original nested input map was mutated")
	}

	// 2. Outbound WS frame is valid JSON <= 24 KiB with UTF-8 valid bounded fields.
	if len(capBroadcaster.frames) != 1 {
		t.Fatalf("broadcast frames = %d, want 1", len(capBroadcaster.frames))
	}
	frame := capBroadcaster.frames[0]
	if len(frame) > taskMessageFrameTargetMax {
		t.Fatalf("outbound frame bytes = %d, want <= %d", len(frame), taskMessageFrameTargetMax)
	}
	var env struct {
		Type    string                      `json:"type"`
		Payload protocol.TaskMessagePayload `json:"payload"`
	}
	if err := json.Unmarshal(frame, &env); err != nil {
		t.Fatalf("outbound frame is not valid JSON: %v", err)
	}
	if env.Type != protocol.EventTaskMessage {
		t.Fatalf("frame type = %q, want %q", env.Type, protocol.EventTaskMessage)
	}
	if len(env.Payload.Content) > taskMessageContentMaxBytes {
		t.Fatalf("content bytes = %d, want <= %d", len(env.Payload.Content), taskMessageContentMaxBytes)
	}
	if !utf8.ValidString(env.Payload.Content) {
		t.Fatal("truncated content is not valid UTF-8")
	}
	if len(env.Payload.Output) > taskMessageOutputMaxBytes {
		t.Fatalf("output bytes = %d, want <= %d", len(env.Payload.Output), taskMessageOutputMaxBytes)
	}
	if !utf8.ValidString(env.Payload.Output) {
		t.Fatal("truncated output is not valid UTF-8")
	}
	inputJSON, err := json.Marshal(env.Payload.Input)
	if err != nil {
		t.Fatalf("marshal truncated input: %v", err)
	}
	if len(inputJSON) > taskMessageInputMaxBytes {
		t.Fatalf("input JSON bytes = %d, want <= %d", len(inputJSON), taskMessageInputMaxBytes)
	}
	if !utf8.Valid(inputJSON) {
		t.Fatal("truncated input JSON is not valid UTF-8")
	}
	if env.Payload.OutputTruncated == nil || !*env.Payload.OutputTruncated {
		t.Fatalf("tool_result OutputTruncated = %v, want true", env.Payload.OutputTruncated)
	}
	if got := realtime.M.TaskMessageTruncatedTotal.Load(); got != 1 {
		t.Fatalf("TaskMessageTruncatedTotal = %d, want 1", got)
	}
}

func TestRealtimeTaskMessageGuard_InputFoldAndEscapingBudget(t *testing.T) {
	realtime.M.Reset()
	t.Cleanup(realtime.M.Reset)

	// Unshrinkable many-key input map must fold to {"_truncated": true, "_preview": "..."} <= 4 KiB.
	manyKeys := make(map[string]any, 400)
	for i := 0; i < 400; i++ {
		manyKeys[fmt.Sprintf("%s_%04d", strings.Repeat("k", 20), i)] = i
	}
	p := guardOutboundTaskMessage(protocol.TaskMessagePayload{
		TaskID: "task-2",
		Seq:    1,
		Type:   "tool_use",
		Tool:   "custom",
		Input:  manyKeys,
	})
	rawInput, err := json.Marshal(p.Input)
	if err != nil {
		t.Fatalf("marshal folded input: %v", err)
	}
	if len(rawInput) > taskMessageInputMaxBytes {
		t.Fatalf("folded input bytes = %d, want <= %d", len(rawInput), taskMessageInputMaxBytes)
	}
	if truncatedFlag, _ := p.Input["_truncated"].(bool); !truncatedFlag {
		t.Fatalf("expected folded input with _truncated=true, got %s", rawInput)
	}
	if p.OutputTruncated != nil {
		t.Fatalf("tool_use should not set OutputTruncated, got %v", *p.OutputTruncated)
	}

	// Worst-case JSON escaping: '<' expands to "\u003c" (6x). Whole frame MUST still stay <= 24 KiB.
	escaped := guardOutboundTaskMessage(protocol.TaskMessagePayload{
		TaskID:  "task-3",
		Seq:     2,
		Type:    "tool_result",
		Content: strings.Repeat("<", 10*1024),
		Output:  strings.Repeat("<", 8*1024),
	})
	frame, err := json.Marshal(map[string]any{
		"type":       protocol.EventTaskMessage,
		"payload":    escaped,
		"actor_id":   "agent-1",
		"actor_type": "agent",
	})
	if err != nil {
		t.Fatalf("marshal escaped frame: %v", err)
	}
	if len(frame) > taskMessageFrameTargetMax {
		t.Fatalf("escaped frame bytes = %d, want <= %d", len(frame), taskMessageFrameTargetMax)
	}
	if escaped.OutputTruncated == nil || !*escaped.OutputTruncated {
		t.Fatal("expected OutputTruncated=true after whole-frame tightening")
	}
}

func TestRealtimeTaskMessageGuard_RestrictedToolAndSmallPassThrough(t *testing.T) {
	realtime.M.Reset()
	t.Cleanup(realtime.M.Reset)

	// Small normal message passes through without truncation count.
	small := protocol.TaskMessagePayload{
		TaskID:  "task-small",
		Seq:     1,
		Type:    "text",
		Content: strings.Repeat("正常中文回复", 300), // ~5.4 KiB <= 12 KiB budget
	}
	got := guardOutboundTaskMessage(small)
	if got.Content != small.Content {
		t.Fatal("content within 12 KiB budget should not be truncated")
	}
	if realtime.M.TaskMessageTruncatedTotal.Load() != 0 {
		t.Fatalf("small message incremented TaskMessageTruncatedTotal")
	}

	// Restricted tool frame path also enforces <= 24 KiB on full copy without mutating stripped copy.
	e := events.Event{
		Type:                  protocol.EventTaskMessage,
		WorkspaceID:           "ws-1",
		TaskID:                "task-r",
		ToolDetailsRestricted: true,
		ToolDetailReaders:     map[string]bool{"u1": true},
	}
	bigTool := protocol.TaskMessagePayload{
		TaskID: "task-r",
		Seq:    5,
		Type:   "tool_result",
		Tool:   "bash",
		Output: strings.Repeat("x", 100*1024),
	}
	fullFrame, err := taskMessageFrame(e, bigTool)
	if err != nil {
		t.Fatalf("taskMessageFrame(full): %v", err)
	}
	if len(fullFrame) > taskMessageFrameTargetMax {
		t.Fatalf("restricted full frame bytes = %d, want <= %d", len(fullFrame), taskMessageFrameTargetMax)
	}
	strippedFrame, err := taskMessageFrame(e, bigTool.WithoutToolDetails())
	if err != nil {
		t.Fatalf("taskMessageFrame(stripped): %v", err)
	}
	if !strings.Contains(string(strippedFrame), `"details_hidden":true`) {
		t.Fatalf("stripped frame lost details_hidden: %s", strippedFrame)
	}
	if got := realtime.M.TaskMessageTruncatedTotal.Load(); got != 1 {
		t.Fatalf("TaskMessageTruncatedTotal = %d, want 1 (stripped frame must not count)", got)
	}
}

func TestRealtimeTaskMessageGuard_OversizedMetadataAndHashedCallID(t *testing.T) {
	realtime.M.Reset()
	t.Cleanup(realtime.M.Reset)

	// 30 KiB Tool name + empty Input/Content/Output must NOT bypass fast path.
	sharedPrefix := strings.Repeat("c", 30*1024)
	callIDA := sharedPrefix + "-call-A"
	callIDB := sharedPrefix + "-call-B"

	useA := guardOutboundTaskMessage(protocol.TaskMessagePayload{
		TaskID: "task-meta",
		Seq:    1,
		Type:   "tool_use",
		Tool:   strings.Repeat("t", 30*1024),
		CallID: callIDA,
	})
	resA := guardOutboundTaskMessage(protocol.TaskMessagePayload{
		TaskID: "task-meta",
		Seq:    2,
		Type:   "tool_result",
		Tool:   strings.Repeat("t", 30*1024),
		CallID: callIDA,
	})
	useB := guardOutboundTaskMessage(protocol.TaskMessagePayload{
		TaskID: "task-meta",
		Seq:    3,
		Type:   "tool_use",
		Tool:   strings.Repeat("t", 30*1024),
		CallID: callIDB,
	})

	for name, payload := range map[string]protocol.TaskMessagePayload{"useA": useA, "resA": resA, "useB": useB} {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		if len(raw) > taskMessageFrameTargetMax {
			t.Fatalf("%s bytes = %d, want <= %d", name, len(raw), taskMessageFrameTargetMax)
		}
		if len(payload.Tool) > taskMessageMetadataMaxBytes {
			t.Fatalf("%s Tool len = %d, want <= %d", name, len(payload.Tool), taskMessageMetadataMaxBytes)
		}
		if !strings.HasPrefix(payload.CallID, "sha256:") {
			t.Fatalf("%s CallID = %q, want sha256: digest", name, payload.CallID)
		}
	}
	if useA.CallID != resA.CallID {
		t.Fatalf("matching oversized CallIDs diverged: %q vs %q", useA.CallID, resA.CallID)
	}
	if useA.CallID == useB.CallID {
		t.Fatalf("distinct oversized CallIDs with identical prefix collided: %q", useA.CallID)
	}

	// Map payload with oversized metadata is also bounded <= 24 KiB.
	guardedMap := guardOutboundTaskMessageMap(map[string]any{
		"task_id": "task-map",
		"seq":     4,
		"type":    "tool_use",
		"tool":    strings.Repeat("m", 30*1024),
		"call_id": callIDA,
	})
	mapRaw, err := json.Marshal(guardedMap)
	if err != nil {
		t.Fatalf("marshal guarded map: %v", err)
	}
	if len(mapRaw) > taskMessageFrameTargetMax {
		t.Fatalf("guarded map bytes = %d, want <= %d", len(mapRaw), taskMessageFrameTargetMax)
	}
	if guardedMap["call_id"] != useA.CallID {
		t.Fatalf("map CallID = %v, want deterministic %q", guardedMap["call_id"], useA.CallID)
	}
}
