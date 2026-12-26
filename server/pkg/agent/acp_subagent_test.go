package agent

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestACPSubagentSessions(t *testing.T) {
	var messages []Message
	c := &hermesClient{
		subagents:    &acpSubagents{root: "root"},
		onMessage:    func(m Message) { messages = append(messages, m) },
		onPromptDone: func(hermesPromptResult) { t.Fatal("child ended the parent") },
	}
	frame := func(id, update string) {
		c.handleLine(fmt.Sprintf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%q,"update":%s}}`, id, update))
	}
	announce := `{"sessionUpdate":"subagent_update","sessionId":"a","title":"Scout","state":{"state":"running"}}`
	frame("a", `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"unannounced"}}`)
	c.handleLine(`{"method":"session/update","params":{"sessionId":17,"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"invalid"}}}}`)
	frame("unknown", announce)
	frame("root", announce)
	frame("root", announce)
	frame("a", announce)
	frame("a", `{"sessionUpdate":"subagent_update","sessionId":"root"}`)
	frame("a", `{"sessionUpdate":"subagent_update","sessionId":"b","state":{"state":"requires_action"}}`)
	frame("root", `{"sessionUpdate":"subagent_update","sessionId":"b","state":{"state":"idle"}}`)
	if len(messages) != 2 || messages[1].Subagent.ParentSessionID != "a" || c.subagents.active.Load() != 2 {
		t.Fatalf("invalid tree: %+v", messages)
	}

	for _, id := range []string{"root", "a", "b"} {
		frame(id, fmt.Sprintf(`{"sessionUpdate":"tool_call","toolCallId":"same","title":"Read","rawInput":{"path":%q}}`, id))
	}
	frame("a", `{"sessionUpdate":"tool_call","toolCallId":"same","title":"duplicate","rawInput":{}}`)
	for _, id := range []string{"b", "root", "a", "b"} {
		frame(id, fmt.Sprintf(`{"sessionUpdate":"tool_call_update","toolCallId":"same","status":"completed","rawOutput":%q}`, id))
	}
	if len(messages) != 8 || messages[2].Subagent != nil || messages[6].Subagent != nil || messages[3].Subagent.SessionID != "a" || messages[5].Subagent.SessionID != "b" || messages[7].Output != "a" {
		t.Fatalf("tool pairing: %+v", messages)
	}

	frame("b", `{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"consider"}}`)
	frame("b", `{"sessionUpdate":"plan","entries":[{"content":"verify","status":"pending","priority":"high"}]}`)
	frame("a", `{"sessionUpdate":"session_message","messageId":"m","content":[{"type":"text","text":"look"}]}`)
	frame("a", `{"sessionUpdate":"session_message_chunk","messageId":"m","content":{"type":"text","text":" here"}}`)
	frame("b", `{"sessionUpdate":"usage_update","size":100,"used":40,"cost":{"currency":"USD","amount":17}}`)
	frame("a", `{"sessionUpdate":"turn_end","stopReason":"cancelled"}`)
	if len(messages) != 12 || messages[8].Type != MessageThinking || !strings.Contains(messages[9].Content, "verify") || messages[10].Subagent.MessageID != "m" || messages[11].Content != " here" || acpUsagePresent(c.accumulatedUsage()) {
		t.Fatalf("child content or usage: %+v", messages)
	}

	frame("root", `{"sessionUpdate":"subagent_update","sessionId":"a","state":{"state":"idle","stopReason":"cancelled"}}`)
	frame("root", `{"sessionUpdate":"subagent_update","sessionId":"a","title":null}`)
	if messages[12].Subagent.Title != "Scout" || messages[13].Subagent.Title != "" || messages[13].Subagent.StopReason != "cancelled" || c.subagents.pending.Load() != 1 {
		t.Fatal("patch changed history or lost state")
	}
	frame("root", announce)
	if c.subagents.pending.Load() != 2 || messages[14].Subagent.StopReason != "" {
		t.Fatal("idle must allow new work")
	}
	frame("root", `{"sessionUpdate":"subagent_update","sessionId":"a","state":null}`)
	frame("a", `{"sessionUpdate":"subagent_update","sessionId":"b","state":{"state":"unknown"}}`)
	if c.subagents.pending.Load() != 2 || c.subagents.active.Load() != 0 {
		t.Fatal("unconfirmed work is neither running nor idle")
	}
	frame("root", `{"sessionUpdate":"subagent_update","sessionId":"a","state":{"state":"idle"}}`)
	frame("a", `{"sessionUpdate":"subagent_update","sessionId":"b","state":{"state":"idle","stopReason":"error","error":{"code":-32000,"message":"No access"}}}`)
	if c.subagents.pending.Load() != 0 || messages[len(messages)-1].Content != "No access" {
		t.Fatal("error did not settle child")
	}
}

func TestACPSubagentResumeAndPermissions(t *testing.T) {
	var replies strings.Builder
	var events []Message
	c := &hermesClient{
		subagents: &acpSubagents{root: "root"},
		cfg:       Config{Logger: slog.Default()},
		stdin:     &replies,
		pending:   map[int]*pendingRPC{1: {method: "session/resume", ch: make(chan rpcResult, 1)}},
		onMessage: func(m Message) { events = append(events, m) },
	}
	// Live child announcements may precede the resume response.
	c.handleLine(`{"method":"session/update","params":{"sessionId":"root","update":{"sessionUpdate":"subagent_update","sessionId":"child","state":{"state":"running"}}}}`)
	c.handleLine(`{"id":1,"result":{"sessionId":"root"}}`)
	for _, id := range []string{"other", "child"} {
		replies.Reset()
		c.handleLine(fmt.Sprintf(`{"method":"session/request_permission","id":2,"params":{"sessionId":%q,"toolCall":{"toolCallId":"t","title":"Write"},"options":[{"optionId":"once","kind":"allow_once"}]}}`, id))
		if (id == "other" && !strings.Contains(replies.String(), `"code":-32602`)) || (id == "child" && !strings.Contains(replies.String(), `"optionId":"once"`)) {
			t.Fatalf("permission response for %s: %s", id, replies.String())
		}
	}
	// Completion without a start stays in the child. A late start must
	// not create a second, permanently pending call.
	c.handleLine(`{"method":"session/update","params":{"sessionId":"child","update":{"sessionUpdate":"tool_call_update","toolCallId":"t","status":"completed","title":"Read","rawOutput":"done"}}}`)
	n := len(events)
	c.handleLine(`{"method":"session/update","params":{"sessionId":"child","update":{"sessionUpdate":"tool_call","toolCallId":"t","title":"Read","rawInput":{}}}}`)
	if n < 2 || len(events) != n || events[n-1].Type != MessageToolResult || events[n-1].Subagent == nil || events[n-1].Subagent.SessionID != "child" {
		t.Fatalf("mismatched events: %+v", events)
	}
}

func TestACPSubagentBoundedWait(t *testing.T) {
	for _, tc := range []string{"deadline", "disconnect", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			var s acpSubagents
			s.pending.Store(1)
			s.active.Store(1)
			done := make(chan struct{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			limit := time.Minute
			switch tc {
			case "deadline":
				limit = 20 * time.Millisecond
			case "disconnect":
				close(done)
			case "cancel":
				cancel()
			}
			start := time.Now()
			s.wait(ctx, nil, done, limit)
			if time.Since(start) > time.Second || s.pending.Load() != 1 {
				t.Fatal("wait hung or invented an outcome")
			}
		})
	}
}
