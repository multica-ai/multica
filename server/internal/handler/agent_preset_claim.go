package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// claimAgentSettings is the outcome of resolving an agent's presets for one
// claimed task.
type claimAgentSettings struct {
	resolved service.ResolvedSettings
	// runPreset names the run preset that applied, empty when none did.
	runPreset string
	// layered is true when any preset took part; false means the agent's own
	// fields were used unchanged.
	layered bool
}

// resolveClaimAgentSettings layers the agent's base preset chain, the agent's
// own settings, and the run preset selected on the task's issue or chat
// session (when the agent allows that preset). An agent with no preset
// bindings costs one indexed read and runs exactly as before.
//
// A selected run preset the agent does not allow is ignored (logged): the
// selection was valid for the assignee it was made for, and the run still
// matches what the agent's owner configured.
func (h *Handler) resolveClaimAgentSettings(ctx context.Context, task *db.AgentTaskQueue, agent db.Agent, customArgs []string) (claimAgentSettings, error) {
	agentLayer := service.AgentSettingsLayer(agent, customArgs)
	out := claimAgentSettings{resolved: service.ResolveAgentSettings([]service.SettingsLayer{agentLayer})}

	bindings, err := h.Queries.ListAgentPresetBindings(ctx, agent.ID)
	if err != nil {
		return out, err
	}
	if len(bindings) == 0 {
		return out, nil
	}
	var basePresetID pgtype.UUID
	allowedRun := map[[16]byte]bool{}
	for _, b := range bindings {
		switch b.Kind {
		case agentPresetBindingBase:
			basePresetID = b.PresetID
		case agentPresetBindingRun:
			allowedRun[b.PresetID.Bytes] = true
		}
	}

	var layers []service.SettingsLayer
	if basePresetID.Valid {
		chain, err := service.LoadPresetChain(ctx, h.Queries, agent.WorkspaceID, basePresetID)
		if err != nil {
			return out, err
		}
		layers = append(layers, service.PresetChainLayers(chain, service.SettingsSourceBasePrefix)...)
	}
	layers = append(layers, agentLayer)

	if len(allowedRun) > 0 {
		selected, err := h.selectedRunPreset(ctx, task)
		if err != nil {
			return out, err
		}
		if selected.Valid {
			if !allowedRun[selected.Bytes] {
				slog.Info("task claim: run preset not allowed for this agent; ignoring it",
					"task_id", uuidToString(task.ID), "agent_id", uuidToString(agent.ID), "preset_id", uuidToString(selected))
			} else {
				chain, err := service.LoadPresetChain(ctx, h.Queries, agent.WorkspaceID, selected)
				switch {
				case errors.Is(err, service.ErrPresetMissing):
					// Deleted between selection and claim: the selection rows go
					// with the preset, so this is a narrow race. Run without it.
				case err != nil:
					return out, err
				default:
					layers = append(layers, service.PresetChainLayers(chain, service.SettingsSourceRunPrefix)...)
					out.runPreset = chain[len(chain)-1].Name
				}
			}
		}
	}

	out.resolved = service.ResolveAgentSettings(layers)
	out.layered = len(layers) > 1
	return out, nil
}

// selectedRunPreset returns the run preset selected on the task's issue or
// chat session, or an invalid UUID when there is none.
func (h *Handler) selectedRunPreset(ctx context.Context, task *db.AgentTaskQueue) (pgtype.UUID, error) {
	switch {
	case task.IssueID.Valid:
		row, err := h.Queries.GetIssueRunPreset(ctx, task.IssueID)
		if errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, nil
		}
		return row.PresetID, err
	case task.ChatSessionID.Valid:
		row, err := h.Queries.GetChatSessionRunPreset(ctx, task.ChatSessionID)
		if errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, nil
		}
		return row.PresetID, err
	}
	return pgtype.UUID{}, nil
}

// rejectClaimPresetLoad handles a preset resolution failure at claim. A broken
// base chain (cycle, too deep, missing parent) is a configuration problem a
// retry cannot fix, so the task fails before launch with a message that says
// what to fix; running without the base would act as a different agent. Any
// other error is transient and the claim is kept for redelivery.
func (h *Handler) rejectClaimPresetLoad(ctx context.Context, task *db.AgentTaskQueue, err error) *claimBuildFailure {
	if errors.Is(err, service.ErrPresetCycle) || errors.Is(err, service.ErrPresetTooDeep) || errors.Is(err, service.ErrPresetMissing) {
		slog.Warn("task claim: agent preset chain is invalid; failing task before launch",
			"task_id", uuidToString(task.ID), "agent_id", uuidToString(task.AgentID), "error", err)
		return h.failClaimedTaskBeforeLaunch(
			ctx, task,
			"This agent's preset settings could not be resolved ("+err.Error()+"). Fix the agent's base preset, then retry the task.",
			taskfailure.ReasonEnvironmentPrepareFailed,
			"error_agent_preset_invalid", http.StatusConflict, "agent preset chain is invalid",
		)
	}
	slog.Error("task claim: agent preset load failed; preserving task for redelivery",
		"task_id", uuidToString(task.ID), "agent_id", uuidToString(task.AgentID), "error", err)
	return &claimBuildFailure{
		outcome: "error_agent_preset_load",
		status:  http.StatusInternalServerError,
		message: "failed to load agent presets",
	}
}
