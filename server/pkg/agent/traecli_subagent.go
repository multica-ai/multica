package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/pkg/awakeclock"
)

// traecliSubagentMaxWait bounds the wait for background subagents when the
// task itself has no timeout. A configured task timeout remains the only bound.
var traecliSubagentMaxWait = 30 * time.Minute

// traecliSubagents tracks the background subagents a turn spawned through
// traecli's Agent tool.
//
// traecli runs each subagent on its own thread and keeps a background one
// running after the turn that spawned it has answered. Its progress is
// forwarded on the prompting session as ordinary session/update tool calls,
// addressed as `subagent:<child thread id>:<exec|lifecycle>:<call id>`. The
// `lifecycle` call is the terminal one: its raw output carries
// `{"type":"subagent_completion","status":...}`.
//
// Shapes below were captured from traecli v0.221.0.
type traecliSubagents struct {
	mu      sync.Mutex
	byID    map[string]*traecliSubagent
	last    atomic.Int64
	changed chan struct{}
	// emit publishes a subagent's completion to the run's message stream.
	emit func(Message)
}

type traecliSubagent struct {
	done bool
}

func newTraecliSubagents() *traecliSubagents {
	return &traecliSubagents{
		byID:    make(map[string]*traecliSubagent),
		changed: make(chan struct{}, 1),
	}
}

// observe records subagent state from one session/update's params.
func (s *traecliSubagents) observe(params json.RawMessage) {
	var p struct {
		Update struct {
			SessionUpdate string          `json:"sessionUpdate"`
			ToolCallID    string          `json:"toolCallId"`
			Status        string          `json:"status"`
			RawInput      json.RawMessage `json:"rawInput"`
			RawOutput     json.RawMessage `json:"rawOutput"`
			Meta          struct {
				Traex struct {
					ChildThreadID string `json:"childThreadId"`
				} `json:"traex"`
			} `json:"_meta"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	switch normalizeACPUpdateType(p.Update.SessionUpdate) {
	case "tool_call", "tool_call_update":
	default:
		return
	}
	// A spawn call's input names the threads it started.
	var input struct {
		RunInBackground   bool     `json:"runInBackground"`
		ReceiverThreadIDs []string `json:"receiverThreadIds"`
	}
	_ = json.Unmarshal(p.Update.RawInput, &input)

	child, class, isSubagentCall := traecliSubagentCallID(p.Update.ToolCallID)
	terminalLifecycle := isSubagentCall && class == "lifecycle" &&
		(p.Update.Status == "completed" || p.Update.Status == "failed")

	s.mu.Lock()
	defer s.mu.Unlock()
	if !input.RunInBackground && !isSubagentCall {
		return
	}
	s.last.Store(int64(awakeclock.Now()))
	if input.RunInBackground {
		for _, id := range input.ReceiverThreadIDs {
			if s.byID[id] == nil {
				s.byID[id] = &traecliSubagent{}
			}
		}
	}
	if id := p.Update.Meta.Traex.ChildThreadID; input.RunInBackground && id != "" && s.byID[id] == nil {
		s.byID[id] = &traecliSubagent{}
	}
	// traecli sends the lifecycle call as one completed tool_call, which the
	// shared ACP tool tracking never emits: it waits for a following update
	// that does not come. Publish the completion here instead.
	if terminalLifecycle {
		if agent := s.byID[child]; agent != nil && !agent.done {
			agent.done = true
			if s.emit != nil {
				completion := Message{Type: MessageToolResult, Tool: "Agent", CallID: p.Update.ToolCallID,
					Output: acpRawText(p.Update.RawOutput), Status: p.Update.Status}
				s.emit(Message{Type: MessageToolUse, Tool: completion.Tool, CallID: completion.CallID})
				s.emit(completion)
			}
		}
	}
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// traecliSubagentCallID splits a forwarded subagent tool call id. It reports
// false for the agent's own calls.
func traecliSubagentCallID(toolCallID string) (child, class string, ok bool) {
	rest, ok := strings.CutPrefix(toolCallID, "subagent:")
	if !ok {
		return "", "", false
	}
	child, rest, ok = strings.Cut(rest, ":")
	if !ok || child == "" {
		return "", "", false
	}
	class, _, ok = strings.Cut(rest, ":")
	if !ok || class == "" {
		return "", "", false
	}
	return child, class, true
}

// unfinished reports how many background subagents have not reported a
// terminal lifecycle call yet.
func (s *traecliSubagents) unfinished() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, agent := range s.byID {
		if !agent.done {
			n++
		}
	}
	return n
}

// Activity reports the unfinished background subagents as tools in flight,
// so the daemon's idle watchdog budgets their silence like a tool call's.
func (s *traecliSubagents) Activity() (int32, time.Duration) {
	return int32(s.unfinished()), time.Duration(s.last.Load())
}

// wait blocks until every background subagent reported a terminal lifecycle
// call, the runtime exited, ctx is done, or limit elapsed (limit <= 0: no
// limit). It returns the number still unfinished.
func (s *traecliSubagents) wait(ctx context.Context, readerDone <-chan struct{}, limit time.Duration) int {
	var limitC <-chan time.Time
	if limit > 0 {
		timer := time.NewTimer(limit)
		defer timer.Stop()
		limitC = timer.C
	}
	for {
		if s.unfinished() == 0 {
			return 0
		}
		select {
		case <-s.changed:
		case <-readerDone:
			return s.unfinished()
		case <-limitC:
			return s.unfinished()
		case <-ctx.Done():
			return s.unfinished()
		}
	}
}
