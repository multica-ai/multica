package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Realtime outbound size budgets for task:message frames.
//
// PostgreSQL stores the full untruncated task_message row before events.Bus
// publishes EventTaskMessage, and in-process subscribers (Telegram, WeCom)
// consume the original event before listeners.go runs projectOutbound.
// Truncating only in the WebSocket outbound projection layer bounds Redis
// Stream memory and fanout output buffers while keeping DB history and
// channel integrations lossless.
const (
	taskMessageContentMaxBytes = 12 * 1024
	taskMessageInputMaxBytes   = 4 * 1024
	taskMessageOutputMaxBytes  = 8 * 1024
	taskMessageFrameTargetMax  = 24 * 1024

	// Reserve headroom for the outer WS envelope:
	// {"type":"task:message","payload":...,"actor_id":"...","actor_type":"...","event_id":"..."}
	taskMessageEnvelopeHeadroom = 512
	taskMessageMetadataMaxBytes = 256
	taskMessageTruncatedSuffix  = "... [truncated]"
)

// hashOversizedIdentifier deterministically hashes an oversized opaque
// identifier (such as CallID) into a bounded ASCII token so distinct tool
// calls never collide under prefix truncation while tool_use/tool_result pairs
// with the same oversized CallID still correlate.
func hashOversizedIdentifier(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func guardOutboundTaskMessagePayload(payload any) any {
	switch p := payload.(type) {
	case protocol.TaskMessagePayload:
		return guardOutboundTaskMessage(p)
	case *protocol.TaskMessagePayload:
		if p == nil {
			return nil
		}
		guarded := guardOutboundTaskMessage(*p)
		return &guarded
	case map[string]any:
		return guardOutboundTaskMessageMap(p)
	default:
		return payload
	}
}

func guardOutboundTaskMessage(p protocol.TaskMessagePayload) protocol.TaskMessagePayload {
	payloadBudget := taskMessageFrameTargetMax - taskMessageEnvelopeHeadroom

	// Fast path for ordinary small frames: avoid extra marshaling when clearly
	// within every field budget and well below the frame ceiling (even under
	// worst-case 6x JSON escaping), including all metadata fields.
	metaBytes := len(p.CallID) + len(p.TaskID) + len(p.IssueID) + len(p.Type) + len(p.Tool) + len(p.CreatedAt)
	if len(p.Content) <= taskMessageContentMaxBytes &&
		len(p.Output) <= taskMessageOutputMaxBytes &&
		len(p.Input) == 0 &&
		(len(p.Content)+len(p.Output)+metaBytes)*6 <= payloadBudget-512 {
		return p
	}

	truncated := false
	outputTruncated := false

	if len(p.Content) > taskMessageContentMaxBytes {
		p.Content = truncateUTF8Bytes(p.Content, taskMessageContentMaxBytes)
		truncated = true
	}
	if len(p.Output) > taskMessageOutputMaxBytes {
		p.Output = truncateUTF8Bytes(p.Output, taskMessageOutputMaxBytes)
		truncated = true
		outputTruncated = true
	}
	if len(p.Input) > 0 {
		if guardedInput, changed := truncateJSONMap(p.Input, taskMessageInputMaxBytes); changed {
			p.Input = guardedInput
			truncated = true
		}
	}
	if outputTruncated && p.Type == "tool_result" {
		flag := true
		p.OutputTruncated = &flag
	}

	// Whole-frame check: JSON escaping (e.g. HTML chars, control chars, quotes)
	// or combined fields can still push the serialized payload past 24 KiB.
	if raw, err := json.Marshal(p); err == nil && len(raw) > payloadBudget {
		p, outputTruncated = tightenTaskMessageToBudget(p, payloadBudget, outputTruncated)
		truncated = true
		if outputTruncated && p.Type == "tool_result" {
			flag := true
			p.OutputTruncated = &flag
		}
	}

	if truncated {
		realtime.M.TaskMessageTruncatedTotal.Add(1)
	}
	return p
}

func tightenTaskMessageToBudget(p protocol.TaskMessagePayload, payloadBudget int, outputTruncated bool) (protocol.TaskMessagePayload, bool) {
	contentLimit := len(p.Content)
	outputLimit := len(p.Output)
	inputLimit := taskMessageInputMaxBytes
	if len(p.Input) == 0 {
		inputLimit = 0
	}

	for attempt := 0; attempt < 16; attempt++ {
		raw, err := json.Marshal(p)
		if err != nil || len(raw) <= payloadBudget {
			return p, outputTruncated
		}

		// Shrink the largest contributor first so readable text survives as
		// long as possible while guaranteeing monotonic convergence.
		switch {
		case outputLimit > 0 && outputLimit >= contentLimit && outputLimit >= inputLimit:
			outputLimit /= 2
			if outputLimit < 64 {
				outputLimit = 0
			}
			p.Output = truncateUTF8Bytes(p.Output, outputLimit)
			outputTruncated = true
		case contentLimit > 0 && contentLimit >= inputLimit:
			contentLimit /= 2
			if contentLimit < 64 {
				contentLimit = 0
			}
			p.Content = truncateUTF8Bytes(p.Content, contentLimit)
		case inputLimit > 0:
			inputLimit /= 2
			if inputLimit < 64 {
				inputLimit = 0
				p.Input = map[string]any{"_truncated": true}
			} else {
				p.Input, _ = truncateJSONMap(p.Input, inputLimit)
			}
		default:
			p.Output = ""
			p.Content = ""
			if len(p.Input) > 0 {
				p.Input = map[string]any{"_truncated": true}
			}
			p = boundTaskMessageMetadata(p)
			return p, outputTruncated
		}
	}
	if raw, err := json.Marshal(p); err == nil && len(raw) > payloadBudget {
		p = boundTaskMessageMetadata(p)
	}
	return p, outputTruncated
}

func boundTaskMessageMetadata(p protocol.TaskMessagePayload) protocol.TaskMessagePayload {
	if len(p.Tool) > taskMessageMetadataMaxBytes {
		p.Tool = truncateUTF8Bytes(p.Tool, taskMessageMetadataMaxBytes)
	}
	if len(p.CallID) > taskMessageMetadataMaxBytes {
		p.CallID = hashOversizedIdentifier(p.CallID)
	}
	if len(p.CreatedAt) > taskMessageMetadataMaxBytes {
		p.CreatedAt = truncateUTF8Bytes(p.CreatedAt, taskMessageMetadataMaxBytes)
	}
	if len(p.Type) > taskMessageMetadataMaxBytes {
		p.Type = truncateUTF8Bytes(p.Type, taskMessageMetadataMaxBytes)
	}
	return p
}

func guardOutboundTaskMessageMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	payloadBudget := taskMessageFrameTargetMax - taskMessageEnvelopeHeadroom
	contentStr, _ := m["content"].(string)
	outputStr, _ := m["output"].(string)
	inputMap, _ := m["input"].(map[string]any)

	needsCheck := err == nil && len(raw) > payloadBudget ||
		len(contentStr) > taskMessageContentMaxBytes ||
		len(outputStr) > taskMessageOutputMaxBytes ||
		len(inputMap) > 0
	if !needsCheck {
		return m
	}

	cloned := make(map[string]any, len(m))
	for k, v := range m {
		cloned[k] = v
	}

	truncated := false
	outputTruncated := false

	if len(contentStr) > taskMessageContentMaxBytes {
		cloned["content"] = truncateUTF8Bytes(contentStr, taskMessageContentMaxBytes)
		truncated = true
	}
	if len(outputStr) > taskMessageOutputMaxBytes {
		cloned["output"] = truncateUTF8Bytes(outputStr, taskMessageOutputMaxBytes)
		truncated = true
		outputTruncated = true
	}
	if len(inputMap) > 0 {
		if guardedInput, changed := truncateJSONMap(inputMap, taskMessageInputMaxBytes); changed {
			cloned["input"] = guardedInput
			truncated = true
		}
	}
	if outputTruncated {
		if msgType, _ := cloned["type"].(string); msgType == "tool_result" {
			cloned["output_truncated"] = true
		}
	}

	if out, err := json.Marshal(cloned); err == nil && len(out) > payloadBudget {
		for attempt := 0; attempt < 16 && len(out) > payloadBudget; attempt++ {
			if s, ok := cloned["output"].(string); ok && len(s) > 0 {
				next := len(s) / 2
				if next < 64 {
					next = 0
				}
				cloned["output"] = truncateUTF8Bytes(s, next)
				outputTruncated = true
			} else if s, ok := cloned["content"].(string); ok && len(s) > 0 {
				next := len(s) / 2
				if next < 64 {
					next = 0
				}
				cloned["content"] = truncateUTF8Bytes(s, next)
			} else if im, ok := cloned["input"].(map[string]any); ok && len(im) > 0 && !isMinimalTruncatedMap(im) {
				cloned["input"] = map[string]any{"_truncated": true}
			} else {
				if !boundTaskMessageMapMetadata(cloned) {
					break
				}
			}
			truncated = true
			if outputTruncated {
				if msgType, _ := cloned["type"].(string); msgType == "tool_result" {
					cloned["output_truncated"] = true
				}
			}
			out, err = json.Marshal(cloned)
			if err != nil {
				break
			}
		}
	}

	if !truncated {
		return m
	}
	realtime.M.TaskMessageTruncatedTotal.Add(1)
	return cloned
}

