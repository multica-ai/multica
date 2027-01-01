package agentsapiruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
)

// PendingToolApprovals reads only the approval projection of the managed
// journal. A reused remote session alone never identifies a local task.
func PendingToolApprovals(raw, runtimeID, taskID, sessionID string) ([]string, error) {
	var state struct {
		RuntimeID string `json:"runtime_id"`
		Runs      []struct {
			TaskID    string          `json:"task_id"`
			SessionID string          `json:"session_id"`
			Phase     string          `json:"phase"`
			Pending   map[string]bool `json:"pending_approvals"`
		} `json:"runs"`
	}
	ids := []string{}
	if raw == "" {
		return ids, nil
	}
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return nil, err
	}
	for _, r := range state.Runs {
		if state.RuntimeID == runtimeID && r.TaskID == taskID && r.SessionID == sessionID && r.Phase == "running" {
			for id, pending := range r.Pending {
				if pending {
					ids = append(ids, id)
				}
			}
			break
		}
	}
	slices.Sort(ids)
	return ids, nil
}

var ErrApprovalClosed = errors.New("tool approval is no longer pending")

// ConfirmTool reads the durable input history first, including decisions
// made in another client or accepted before a lost HTTP response.
func (c *SteerClient) ConfirmTool(ctx context.Context, sessionID, callID, decision string) error {
	if !validSteerIDs(sessionID, callID) || (decision != "allow" && decision != "deny") {
		return errors.New("invalid tool approval")
	}
	var prior string
	err := c.history(ctx, sessionID, "user.tool_confirmation", func(e steerEvent) error {
		if e.ToolUseID == callID {
			if !validSteerIDs(e.ID) || (e.Result != "allow" && e.Result != "deny") {
				return errors.New("invalid tool confirmation in history")
			}
			prior = e.Result
		}
		return nil
	})
	if err != nil || prior == decision {
		return err
	}
	if prior != "" {
		return ErrApprovalClosed
	}
	body := map[string]any{"events": []map[string]string{{"type": "user.tool_confirmation", "tool_use_id": callID, "result": decision}}}
	var receipt eventPage
	err = c.remote.call(ctx, http.MethodPost, sessionEventsPath(sessionID), body, &receipt, "multica:approval:"+callID)
	if err != nil {
		var remote *apiError
		if errors.As(err, &remote) && remote.Status == http.StatusConflict {
			return ErrApprovalClosed
		}
		return err
	}
	if len(receipt.Data) != 1 || receipt.Data[0].ID == "" || receipt.Data[0].Type != "user.tool_confirmation" ||
		receipt.Data[0].ToolUseID != callID || receipt.Data[0].Result != decision {
		return errors.New("invalid tool confirmation receipt")
	}
	return nil
}
