// Package replyaction defines the built-in platform actions an agent can
// attach to an issue comment (MUL-11939).
//
// Unlike agent questions (which pause for a human answer and start the agent's
// next run), reply actions execute deterministic Multica issue mutations with
// a single click without starting another agent run. Labels and icons are
// rendered by the client from live workspace metadata — actions carry only
// structured targets, never agent-authored button text.
//
// Both the server and the CLI share this package so malformed action payloads
// fail early with identical validation rules.
package replyaction

import (
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// Supported built-in action types.
const (
	TypeSetStatus     = "set_status"
	TypeMarkDuplicate = "mark_duplicate"
	TypeAssign        = "assign"
	TypeSetPriority   = "set_priority"
	TypeResolveThread = "resolve_thread"
)

// MaxActions bounds how many built-in action buttons one reply can attach,
// keeping the bar scannable and single-row on typical viewports.
const MaxActions = 3

var validPriorities = map[string]bool{
	"urgent": true,
	"high":   true,
	"medium": true,
	"low":    true,
	"none":   true,
}

var validAssigneeTypes = map[string]bool{
	"member": true,
	"agent":  true,
	"squad":  true,
}

// Action is one built-in platform action attached to an agent reply.
type Action struct {
	Type string `json:"type"`

	// TypeSetStatus: workspace status key (built-in or custom).
	Status string `json:"status,omitempty"`

	// TypeMarkDuplicate: target issue UUID, plus server-hydrated identifier
	// snapshot (e.g. "MUL-842") so the client renders a readable button label
	// without an extra round-trip.
	DuplicateOfIssueID    string `json:"duplicate_of_issue_id,omitempty"`
	DuplicateOfIdentifier string `json:"duplicate_of_identifier,omitempty"`

	// TypeAssign: target actor (member, agent, or squad) and its UUID.
	// Leaving both empty represents unassigning the issue.
	AssigneeType string `json:"assignee_type,omitempty"`
	AssigneeID   string `json:"assignee_id,omitempty"`

	// TypeSetPriority: one of urgent, high, medium, low, none.
	Priority string `json:"priority,omitempty"`
}

// Normalize validates and normalizes a reply's built-in actions. It enforces
// the strict allowlist, bounds the list to 1..MaxActions, rejects stray fields
// from other action types, and rejects duplicate identical actions.
func Normalize(actions []Action) ([]Action, error) {
	if len(actions) == 0 {
		return nil, errors.New("reply_actions: at least one action is required")
	}
	if len(actions) > MaxActions {
		return nil, fmt.Errorf("reply_actions: at most %d actions per reply", MaxActions)
	}

	out := make([]Action, 0, len(actions))
	seen := make(map[string]bool, len(actions))

	for i, raw := range actions {
		at := fmt.Sprintf("reply_actions[%d]", i)
		a := Action{
			Type:                  strings.TrimSpace(raw.Type),
			Status:                strings.TrimSpace(raw.Status),
			DuplicateOfIssueID:    strings.TrimSpace(raw.DuplicateOfIssueID),
			DuplicateOfIdentifier: strings.TrimSpace(raw.DuplicateOfIdentifier),
			AssigneeType:          strings.TrimSpace(raw.AssigneeType),
			AssigneeID:            strings.TrimSpace(raw.AssigneeID),
			Priority:              strings.TrimSpace(raw.Priority),
		}

		var dedupeKey string
		switch a.Type {
		case TypeSetStatus:
			if a.Status == "" {
				return nil, fmt.Errorf("%s.status is required for %s", at, TypeSetStatus)
			}
			if a.DuplicateOfIssueID != "" || a.DuplicateOfIdentifier != "" || a.AssigneeType != "" || a.AssigneeID != "" || a.Priority != "" {
				return nil, fmt.Errorf("%s: unexpected fields for %s", at, TypeSetStatus)
			}
			dedupeKey = a.Type + ":" + a.Status

		case TypeMarkDuplicate:
			if a.DuplicateOfIssueID == "" {
				return nil, fmt.Errorf("%s.duplicate_of_issue_id is required for %s", at, TypeMarkDuplicate)
			}
			if _, err := uuid.Parse(a.DuplicateOfIssueID); err != nil {
				return nil, fmt.Errorf("%s.duplicate_of_issue_id must be a valid UUID", at)
			}
			if a.Status != "" || a.AssigneeType != "" || a.AssigneeID != "" || a.Priority != "" {
				return nil, fmt.Errorf("%s: unexpected fields for %s", at, TypeMarkDuplicate)
			}
			// DuplicateOfIdentifier is server-hydrated; drop any client value.
			a.DuplicateOfIdentifier = ""
			dedupeKey = a.Type + ":" + strings.ToLower(a.DuplicateOfIssueID)

		case TypeAssign:
			if a.Status != "" || a.DuplicateOfIssueID != "" || a.DuplicateOfIdentifier != "" || a.Priority != "" {
				return nil, fmt.Errorf("%s: unexpected fields for %s", at, TypeAssign)
			}
			hasType := a.AssigneeType != ""
			hasID := a.AssigneeID != ""
			if hasType != hasID {
				return nil, fmt.Errorf("%s: assignee_type and assignee_id must both be set or both empty", at)
			}
			if hasType {
				if !validAssigneeTypes[a.AssigneeType] {
					return nil, fmt.Errorf("%s.assignee_type: must be member, agent, or squad", at)
				}
				if _, err := uuid.Parse(a.AssigneeID); err != nil {
					return nil, fmt.Errorf("%s.assignee_id must be a valid UUID", at)
				}
			}
			dedupeKey = a.Type + ":" + a.AssigneeType + ":" + strings.ToLower(a.AssigneeID)

		case TypeSetPriority:
			a.Priority = strings.ToLower(a.Priority)
			if !validPriorities[a.Priority] {
				return nil, fmt.Errorf("%s.priority: must be one of urgent, high, medium, low, none", at)
			}
			if a.Status != "" || a.DuplicateOfIssueID != "" || a.DuplicateOfIdentifier != "" || a.AssigneeType != "" || a.AssigneeID != "" {
				return nil, fmt.Errorf("%s: unexpected fields for %s", at, TypeSetPriority)
			}
			dedupeKey = a.Type + ":" + a.Priority

		case TypeResolveThread:
			if a.Status != "" || a.DuplicateOfIssueID != "" || a.DuplicateOfIdentifier != "" || a.AssigneeType != "" || a.AssigneeID != "" || a.Priority != "" {
				return nil, fmt.Errorf("%s: unexpected fields for %s", at, TypeResolveThread)
			}
			dedupeKey = a.Type

		default:
			return nil, fmt.Errorf("%s.type: unsupported action %q (allowed: %s, %s, %s, %s, %s)",
				at, a.Type, TypeSetStatus, TypeMarkDuplicate, TypeAssign, TypeSetPriority, TypeResolveThread)
		}

		if seen[dedupeKey] {
			return nil, fmt.Errorf("%s: duplicate action %s", at, a.Type)
		}
		seen[dedupeKey] = true
		out = append(out, a)
	}

	return out, nil
}