func isMinimalTruncatedMap(m map[string]any) bool {
	if len(m) != 1 {
		return false
	}
	v, ok := m["_truncated"].(bool)
	return ok && v
}

func boundTaskMessageMapMetadata(m map[string]any) bool {
	changed := false
	if s, ok := m["tool"].(string); ok && len(s) > taskMessageMetadataMaxBytes {
		m["tool"] = truncateUTF8Bytes(s, taskMessageMetadataMaxBytes)
		changed = true
	}
	if s, ok := m["call_id"].(string); ok && len(s) > taskMessageMetadataMaxBytes {
		m["call_id"] = hashOversizedIdentifier(s)
		changed = true
	}
	for k, v := range m {
		switch k {
		case "task_id", "issue_id", "seq", "type", "tool", "call_id", "content", "output", "input", "output_truncated", "details_hidden":
			continue
		}
		if s, ok := v.(string); ok && len(s) > taskMessageMetadataMaxBytes {
			m[k] = truncateUTF8Bytes(s, taskMessageMetadataMaxBytes)
			changed = true
		}
	}
	return changed
}

// truncateJSONMap returns a non-mutating copy of input bounded to maxBytes
// when marshaled as JSON. It first clones and truncates long nested strings; if
// the resulting JSON object still exceeds maxBytes, it folds into a valid JSON
// object {"_truncated": true, "_preview": "..."} within maxBytes.
func truncateJSONMap(input map[string]any, maxBytes int) (map[string]any, bool) {
	if len(input) == 0 {
		return input, false
	}
	raw, err := json.Marshal(input)
	if err == nil && len(raw) <= maxBytes {
		return input, false
	}

	// Pass 1: deep-clone and cap long string leaves proportionally.
	strCap := maxBytes / 2
	if strCap > 1024 {
		strCap = 1024
	}
	if strCap < 64 {
		strCap = 64
	}
	cloned := cloneMapTruncatingStrings(input, strCap)
	if clonedRaw, err := json.Marshal(cloned); err == nil && len(clonedRaw) <= maxBytes {
		return cloned, true
	}

	// Pass 2: fold into a compact valid JSON object with a UTF-8 safe preview.
	previewSource := string(raw)
	if previewSource == "" {
		previewSource = "{}"
	}
	previewLimit := maxBytes - 96
	if previewLimit <= 0 {
		return map[string]any{"_truncated": true}, true
	}
	for previewLimit > 0 {
		folded := map[string]any{
			"_truncated": true,
			"_preview":   truncateUTF8Bytes(previewSource, previewLimit),
		}
		if foldedRaw, err := json.Marshal(folded); err == nil && len(foldedRaw) <= maxBytes {
			return folded, true
		}
		previewLimit /= 2
		if previewLimit < 16 {
			break
		}
	}
	return map[string]any{"_truncated": true}, true
}

