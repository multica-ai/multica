package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sort"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/securityaudit"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Security audit helpers for runtime and agent configuration events. Details
// carry ids, names and counts only: never config values, env values, tokens
// or MCP server entries, which can embed credentials.

// putAuditUUID sets key to u when u is set.
func putAuditUUID(details map[string]any, key string, u pgtype.UUID) {
	if u.Valid {
		details[key] = uuidToString(u)
	}
}

// putAuditString sets key to s when s is non-empty.
func putAuditString(details map[string]any, key, s string) {
	if s != "" {
		details[key] = s
	}
}

func runtimeAuditDetails(rt db.AgentRuntime) map[string]any {
	details := map[string]any{}
	putAuditString(details, "provider", rt.Provider)
	putAuditString(details, "runtime_mode", rt.RuntimeMode)
	if rt.DaemonID.Valid {
		putAuditString(details, "daemon_id", rt.DaemonID.String)
	}
	putAuditUUID(details, "owner_id", rt.OwnerID)
	putAuditUUID(details, "profile_id", rt.ProfileID)
	return details
}

// runtimeRegistration is what a daemon reported when it registered a runtime.
type runtimeRegistration struct {
	deviceName     string
	runtimeVersion string
	cliVersion     string
	launchedBy     string
	failed         bool
}

// recordRuntimeRegistered writes runtime.registered for a runtime row the
// registration just inserted. Pass the registration transaction's q so the
// row commits with the runtime.
func recordRuntimeRegistered(ctx context.Context, q *db.Queries, rt db.AgentRuntime, reg runtimeRegistration) error {
	details := runtimeAuditDetails(rt)
	putAuditString(details, "device_name", reg.deviceName)
	putAuditString(details, "runtime_version", reg.runtimeVersion)
	putAuditString(details, "cli_version", reg.cliVersion)
	putAuditString(details, "launched_by", reg.launchedBy)
	if reg.failed {
		details["registration_failed"] = true
	}
	return securityaudit.Record(ctx, q, securityaudit.Event{
		WorkspaceID: uuidToString(rt.WorkspaceID),
		Action:      securityaudit.ActionRuntimeRegistered,
		TargetType:  "runtime",
		TargetID:    uuidToString(rt.ID),
		TargetLabel: rt.Name,
		Details:     details,
	})
}

// recordRuntimeDeregistered writes runtime.deregistered after a daemon marked
// one of its runtimes offline on shutdown.
func recordRuntimeDeregistered(ctx context.Context, q *db.Queries, rt db.AgentRuntime, hasOfflineReason bool) {
	details := runtimeAuditDetails(rt)
	if hasOfflineReason {
		details["has_offline_reason"] = true
	}
	securityaudit.RecordBestEffort(ctx, q, securityaudit.Event{
		WorkspaceID: uuidToString(rt.WorkspaceID),
		Action:      securityaudit.ActionRuntimeDeregistered,
		TargetType:  "runtime",
		TargetID:    uuidToString(rt.ID),
		TargetLabel: rt.Name,
		Details:     details,
	})
}

// recordRuntimeDeleted writes runtime.deleted inside the transaction that
// deletes the runtime row. via names the entry point; teardown, when known,
// adds what the deletion unbound and cancelled.
func recordRuntimeDeleted(ctx context.Context, q *db.Queries, rt db.AgentRuntime, via string, teardown *service.RuntimeTeardownResult) error {
	details := runtimeAuditDetails(rt)
	details["via"] = via
	if teardown != nil {
		details["agents_unbound"] = len(teardown.UnboundAgents)
		details["tasks_cancelled"] = len(teardown.CancelledTasks)
		details["autopilots_paused"] = len(teardown.PausedAutopilots)
	}
	return securityaudit.Record(ctx, q, securityaudit.Event{
		WorkspaceID: uuidToString(rt.WorkspaceID),
		Action:      securityaudit.ActionRuntimeDeleted,
		TargetType:  "runtime",
		TargetID:    uuidToString(rt.ID),
		TargetLabel: rt.Name,
		Details:     details,
	})
}

