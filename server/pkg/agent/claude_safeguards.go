package agent

// Recognise a main-thread response the model's safety
// classifier stopped mid-stream, so the run can carry a warning even though it
// completes normally.
//
// Claude Code (verified on 2.1.335) handles such a stop inside the turn: the
// streamed response ends with stop_reason=refusal, the tool calls in it that
// had not finished get an error tool_result (`refusal_retry: true`, with
// tool_result_meta[].non_execution_kind "cancelled" when the call never ran or
// "interrupted" when it was already running), a synthetic user note
// (`refusal_retry: true`, `refused_message_id`) tells the model not to repeat
// itself, and the model continues once. The turn's result frame then reports
// stop_reason=end_turn and is_error=false, so claudeRefusalFailure, which
// reads the result frame, never sees it.
//
// Stops are tracked per response (API message id):
//   - a message_delta with stop_reason=refusal marks its response refused and
//     records that response's category;
//   - a model_refusal_fallback system event marks the response in flight
//     (between its message_start and message_stop) as answered by the
//     fallback model; one arriving outside a response marks nothing (fixtured in
//     testdata/claude-code-2.1.280-refusal-fallback-answered.jsonl), which
//     loses no work;
//   - refusal_retry frames are Claude Code's own evidence that a response was
//     withheld and its unfinished tool calls dropped.
//
// A response counts as stopped when it was refused and not answered by the
// fallback, or when refusal_retry evidence names it. Dropped or interrupted
// tool calls always produce a warning, whatever fallback events surround them.
// Subagent frames (parent_tool_use_id set) are not passed in: a subagent's
// refusal reaches the main thread as an ordinary tool result.
//
// Every optional field is read leniently from raw JSON; an unexpected shape is
// ignored rather than failing the frame.

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

const claudeSubtypeModelRefusalFallback = "model_refusal_fallback"

// claudeSafeguardsTracker accumulates one turn's classifier stops. Guarded by
// claudeTurn.mu.
type claudeSafeguardsTracker struct {
	// current is the API message id of the response being streamed.
	current string
	// order lists response ids in the order they were first refused or named
	// by refusal_retry evidence, so the reported category is deterministic.
	order            []string
	refused          map[string]string // id -> category ("" when none reported)
	fallback         map[string]bool   // ids answered by the fallback model
	retried          map[string]bool   // ids named by refusal_retry evidence
	anonymous        int               // refusals without an identifiable response
	toolsNotRun      int
	toolsInterrupted int
}

// reset forgets what an earlier command reported; see claudeTurn's
// command_lifecycle handling.
func (s *claudeSafeguardsTracker) reset() { *s = claudeSafeguardsTracker{} }

func (s *claudeSafeguardsTracker) note(id string) {
	for _, seen := range s.order {
		if seen == id {
			return
		}
	}
	s.order = append(s.order, id)
}

// observeStreamEvent reads a main-thread stream_event envelope. envelopeID is
// the envelope's api_message_id, when the CLI sets one.
func (s *claudeSafeguardsTracker) observeStreamEvent(envelopeID, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	if !bytes.Contains(raw, []byte(`"message_start"`)) &&
		!bytes.Contains(raw, []byte(`"message_delta"`)) &&
		!bytes.Contains(raw, []byte(`"message_stop"`)) {
		return
	}
	var env struct {
		Type    string `json:"type"`
		Message struct {
			ID json.RawMessage `json:"id"`
		} `json:"message"`
		Delta struct {
			StopReason  json.RawMessage `json:"stop_reason"`
			StopDetails json.RawMessage `json:"stop_details"`
		} `json:"delta"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return
	}
	id := lenientJSONString(envelopeID)
	switch env.Type {
	case "message_start":
		if id == "" {
			id = lenientJSONString(env.Message.ID)
		}
		s.current = id
	case "message_stop":
		// The response is over: a later fallback event cannot belong to it.
		if id == "" || id == s.current {
			s.current = ""
		}
	case "message_delta":
		if strings.TrimSpace(lenientJSONString(env.Delta.StopReason)) != "refusal" {
			return
		}
		if id == "" {
			id = s.current
		}
		var details struct {
			Category json.RawMessage `json:"category"`
		}
		_ = json.Unmarshal(env.Delta.StopDetails, &details)
		category := strings.TrimSpace(lenientJSONString(details.Category))
		if !protocol.IsRunWarningIdentifier(category) {
			category = ""
		}
		if id == "" {
			s.anonymous++
			return
		}
		if s.refused == nil {
			s.refused = map[string]string{}
		}
		if prev, ok := s.refused[id]; !ok || prev == "" {
			s.refused[id] = category
		}
		s.note(id)
	}
}

// observeSystem reads a main-thread system frame.
func (s *claudeSafeguardsTracker) observeSystem(subtype string) {
	if subtype != claudeSubtypeModelRefusalFallback || s.current == "" {
		return
	}
	if s.fallback == nil {
		s.fallback = map[string]bool{}
	}
	s.fallback[s.current] = true
}

// observeUser reads a main-thread user frame.
func (s *claudeSafeguardsTracker) observeUser(msg claudeSDKMessage) {
	var retry bool
	if json.Unmarshal(msg.RefusalRetry, &retry) != nil || !retry {
		return
	}
	if id := lenientJSONString(msg.RefusedMessageID); id != "" {
		if s.retried == nil {
			s.retried = map[string]bool{}
		}
		s.retried[id] = true
		s.note(id)
	}
	var metas []json.RawMessage
	if json.Unmarshal(msg.ToolResultMeta, &metas) != nil {
		return
	}
	for _, raw := range metas {
		var meta struct {
			NonExecutionKind json.RawMessage `json:"non_execution_kind"`
		}
		if json.Unmarshal(raw, &meta) != nil {
			continue
		}
		switch lenientJSONString(meta.NonExecutionKind) {
		case "cancelled":
			s.toolsNotRun++
		case "interrupted":
			s.toolsInterrupted++
		}
	}
}

// warnings returns the turn's run warnings, or nil when nothing was stopped.
func (s *claudeSafeguardsTracker) warnings() []protocol.TaskRunWarning {
	stops := s.anonymous
	category := ""
	for _, id := range s.order {
		_, refused := s.refused[id]
		if !s.retried[id] && !(refused && !s.fallback[id]) {
			continue
		}
		stops++
		if category == "" {
			category = s.refused[id]
		}
	}
	if s.toolsNotRun+s.toolsInterrupted > 0 && stops == 0 {
		// Dropped tool calls are proof of a stop even when no response could
		// be identified for it, or its response was later marked answered.
		stops = 1
		for _, id := range s.order {
			if category = s.refused[id]; category != "" {
				break
			}
		}
	}
	if stops == 0 {
		return nil
	}
	return []protocol.TaskRunWarning{{
		Code:                 protocol.RunWarningSafeguardsInterrupted,
		Category:             category,
		Stops:                stops,
		ToolCallsNotRun:      s.toolsNotRun,
		ToolCallsInterrupted: s.toolsInterrupted,
	}}
}

func lenientJSONString(raw json.RawMessage) string {
	var v string
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	return v
}