func cloneMapTruncatingStrings(m map[string]any, maxStrBytes int) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneValueTruncatingStrings(v, maxStrBytes)
	}
	return out
}

func cloneValueTruncatingStrings(v any, maxStrBytes int) any {
	switch tv := v.(type) {
	case string:
		if len(tv) > maxStrBytes {
			return truncateUTF8Bytes(tv, maxStrBytes)
		}
		return tv
	case map[string]any:
		return cloneMapTruncatingStrings(tv, maxStrBytes)
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = cloneValueTruncatingStrings(item, maxStrBytes)
		}
		return out
	default:
		return v
	}
}

// truncateUTF8Bytes truncates s to at most maxBytes bytes without splitting a
// multi-byte UTF-8 rune.
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= len(taskMessageTruncatedSuffix) {
		return cutUTF8Prefix(s, maxBytes)
	}
	prefix := cutUTF8Prefix(s, maxBytes-len(taskMessageTruncatedSuffix))
	return prefix + taskMessageTruncatedSuffix
}

func cutUTF8Prefix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	// If cut ended in the middle of an incomplete sequence (for example on
	// non-UTF-8 bytes), back up one rune if the trailing rune is invalid.
	for cut > 0 {
		r, size := utf8.DecodeLastRuneInString(s[:cut])
		if r == utf8.RuneError && size == 1 && !utf8.ValidString(s[cut-1:cut]) {
			cut--
			continue
		}
		break
	}
	return s[:cut]
}