// recordTaskClaimed writes runtime.task_claimed after a claim was delivered:
// which machine received the agent's run and its credentials. It runs after
// the claim committed and never fails the claim.
func (h *Handler) recordTaskClaimed(ctx context.Context, task *db.AgentTaskQueue, rt db.AgentRuntime, workspaceID string, resp *AgentTaskResponse) {
	details := map[string]any{
		"task_id":    uuidToString(task.ID),
		"runtime_id": uuidToString(rt.ID),
	}
	putAuditString(details, "provider", rt.Provider)
	if rt.DaemonID.Valid {
		putAuditString(details, "daemon_id", rt.DaemonID.String)
	}
	putAuditUUID(details, "issue_id", task.IssueID)
	putAuditUUID(details, "chat_session_id", task.ChatSessionID)
	putAuditUUID(details, "autopilot_run_id", task.AutopilotRunID)

	ev := securityaudit.Event{
		WorkspaceID: workspaceID,
		Action:      securityaudit.ActionTaskClaimed,
		TargetType:  "agent",
		TargetID:    uuidToString(task.AgentID),
		Details:     details,
	}
	if resp != nil && resp.Agent != nil {
		ev.TargetLabel = resp.Agent.Name
	}
	if resp != nil && resp.RemoteMCPDaemonToken != "" {
		// The claim also minted a short-lived daemon token for Remote MCP
		// secrets; it is recorded here rather than as its own event.
		details["remote_mcp_daemon_token"] = true
		details["remote_mcp_connection_count"] = len(resp.RemoteMCPConnections)
	}
	// The WebSocket claim RPC replays the handler without an HTTP request, so
	// it carries no recorded principal. The runtime owner is who the claim
	// was authorized as on both transports.
	if _, ok := middleware.PrincipalFromContext(ctx); !ok && rt.OwnerID.Valid {
		ev.ActorType = securityaudit.ActorMember
		ev.ActorID = uuidToString(rt.OwnerID)
	}
	securityaudit.RecordBestEffort(ctx, h.Queries, ev)
}

func agentAuditEvent(a db.Agent, action string, details map[string]any) securityaudit.Event {
	return securityaudit.Event{
		WorkspaceID: uuidToString(a.WorkspaceID),
		Action:      action,
		TargetType:  "agent",
		TargetID:    uuidToString(a.ID),
		TargetLabel: a.Name,
		Details:     details,
	}
}

