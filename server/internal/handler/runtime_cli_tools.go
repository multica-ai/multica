package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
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

const (
	maxCLIToolErrorLen          = 300
	cliToolStepQueued           = "queued"
	cliToolQueuedAckTimeout     = 30 * time.Second
	cliToolActiveInstallTimeout = 3 * time.Minute
	cliToolTimedOutError        = "install request timed out waiting for daemon; retry or run the manual command"
)

var (
	cliToolURLRe         = regexp.MustCompile(`https?://[^\s)"',;]+`)
	cliToolUnixPathRe    = regexp.MustCompile(`(?m)(^|[\s("':=])/(?:Users|home|root|var|tmp|opt|etc|usr|private|Library|Applications|mnt|srv)[^\s)"',;]*`)
	cliToolWindowsPathRe = regexp.MustCompile(`(?i)\b[A-Z]:\\[^\s)"',;]+`)
)

func sanitizeCLIToolErrorText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = cliToolURLRe.ReplaceAllString(s, "[redacted-url]")
	s = cliToolUnixPathRe.ReplaceAllString(s, "${1}[redacted-path]")
	s = cliToolWindowsPathRe.ReplaceAllString(s, "[redacted-path]")
	if len(s) > maxCLIToolErrorLen {
		s = s[:maxCLIToolErrorLen]
	}
	return s
}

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
			Error:     sanitizeCLIToolErrorText(st.Error),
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

func runtimeSupportsLarkCLIAutoInstall(metadata []byte) bool {
	if len(metadata) == 0 {
		return false
	}
	var m struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(metadata, &m); err != nil {
		return false
	}
	return slices.Contains(m.Capabilities, protocol.DaemonCapabilityLarkCLIAutoInstallV1)
}

func cliToolProgressTimedOut(status, step, updatedAt string, now time.Time) bool {
	if status != protocol.CLIToolStatusDownloading && status != protocol.CLIToolStatusVerifying {
		return false
	}
	ts, err := time.Parse(time.RFC3339, strings.TrimSpace(updatedAt))
	if err != nil {
		return true
	}
	timeout := cliToolActiveInstallTimeout
	if status == protocol.CLIToolStatusDownloading && step == cliToolStepQueued {
		timeout = cliToolQueuedAckTimeout
	}
	return now.Sub(ts) > timeout
}

// normalizeRuntimeCLIToolsMetadata transitions stale unconfirmed or stalled
// downloading/verifying states into a retryable failed state when serving
// runtime metadata to clients, so dropped notifications never trap the UI in an
// endless spinner.
func normalizeRuntimeCLIToolsMetadata(metadata any, now time.Time) {
	metaMap, ok := metadata.(map[string]any)
	if !ok {
		return
	}
	toolsMap, ok := metaMap["cli_tools"].(map[string]any)
	if !ok {
		return
	}
	for name, raw := range toolsMap {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		status, _ := entry["status"].(string)
		step, _ := entry["step"].(string)
		updatedAt, _ := entry["updated_at"].(string)
		if cliToolProgressTimedOut(status, step, updatedAt, now) {
			entry["status"] = protocol.CLIToolStatusFailed
			entry["error"] = cliToolTimedOutError
			delete(entry, "step")
			toolsMap[name] = entry
		}
	}
}

// canManageRuntimeCLITool mirrors the frontend machine management rule:
// the runtime owner may always manage their own machine, while workspace
// owners/admins may only manage public runtimes (never another member's
// private runtime, even if shared with the admin).
func (h *Handler) canManageRuntimeCLITool(r *http.Request, member db.Member, rt db.AgentRuntime) bool {
	if rt.OwnerID.Valid && rt.OwnerID == member.UserID && h.requestIsUser(r, rt.OwnerID) {
		return true
	}
	return roleAllowed(member.Role, "owner", "admin") && rt.Visibility == "public"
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

	h.PublishRuntimeRefresh(uuidToString(rt.WorkspaceID), "system", "", "cli_tools_updated")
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
	if !h.canManageRuntimeCLITool(r, member, rt) {
		writeError(w, http.StatusForbidden, "only the runtime owner or a workspace admin on a public runtime can install runtime tools")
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
	if !runtimeSupportsLarkCLIAutoInstall(rt.Metadata) {
		writeError(w, http.StatusConflict, "daemon version does not support automatic lark-cli installation; upgrade multica daemon or install lark-cli manually")
		return
	}

	// Mark downloading (step=queued) so the UI reflects the pending request;
	// if the daemon never acknowledges within cliToolQueuedAckTimeout, read
	// normalization and the UI automatically surface a retryable timeout.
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
			Step:      cliToolStepQueued,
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
	h.PublishRuntimeRefresh(uuidToString(rt.WorkspaceID), "system", "", "cli_tools_updated")
}

// nudgeLarkCLIWarmupForRuntime best-effort nudges an online local runtime that
// advertises lark-cli-auto-install-v1 to pre-install official lark-cli right
// when an agent enables Feishu, provided the caller can access and manage tools
// on that runtime.
func (h *Handler) nudgeLarkCLIWarmupForRuntime(r *http.Request, member db.Member, workspaceID, runtimeID pgtype.UUID) {
	if h.Queries == nil || r == nil || !runtimeID.Valid || member.WorkspaceID != workspaceID {
		return
	}
	ctx := r.Context()
	rt, err := h.Queries.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{
		ID:          runtimeID,
		WorkspaceID: workspaceID,
	})
	if err != nil || rt.RuntimeMode != "local" || rt.Status != "online" {
		return
	}
	if !h.canUseRuntimeForAgent(r, member, rt) || !h.canManageRuntimeCLITool(r, member, rt) {
		return
	}
	if runtimeCLIToolReady(rt.Metadata, protocol.CLIToolLarkCLI) || !runtimeSupportsLarkCLIAutoInstall(rt.Metadata) {
		return
	}
	h.markRuntimeCLIToolPending(ctx, rt, protocol.CLIToolLarkCLI)
	h.requestDaemonPendingWork(uuidToString(rt.ID), protocol.PendingWorkKindLarkCLIEnsure)
}

// nudgeLarkCLIWarmupForUser best-effort nudges every online local runtime
// visible to and manageable by member in workspaceID that hosts an active agent
// with Feishu enabled, right after the user finishes connecting their Feishu
// account.
func (h *Handler) nudgeLarkCLIWarmupForUser(r *http.Request, member db.Member, workspaceID pgtype.UUID) {
	if h.Queries == nil || r == nil || member.WorkspaceID != workspaceID {
		return
	}
	ctx := r.Context()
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
		OwnerID:     member.UserID,
	})
	if err != nil {
		return
	}
	nudgedDaemons := make(map[string]struct{})
	for _, rt := range visible {
		if _, ok := targetRuntimes[rt.ID]; !ok {
			continue
		}
		if !h.canUseRuntimeForAgent(r, member, rt) || !h.canManageRuntimeCLITool(r, member, rt) {
			continue
		}
		if rt.RuntimeMode != "local" || rt.Status != "online" || runtimeCLIToolReady(rt.Metadata, protocol.CLIToolLarkCLI) || !runtimeSupportsLarkCLIAutoInstall(rt.Metadata) {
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
