package publicmcp

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

var errResultTooLarge = errors.New("result_too_large")

const maxPreviewRows = 256

// Reduce the source data, never the serialized JSON. Keep the original result
// for audit metadata and for callers that also render it as a resource.
//
// A write has already happened when this runs, so a write result never fails
// here: if no preview fits, it falls back to a receipt with only the IDs and
// revisions of the returned objects (see writeReceipt).
func encodeToolResult(name string, payload any, write bool) (string, bool, error) {
	fields, ok := payload.(map[string]any)
	text, err := encodeWithinBudget(payload)
	if err != errResultTooLarge {
		// A tool such as list_members may already have limited its response.
		return text, fields["truncated"] == true, err
	}
	if !ok {
		if write {
			return encodeWriteReceipt(name, nil)
		}
		return "", false, errResultTooLarge
	}

	// Progressively lower both caps. Each attempt starts from the original
	// data so a long field cannot accumulate truncation markers.
	for rows := maxPreviewRows; rows > 0; rows /= 2 {
		short := maps.Clone(fields)
		var changed []string
		for key, value := range fields {
			if v, clipped := compactResultField(key, value, rows); clipped {
				short[key] = v
				changed = append(changed, key)
			}
		}
		if len(changed) == 0 {
			continue
		}
		slices.Sort(changed)
		short["truncated"] = true
		short["truncated_fields"] = changed
		short["continuation"] = resultContinuation(name, short)
		text, err = encodeWithinBudget(short)
		if err != errResultTooLarge {
			return text, true, err
		}
	}
	if write {
		return encodeWriteReceipt(name, fields)
	}
	return "", false, errResultTooLarge
}

// receiptFields are the parts of a written object a client needs to refer to
// it again or to make the next conditional edit. Free-form values such as the
// URL or the workspace slug are left out because their length is unbounded.
var receiptFields = []string{"id", "identifier", "issue_id", "parent_id", "revision", "issue_revision", "description_revision"}

func encodeWriteReceipt(name string, fields map[string]any) (string, bool, error) {
	receipt := map[string]any{}
	var changed []string
	for key, value := range fields {
		changed = append(changed, key)
		if row, ok := value.(map[string]any); ok {
			if ids := pickFields(row, receiptFields...); len(ids) > 0 {
				receipt[key] = ids
			}
		}
	}
	slices.Sort(changed)
	receipt["truncated"] = true
	receipt["truncated_fields"] = changed
	receipt["continuation"] = resultContinuation(name, receipt)
	if text, err := encodeWithinBudget(receipt); err != errResultTooLarge {
		return text, true, err
	}
	// Only reachable with absurdly long IDs. Still report the write as done.
	text, err := encodeWithinBudget(map[string]any{
		"truncated":    true,
		"continuation": resultContinuation(name, nil),
	})
	return text, true, err
}

func encodeWithinBudget(v any) (string, error) {
	// Encoder buffers the whole value before writing. Reject obviously
	// oversized inputs before it allocates a second copy of a large thread.
	if remainingResultBytes(v, maxToolResultBytes) < 0 {
		return "", errResultTooLarge
	}
	data, err := marshalToolJSON(v)
	if err != nil {
		return "", fmt.Errorf("failed to encode tool result: %w", err)
	}
	if len(data) > maxToolResultBytes {
		return "", errResultTooLarge
	}
	return string(data), nil
}

// Count a lower bound for the JSON shapes returned by the tools. Escaping,
// numbers and any other types are accounted for by the final encoder.
func remainingResultBytes(v any, left int) int {
	switch v := v.(type) {
	case string:
		return left - len(v) - 2
	case map[string]any:
		for key, value := range v {
			left = remainingResultBytes(value, left-len(key)-3)
			if left < 0 {
				break
			}
		}
	case []map[string]any:
		for _, row := range v {
			left = remainingResultBytes(row, left-1)
			if left < 0 {
				break
			}
		}
	case []any:
		for _, item := range v {
			left = remainingResultBytes(item, left-1)
			if left < 0 {
				break
			}
		}
	case []workspaceSummary:
		for _, ws := range v {
			left -= 1 + len(ws.ID) + len(ws.Name) + len(ws.Slug) + len(ws.IssuePrefix)
			if left < 0 {
				break
			}
		}
	}
	return left
}

func compactResultField(key string, value any, rows int) (any, bool) {
	switch v := value.(type) {
	case map[string]any:
		return compactRecord(v, rows)
	case []map[string]any:
		n := min(rows, len(v))
		out := make([]map[string]any, n)
		changed := n < len(v)
		for i := range n {
			j := i
			// A thread is the root followed by a chronological tail. Retain
			// the root and the most recent replies in their original order.
			if key == "comments" && i > 0 {
				j += len(v) - n
			}
			row, clipped := compactRecord(v[j], rows)
			out[i] = row
			changed = changed || clipped
		}
		return out, changed
	case []any:
		return v[:min(len(v), rows)], len(v) > rows
	case []workspaceSummary:
		return v[:min(len(v), rows)], len(v) > rows
	}
	return value, false
}

func compactRecord(row map[string]any, rows int) (map[string]any, bool) {
	// If even a small preview is too large (e.g. many attachments), keep
	// the identity and revisions of the object, especially after a write.
	if rows == 1 && stringVal(row["id"]) != "" {
		return pickFields(row, "id", "identifier", "issue_id", "parent_id", "revision", "issue_revision", "description_revision", "status", "url"), true
	}
	limit := maxToolResultBytes / 2 * rows / maxPreviewRows
	var out map[string]any
	for _, key := range []string{"description", "content", "resolution_content", "excerpt", "matched_snippet"} {
		if s := stringVal(row[key]); len(s) > limit {
			if out == nil {
				out = maps.Clone(row)
			}
			out[key] = truncateUTF8(s, limit)
			if key == "content" || key == "resolution_content" {
				out[key+"_truncated"] = true
			}
		}
	}
	if out != nil {
		return out, true
	}
	return row, false
}

func resultContinuation(name string, result map[string]any) string {
	switch name {
	case toolGetIssue:
		if threads, _ := result["comment_threads"].([]map[string]any); len(threads) > 0 {
			return "Use get_issue with a comment_threads ID as thread_id to expand a thread. Open the issue in Multica for the full discussion."
		}
		if _, ok := result["thread_id"]; ok {
			return "Open the issue in Multica to read the full thread. Use get_issue with include_comments=false to read only the issue."
		}
		return "Open the issue in Multica using its identifier to read the full text."
	case toolListIssues:
		items, _ := result["issues"].([]map[string]any)
		next := intVal(result["offset"]) + len(items)
		if len(items) > 0 && next <= 10000 && next < intVal(result["total"]) {
			return fmt.Sprintf("Call list_issues with the same filters and offset=%d.", next)
		}
		return "Narrow the list_issues filters or open the issue list in Multica."
	case toolSearch:
		return "Narrow the search query or types, or open a matching item in Multica."
	case toolGetDoc, toolCreateDoc, toolEditDoc:
		return "Open the document in Multica using its URL or ID to read the full text."
	case toolAddComment, toolCreateIssue, toolUpdateIssue:
		return "The write succeeded. Open the issue in Multica to see the full result."
	case toolGetProjectContext:
		return "Open the project in Multica for the full context or use list_issues with project_id."
	default:
		return "Open the corresponding list in Multica to see the remaining items."
	}
}
