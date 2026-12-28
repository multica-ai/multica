package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/replyaction"
)

// parseAndResolveReplyActions parses repeatable `--action <spec>` flags on
// `multica issue comment add`, resolves human-friendly references (issue
// identifiers and assignee names) through the API, and validates the resulting
// slice with the same rules the server enforces.
func parseAndResolveReplyActions(ctx context.Context, client *cli.APIClient, specs []string) ([]replyaction.Action, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	if len(specs) > replyaction.MaxActions {
		return nil, fmt.Errorf("--action: at most %d actions per comment", replyaction.MaxActions)
	}

	actions := make([]replyaction.Action, 0, len(specs))
	for _, raw := range specs {
		spec := strings.TrimSpace(raw)
		if spec == "" {
			return nil, fmt.Errorf("--action value cannot be empty")
		}
		if strings.EqualFold(spec, "resolve") || strings.EqualFold(spec, "resolve_thread") {
			actions = append(actions, replyaction.Action{Type: replyaction.TypeResolveThread})
			continue
		}

		kind, val, ok := strings.Cut(spec, "=")
		if !ok {
			return nil, fmt.Errorf("invalid --action %q: expected status=<key>, duplicate=<issue-id>, assign=<name|id|none>, priority=<level>, or resolve", raw)
		}
		kind = strings.ToLower(strings.TrimSpace(kind))
		val = strings.TrimSpace(val)
		if val == "" {
			return nil, fmt.Errorf("invalid --action %q: value after '=' is required", raw)
		}

		switch kind {
		case "status", "set_status":
			actions = append(actions, replyaction.Action{
				Type:   replyaction.TypeSetStatus,
				Status: val,
			})

		case "duplicate", "mark_duplicate":
			ref, err := resolveIssueRef(ctx, client, val)
			if err != nil {
				return nil, fmt.Errorf("--action %q: resolve duplicate issue: %w", raw, err)
			}
			actions = append(actions, replyaction.Action{
				Type:               replyaction.TypeMarkDuplicate,
				DuplicateOfIssueID: ref.ID,
			})

		case "assign":
			if strings.EqualFold(val, "none") || strings.EqualFold(val, "unassign") {
				actions = append(actions, replyaction.Action{Type: replyaction.TypeAssign})
				continue
			}
			var aType, aID string
			var err error
			if _, parseErr := uuid.Parse(val); parseErr == nil {
				aType, aID, err = resolveAssigneeByID(ctx, client, val, issueAssigneeKinds)
			} else {
				aType, aID, err = resolveAssignee(ctx, client, val, issueAssigneeKinds)
			}
			if err != nil {
				return nil, fmt.Errorf("--action %q: resolve assignee: %w", raw, err)
			}
			actions = append(actions, replyaction.Action{
				Type:         replyaction.TypeAssign,
				AssigneeType: aType,
				AssigneeID:   aID,
			})

		case "priority", "set_priority":
			actions = append(actions, replyaction.Action{
				Type:     replyaction.TypeSetPriority,
				Priority: val,
			})

		default:
			return nil, fmt.Errorf("invalid --action %q: unsupported kind %q (expected status, duplicate, assign, priority, or resolve)", raw, kind)
		}
	}

	normalized, err := replyaction.Normalize(actions)
	if err != nil {
		return nil, fmt.Errorf("invalid --action: %w", err)
	}
	return normalized, nil
}