// mcpConfigServerDiff compares two agent mcp_config documents by server name
// (the keys under "mcpServers"). It reports only names, never entries.
// changed is false when both documents are equivalent. beforeReadable is
// false when the stored document could not be opened; the change is then
// always reported, against an empty previous config.
func mcpConfigServerDiff(before []byte, beforeReadable bool, after []byte) (details map[string]any, changed bool) {
	beforeDoc, beforeOK := parseMcpConfigDoc(before)
	beforeOK = beforeOK && beforeReadable
	afterDoc, afterOK := parseMcpConfigDoc(after)
	if beforeOK && afterOK && jsonEquivalent(beforeDoc.whole, afterDoc.whole) {
		return nil, false
	}

	added, removed, modified := []string{}, []string{}, []string{}
	for name, entry := range afterDoc.servers {
		prev, ok := beforeDoc.servers[name]
		switch {
		case !ok:
			added = append(added, name)
		case !jsonEquivalent(prev, entry):
			modified = append(modified, name)
		}
	}
	for name := range beforeDoc.servers {
		if _, ok := afterDoc.servers[name]; !ok {
			removed = append(removed, name)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(modified)

	details = map[string]any{
		"servers_added":   added,
		"servers_removed": removed,
		"servers_changed": modified,
		"server_count":    len(afterDoc.servers),
		"cleared":         len(bytes.TrimSpace(after)) == 0,
	}
	if !beforeOK {
		details["previous_unreadable"] = true
	}
	if !jsonEquivalent(beforeDoc.rest, afterDoc.rest) {
		details["other_settings_changed"] = true
	}
	return details, true
}

type mcpConfigDoc struct {
	whole   any
	servers map[string]json.RawMessage
	rest    map[string]json.RawMessage
}

// parseMcpConfigDoc reads an mcp_config document. An empty document is a
// valid, empty config; ok is false only for a document that does not parse.
func parseMcpConfigDoc(raw []byte) (mcpConfigDoc, bool) {
	doc := mcpConfigDoc{servers: map[string]json.RawMessage{}, rest: map[string]json.RawMessage{}}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return doc, true
	}
	if err := json.Unmarshal(raw, &doc.whole); err != nil {
		return doc, false
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return doc, true
	}
	for key, value := range top {
		if key == "mcpServers" {
			_ = json.Unmarshal(value, &doc.servers)
			continue
		}
		doc.rest[key] = value
	}
	if doc.servers == nil {
		doc.servers = map[string]json.RawMessage{}
	}
	return doc, true
}

// jsonEquivalent compares two values as decoded JSON, so key order and
// whitespace do not count as a change.
func jsonEquivalent(a, b any) bool {
	ab, aerr := canonicalJSON(a)
	bb, berr := canonicalJSON(b)
	return aerr == nil && berr == nil && bytes.Equal(ab, bb)
}

func canonicalJSON(v any) ([]byte, error) {
	switch raw := v.(type) {
	case json.RawMessage:
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			return nil, err
		}
		return json.Marshal(decoded)
	case map[string]json.RawMessage:
		decoded := make(map[string]any, len(raw))
		for k, item := range raw {
			var value any
			if err := json.Unmarshal(item, &value); err != nil {
				return nil, err
			}
			decoded[k] = value
		}
		return json.Marshal(decoded)
	default:
		return json.Marshal(v)
	}
}

// recordAgentConfigAudit writes the access and MCP events of UpdateAgent, each
// only when the value actually changed. q is the update's: the runtime-switch
// transaction when there is one, so the rows commit with the change.
func (h *Handler) recordAgentConfigAudit(r *http.Request, q *db.Queries, before, after db.Agent, mcpTouched, mcpCleared bool, rawMcpConfig []byte) {
	ctx := r.Context()
	if before.Visibility != after.Visibility || before.PermissionMode != after.PermissionMode {
		_ = securityaudit.Record(ctx, q, agentAuditEvent(after, securityaudit.ActionAgentVisibilityChanged, map[string]any{
			"old_visibility":      before.Visibility,
			"new_visibility":      after.Visibility,
			"old_permission_mode": before.PermissionMode,
			"new_permission_mode": after.PermissionMode,
		}))
	}
	if !mcpTouched {
		return
	}
	previous, err := h.agentMcpConfig(before)
	var next []byte
	if !mcpCleared {
		next = rawMcpConfig
	}
	details, changed := mcpConfigServerDiff(previous, err == nil, next)
	if !changed {
		return
	}
	details["source"] = "agent_config"
	_ = securityaudit.Record(ctx, q, agentAuditEvent(after, securityaudit.ActionAgentMCPConfigUpdated, details))
}

// findAgentMcpBinding returns the agent's binding to serverID, if any.
func findAgentMcpBinding(rows []db.ListAgentMcpServersRow, serverID pgtype.UUID) (db.ListAgentMcpServersRow, bool) {
	for _, row := range rows {
		if row.ID == serverID {
			return row, true
		}
	}
	return db.ListAgentMcpServersRow{}, false
}

// agentMcpBindingAuditEvent is agent.mcp_config.updated for one workspace MCP
// server binding change. key is servers_added, servers_removed,
// servers_enabled or servers_disabled.
func agentMcpBindingAuditEvent(a db.Agent, key, serverName string, serverID pgtype.UUID) securityaudit.Event {
	names := []string{}
	if serverName != "" {
		names = append(names, serverName)
	}
	return agentAuditEvent(a, securityaudit.ActionAgentMCPConfigUpdated, map[string]any{
		"source":     "workspace_server",
		key:          names,
		"server_ids": []string{uuidToString(serverID)},
	})
}
