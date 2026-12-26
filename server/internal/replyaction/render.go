package replyaction

import (
	"encoding/json"
	"strings"
)

var statusDisplayNames = map[string]string{
	"backlog":     "Backlog",
	"todo":        "Todo",
	"in_progress": "In Progress",
	"in_review":   "In Review",
	"done":        "Done",
	"blocked":     "Blocked",
	"cancelled":   "Cancelled",
}

var priorityDisplayNames = map[string]string{
	"urgent": "Urgent",
	"high":   "High",
	"medium": "Medium",
	"low":    "Low",
	"none":   "No priority",
}

// RenderFallback appends a concise Markdown summary of actions to content so
// clients that do not render interactive reply action buttons (mobile, older
// builds, CLI) still show readable suggested actions. When actions is empty,
// content is returned unchanged.
func RenderFallback(content string, actions []Action) string {
	if len(actions) == 0 {
		return content
	}
	var lines []string
	for _, a := range actions {
		if line := renderActionLine(a); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return content
	}
	var b strings.Builder
	trimmed := strings.TrimRight(content, "\n")
	if trimmed != "" {
		b.WriteString(trimmed)
		b.WriteString("\n\n")
	}
	b.WriteString("**Suggested actions**")
	for _, line := range lines {
		b.WriteString("\n- ")
		b.WriteString(line)
	}
	return b.String()
}

func renderActionLine(a Action) string {
	switch a.Type {
	case TypeSetStatus:
		if a.Status == "" {
			return ""
		}
		if label, ok := statusDisplayNames[a.Status]; ok {
			return "Mark as " + label
		}
		return "Mark as " + a.Status
	case TypeMarkDuplicate:
		if a.DuplicateOfIdentifier != "" {
			return "Mark as duplicate of " + a.DuplicateOfIdentifier
		}
		return "Mark as duplicate"
	case TypeAssign:
		if a.AssigneeType == "" || a.AssigneeID == "" {
			return "Unassign"
		}
		return "Assign to " + a.AssigneeType
	case TypeSetPriority:
		if label, ok := priorityDisplayNames[strings.ToLower(a.Priority)]; ok {
			return "Set priority to " + label
		}
		if a.Priority == "" {
			return ""
		}
		return "Set priority to " + a.Priority
	case TypeResolveThread:
		return "Resolve thread"
	default:
		return ""
	}
}

// DuplicateIssueIDs returns the unique target issue IDs referenced by any
// mark_duplicate action in raw JSON. Malformed JSON yields nil.
func DuplicateIssueIDs(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var actions []Action
	if err := json.Unmarshal(raw, &actions); err != nil {
		return nil
	}
	seen := map[string]bool{}
	var ids []string
	for _, a := range actions {
		if a.Type != TypeMarkDuplicate || a.DuplicateOfIssueID == "" || seen[a.DuplicateOfIssueID] {
			continue
		}
		seen[a.DuplicateOfIssueID] = true
		ids = append(ids, a.DuplicateOfIssueID)
	}
	return ids
}

// FilterActions decodes raw JSON and drops any mark_duplicate action whose
// target issue ID does not satisfy keepIssue. Returns the remaining actions,
// their re-encoded JSON (nil when none remain), and whether any action was
// dropped.
func FilterActions(raw []byte, keepIssue func(issueID string) bool) ([]Action, []byte, bool) {
	if len(raw) == 0 {
		return nil, nil, false
	}
	var actions []Action
	if err := json.Unmarshal(raw, &actions); err != nil {
		return nil, nil, true
	}
	kept := make([]Action, 0, len(actions))
	changed := false
	for _, a := range actions {
		if a.Type == TypeMarkDuplicate && (keepIssue == nil || !keepIssue(a.DuplicateOfIssueID)) {
			changed = true
			continue
		}
		kept = append(kept, a)
	}
	if len(kept) == 0 {
		return nil, nil, changed || len(actions) > 0
	}
	if !changed {
		return kept, raw, false
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		return nil, nil, true
	}
	return kept, encoded, true
}
