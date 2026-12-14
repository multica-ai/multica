package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/logger"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const maxCLIToolErrorLen = 300

func isAllowedCLIToolName(name string) bool {
	return name == protocol.CLIToolLarkCLI
}

func isAllowedCLIToolStatus(status string) bool {
	switch status {
	case protocol.CLIToolStatusNotInstalled,
		protocol.CLIToolStatusDownloading,
		protocol.CLIToolStatusVerifying,
		protocol.CLIToolStatusReady,
		protocol.CLIToolStatusFailed:
		return true
	default:
		return false
	}
}

func sanitizeCLIToolsMap(in map[string]protocol.CLIToolStatus) map[string]protocol.CLIToolStatus {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]protocol.CLIToolStatus, len(in))
	now := time.Now().UTC().Format(time.RFC3339)
	for rawName, st := range in {
		name := strings.TrimSpace(rawName)
		if !isAllowedCLIToolName(name) || !isAllowedCLIToolStatus(st.Status) {
			continue
		}
		clean := protocol.CLIToolStatus{
			Status:    st.Status,
			Version:   strings.TrimSpace(st.Version),
			Source:    strings.TrimSpace(st.Source),
			Step:      strings.TrimSpace(st.Step),
			Error:     strings.TrimSpace(st.Error),
			UpdatedAt: strings.TrimSpace(st.UpdatedAt),
		}
		if len(clean.Version) > 64 {
			clean.Version = clean.Version[:64]
		}
		if len(clean.Source) > 32 {
			clean.Source = clean.Source[:32]
		}
		if len(clean.Step) > 32 {
			clean.Step = clean.Step[:32]
		}
		if len(clean.Error) > maxCLIToolErrorLen {
			clean.Error = clean.Error[:maxCLIToolErrorLen]
		}
		if clean.UpdatedAt == "" {
			clean.UpdatedAt = now
		}
		out[name] = clean
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func runtimeCLIToolReady(metadata []byte, tool string) bool {
	if len(metadata) == 0 {
		return false
	}
	var m struct {
		CLITools map[string]protocol.CLIToolStatus `json:"cli_tools"`
	}
	if err := json.Unmarshal(metadata, &m); err != nil {
		return false
	}
	st, ok := m.CLITools[tool]
	return ok && st.Status == protocol.CLIToolStatusReady
}

// ReportDaemonCLITools handles POST /api/daemon/runtimes/{runtimeId}/cli-tools.
// Daemons report companion CLI tool transitions (downloading -> verifying ->
// ready / failed) so the UI reflects live readiness across every runtime on
// that machine without polling.
func (h *Handler) ReportDaemonCLITools(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	rt, ok := h.requireDaemonRuntimeAccess(w, r, runtimeID)
	if !ok {
		return
	}

	var req struct {
		CLITools map[string]protocol.CLIToolStatus `json:"cli_tools"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	clean := sanitizeCLIToolsMap(req.CLITools)
	if len(clean) == 0 {
		writeError(w, http.StatusBadRequest, "cli_tools must include at least one valid tool status")
		return
	}
	payload, err := json.Marshal(clean)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode cli_tools")
		return
	}

	if rt.DaemonID.Valid && strings.TrimSpace(rt.DaemonID.String) != "" {
		_, err = h.Queries.MergeAgentRuntimeCLIToolsByDaemon(r.Context(), db.MergeAgentRuntimeCLIToolsByDaemonParams{
			WorkspaceID: rt.WorkspaceID,
			DaemonID:    rt.DaemonID,
			CliTools:    payload,
		})
	} else {
		_, err = h.Queries.MergeAgentRuntimeCLIToolsByID(r.Context(), db.MergeAgentRuntimeCLIToolsByIDParams{
			ID:          rt.ID,
			WorkspaceID: rt.WorkspaceID,
			CliTools:    payload,
		})
	}
	if err != nil {
		slog.Warn("merge runtime cli_tools failed", append(logger.RequestAttrs(r), "runtime_id", runtimeID, "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to update cli tool status")
		return
	}

	h.publish(protocol.EventDaemonRegister, uuidToString(rt.WorkspaceID), "system", "", map[string]any{
		"action":     "cli_tools_updated",
		"runtime_id": runtimeID,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"cli_tools": clean,
	})
}

// EnsureRuntimeCLITool handles POST /api/runtimes/{runtimeId}/cli-tools/{tool}/ensure.
// Protected route called by the UI to trigger on-demand installation or retry
// of a companion CLI binary on an online local runtime.
func (h *Handler) EnsureRuntimeCLITool(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	tool := strings.TrimSpace(chi.URLParam(r, "tool"))
	if !isAllowedCLIToolName(tool) {
		writeError(w, http.StatusBadRequest, "unsupported cli tool")
		return
	}

	rt, member, ok := h.requireRuntimeReadAccess(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, runtimeID)
	if !ok {
		return
	}
	if !h.canEditRuntime(r, member, rt) {
		writeError(w, http.StatusForbidden, "only runtime owners and workspace admins can install runtime tools")
		return
	}
	if rt.RuntimeMode != "local" {
		writeError(w, http.StatusBadRequest, "cli tool installation is only supported on local runtimes")
		return
	}
	if rt.Status != "online" {
		writeError(w, http.StatusConflict, "runtime is offline; lark-cli will be installed automatically when it runs a Feishu task")
		return
	}
	if runtimeCLIToolReady(rt.Metadata, tool) {
		writeJSON(w, http.StatusOK, map[string]any{"status": protocol.CLIToolStatusReady})
		return
	}

	// Mark downloading immediately so the UI shows responsive feedback even
	// before the daemon's first progress report arrives.
	h.markRuntimeCLIToolPending(r.Context(), rt, tool)
	h.requestDaemonPendingWork(uuidToString(rt.ID), protocol.PendingWorkKindLarkCLIEnsure)
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "requested"})
}

func (h *Handler) markRuntimeCLIToolPending(ctx context.Context, rt db.AgentRuntime, tool string) {
	if h.Queries == nil {
		return
	}
	payload, err := json.Marshal(map[string]protocol.CLIToolStatus{
		tool: {
			Status:    protocol.CLIToolStatusDownloading,
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		},
	})
	if err != nil {
		return
	}
	if rt.DaemonID.Valid && strings.TrimSpace(rt.DaemonID.String) != "" {
		_, _ = h.Queries.MergeAgentRuntimeCLIToolsByDaemon(ctx, db.MergeAgentRuntimeCLIToolsByDaemonParams{
			WorkspaceID: rt.WorkspaceID,
			DaemonID:    rt.DaemonID,
			CliTools:    payload,
		})
	} else {
		_, _ = h.Queries.MergeAgentRuntimeCLIToolsByID(ctx, db.MergeAgentRuntimeCLIToolsByIDParams{
			ID:          rt.ID,
			WorkspaceID: rt.WorkspaceID,
			CliTools:    payload,
		})
	}
	h.publish(protocol.EventDaemonRegister, uuidToString(rt.WorkspaceID), "system", "", map[string]any{
		"action":     "cli_tools_updated",
		"runtime_id": uuidToString(rt.ID),
	})
}

// nudgeLarkCLIWarmupForRuntime best-effort nudges an online local runtime to
// pre-install official lark-cli right when an agent enables Feishu.
func (h *Handler) nudgeLarkCLIWarmupForRuntime(ctx context.Context, workspaceID, runtimeID pgtype.UUID) {
	if h.Queries == nil || !runtimeID.Valid {
		return
	}
	rt, err := h.Queries.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{
		ID:          runtimeID,
		WorkspaceID: workspaceID,
	})
	if err != nil || rt.RuntimeMode != "local" || rt.Status != "online" {
		return
	}
	if runtimeCLIToolReady(rt.Metadata, protocol.CLIToolLarkCLI) {
		return
	}
	h.markRuntimeCLIToolPending(ctx, rt, protocol.CLIToolLarkCLI)
	h.requestDaemonPendingWork(uuidToString(rt.ID), protocol.PendingWorkKindLarkCLIEnsure)
}

// nudgeLarkCLIWarmupForUser best-effort nudges every online local runtime
// visible to userID in workspaceID that hosts an active agent with Feishu
// enabled, right after the user finishes connecting their Feishu account.
func (h *Handler) nudgeLarkCLIWarmupForUser(ctx context.Context, workspaceID, userID pgtype.UUID) {
	if h.Queries == nil {
		return
	}
	apps, err := h.Queries.ListAgentAppsInWorkspace(ctx, workspaceID)
	if err != nil {
		return
	}
	feishuAgents := make(map[pgtype.UUID]struct{})
	for _, a := range apps {
		if strings.EqualFold(a.ToolkitSlug, connectedapps.LarkAppSlug) {
			feishuAgents[a.AgentID] = struct{}{}
		}
	}
	if len(feishuAgents) == 0 {
		return
	}
	agents, err := h.Queries.ListAgents(ctx, workspaceID)
	if err != nil {
		return
	}
	targetRuntimes := make(map[pgtype.UUID]struct{})
	for _, ag := range agents {
		if ag.ArchivedAt.Valid || !ag.RuntimeID.Valid {
			continue
		}
		if _, ok := feishuAgents[ag.ID]; ok {
			targetRuntimes[ag.RuntimeID] = struct{}{}
		}
	}
	if len(targetRuntimes) == 0 {
		return
	}
	visible, err := h.Queries.ListVisibleAgentRuntimes(ctx, db.ListVisibleAgentRuntimesParams{
		WorkspaceID: workspaceID,
		OwnerID:     userID,
	})
	if err != nil {
		return
	}
	nudgedDaemons := make(map[string]struct{})
	for _, rt := range visible {
		if _, ok := targetRuntimes[rt.ID]; !ok {
			continue
		}
		if rt.RuntimeMode != "local" || rt.Status != "online" || runtimeCLIToolReady(rt.Metadata, protocol.CLIToolLarkCLI) {
			continue
		}
		if rt.DaemonID.Valid && rt.DaemonID.String != "" {
			if _, seen := nudgedDaemons[rt.DaemonID.String]; seen {
				continue
			}
			nudgedDaemons[rt.DaemonID.String] = struct{}{}
		}
		h.markRuntimeCLIToolPending(ctx, rt, protocol.CLIToolLarkCLI)
		h.requestDaemonPendingWork(uuidToString(rt.ID), protocol.PendingWorkKindLarkCLIEnsure)
	}
}
