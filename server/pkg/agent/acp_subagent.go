package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// ACP v1 https://agentclientprotocol.com/protocol/v1/subagents
// One connection per Execute. Only the stdout reader owns the tree and
// per-session tool parsers. The lifecycle goroutine observes the counters
// until it has joined that reader.
type acpSubagents struct {
	root     string
	children map[string]*acpChild
	pending  atomic.Int32
	active   atomic.Int32
}

type acpChild struct {
	info     protocol.TaskSubagent
	tools    hermesClient
	finished map[string]bool
}

func (s *acpSubagents) owns(id string) bool {
	return id != "" && (id == s.root || s.children[id] != nil)
}

func (c *hermesClient) updateChild(parent string, data json.RawMessage) {
	var patch struct {
		SessionID string          `json:"sessionId"`
		Title     json.RawMessage `json:"title"`
		State     json.RawMessage `json:"state"`
	}
	s := c.subagents
	if json.Unmarshal(data, &patch) != nil || patch.SessionID == "" || patch.SessionID == s.root || !s.owns(parent) {
		return
	}
	child := s.children[patch.SessionID]
	if child != nil && child.info.ParentSessionID != parent {
		return
	} // No reparenting or cycles.
	fresh := child == nil
	if fresh {
		if s.children == nil {
			s.children = make(map[string]*acpChild)
		}
		child = &acpChild{info: protocol.TaskSubagent{SessionID: patch.SessionID, ParentSessionID: parent}}
		s.children[patch.SessionID] = child
		s.pending.Add(1)
		child.tools.toolStartCarriesFinalInput = c.toolStartCarriesFinalInput
		child.tools.toolName = c.toolName
		child.tools.onMessage = func(msg Message) { child.emit(c, msg, "", "") }
	}
	before := child.info
	if patch.Title != nil {
		var title string
		if json.Unmarshal(patch.Title, &title) == nil {
			child.info.Title = title
		}
	}
	// Omission preserves the entire snapshot. Null clears it, and a new
	// snapshot replaces even a previous idle reason. Idle is reusable.
	var state struct {
		State      string `json:"state"`
		StopReason string `json:"stopReason"`
		Error      *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if patch.State != nil && json.Unmarshal(patch.State, &state) == nil {
		child.info.State = state.State
		child.info.StopReason = state.StopReason
	}
	if !fresh && before == child.info {
		return
	}
	if before.State == "idle" {
		s.pending.Add(1)
	}
	if child.info.State == "idle" {
		s.pending.Add(-1)
	}
	if acpWorking(before.State) {
		s.active.Add(-1)
	}
	if acpWorking(child.info.State) {
		s.active.Add(1)
	}
	msg := Message{Type: MessageSubagent}
	if state.State == "idle" && state.StopReason == "error" && state.Error != nil {
		msg.Content = state.Error.Message
	}
	child.emit(c, msg, "state", "")
}

func acpWorking(state string) bool { return state == "running" || state == "requires_action" }

func (child *acpChild) emit(c *hermesClient, msg Message, event, messageID string) {
	snapshot := child.info
	if event == "disconnected" {
		snapshot.State, snapshot.StopReason = "", ""
	}
	snapshot.Event = event
	snapshot.MessageID = messageID
	msg.Subagent = &snapshot
	c.onMessage(msg)
}

// Intercept before the parent's steering, usage, deliverable and stop-reason
// handlers. A live child must be announced first. Never infer ownership from
// a stray frame or a tool call reference.
func (c *hermesClient) routeChild(id, kind string, data json.RawMessage) bool {
	s := c.subagents
	if kind == "subagent_update" {
		c.updateChild(id, data)
		return true
	}
	if id == "" || id == s.root {
		return false
	} // Some older adapters omit sessionId.
	child := s.children[id]
	if child == nil {
		return true
	}
	switch kind {
	case "agent_message_chunk", "agent_thought_chunk":
		var chunk struct {
			MessageID string `json:"messageId"`
			Content   struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(data, &chunk) == nil && chunk.Content.Text != "" {
			typ := MessageText
			if kind == "agent_thought_chunk" {
				typ = MessageThinking
			}
			child.emit(c, Message{Type: typ, Content: chunk.Content.Text}, "", chunk.MessageID)
		}
	case "tool_call", "tool_call_update":
		var call struct {
			ID     string `json:"toolCallId"`
			Status string `json:"status"`
		}
		if json.Unmarshal(data, &call) != nil || call.ID == "" || child.finished[call.ID] {
			break
		}
		if kind == "tool_call" && child.tools.getPendingTool(call.ID) == nil {
			child.tools.handleToolCallStart(data)
		}
		if kind == "tool_call_update" || call.Status == "completed" || call.Status == "failed" {
			child.tools.handleToolCallUpdate(data)
		}
		if call.Status == "completed" || call.Status == "failed" {
			if child.finished == nil {
				child.finished = make(map[string]bool)
			}
			child.finished[call.ID] = true
		}
	case "plan":
		var plan struct {
			Entries []struct{ Status, Content string }
		}
		if json.Unmarshal(data, &plan) != nil {
			break
		}
		lines := make([]string, 0, len(plan.Entries))
		for _, entry := range plan.Entries {
			lines = append(lines, "- ["+strings.ReplaceAll(entry.Status, "_", " ")+"] "+entry.Content)
		}
		child.emit(c, Message{Type: MessageSubagent, Content: strings.Join(lines, "\n")}, "plan", "")
	case "session_message", "session_message_chunk":
		var m struct {
			MessageID string `json:"messageId"`
			Content   json.RawMessage
		}
		if json.Unmarshal(data, &m) != nil || m.MessageID == "" || m.Content == nil {
			break
		}
		type block struct{ Text string }
		var blocks []block
		if kind == "session_message_chunk" {
			blocks = make([]block, 1)
			if json.Unmarshal(m.Content, &blocks[0]) != nil {
				break
			}
		} else if json.Unmarshal(m.Content, &blocks) != nil {
			break
		}
		var body strings.Builder
		for _, b := range blocks {
			body.WriteString(b.Text)
		}
		child.emit(c, Message{Type: MessageSubagent, Content: body.String()}, kind, m.MessageID)
	}
	return true
}

// Preserve the ordinary quiet window for parents without outstanding work.
// An announcement alone is not confirmation of work. Give unconfirmed
// children a short grace period, and confirmed work a longer absolute bound
// that even continuous updates cannot extend.
func (s *acpSubagents) wait(ctx context.Context, activity, readerDone <-chan struct{}, limit time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var grace <-chan time.Time
	for {
		waitForHermesNotificationQuiescence(ctx, activity, readerDone)
		if s.pending.Load() == 0 || ctx.Err() != nil {
			return
		}
		if s.active.Load() != 0 {
			grace = nil
		} else if grace == nil {
			grace = time.After(hermesReaderDrainGrace)
		}
		select {
		case <-ctx.Done():
			return
		case <-readerDone:
			return
		case <-grace:
			return
		case <-activity:
		}
	}
}
