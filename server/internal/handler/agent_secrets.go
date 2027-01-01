package handler

import (
	"encoding/json"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// This file is the only place in the handler package that reads or writes the
// raw secret-bearing columns: agent.custom_env / custom_args / mcp_config,
// squad_member.custom_env and workspace_mcp_server.config, plus their *_sealed
// siblings, and the invite code of a share link (workspace_share_link.code /
// code_sealed). Everything else goes through these helpers so a sealed value
// is never mistaken for the plaintext one
// (TestAgentSecretColumnsOnlyAccessedThroughCodec enforces it).

var (
	agentEnvPlaceholder  = []byte("{}")
	agentArgsPlaceholder = []byte("[]")
)

func logAgentSecretReadFailure(field agentsecret.Field, rowID pgtype.UUID, err error) {
	// err is one of the agentsecret sentinels and never carries row bytes.
	slog.Error("agent secret: cannot open sealed value", "field", string(field), "row_id", uuidToString(rowID), "error", err)
}

// agentCustomEnv returns the agent's custom_env map, never nil. A malformed
// document decodes to an empty map (logged), matching the pre-encryption
// behaviour; a sealed value that cannot be opened is an error.
func (h *Handler) agentCustomEnv(a db.Agent) (map[string]string, error) {
	raw, err := h.AgentSecrets.Read(agentsecret.FieldAgentCustomEnv, a.WorkspaceID, a.CustomEnv, a.CustomEnvSealed)
	if err != nil {
		logAgentSecretReadFailure(agentsecret.FieldAgentCustomEnv, a.ID, err)
		return nil, err
	}
	return decodeCustomEnv(raw, "agent_id", a.ID)
}

// squadMemberCustomEnv returns a squad member's custom_env map, never nil,
// with the same rules as agentCustomEnv. The member row carries no workspace
// of its own, so the caller names the one its squad belongs to.
func (h *Handler) squadMemberCustomEnv(m db.SquadMember, workspaceID pgtype.UUID) (map[string]string, error) {
	raw, err := h.AgentSecrets.Read(agentsecret.FieldSquadMemberCustomEnv, workspaceID, m.CustomEnv, m.CustomEnvSealed)
	if err != nil {
		logAgentSecretReadFailure(agentsecret.FieldSquadMemberCustomEnv, m.ID, err)
		return nil, err
	}
	return decodeCustomEnv(raw, "squad_member_id", m.ID)
}

// decodeCustomEnv decodes an opened custom_env document. A malformed document
// is an empty map (logged), matching the behaviour before values were sealed.
func decodeCustomEnv(raw []byte, idKey string, id pgtype.UUID) (map[string]string, error) {
	out := map[string]string{}
	if len(raw) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		slog.Warn("failed to unmarshal custom_env", idKey, uuidToString(id), "error", err)
		return map[string]string{}, nil
	}
	if out == nil {
		return map[string]string{}, nil
	}
	return out, nil
}

// agentCustomArgs returns the agent's custom_args list, never nil.
func (h *Handler) agentCustomArgs(a db.Agent) ([]string, error) {
	raw, err := h.AgentSecrets.Read(agentsecret.FieldAgentCustomArgs, a.WorkspaceID, a.CustomArgs, a.CustomArgsSealed)
	if err != nil {
		logAgentSecretReadFailure(agentsecret.FieldAgentCustomArgs, a.ID, err)
		return nil, err
	}
	var out []string
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			slog.Warn("failed to unmarshal agent custom_args", "agent_id", uuidToString(a.ID), "error", err)
		}
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// agentMcpConfig returns the agent's mcp_config document, nil when unset.
func (h *Handler) agentMcpConfig(a db.Agent) (json.RawMessage, error) {
	raw, err := h.AgentSecrets.Read(agentsecret.FieldAgentMcpConfig, a.WorkspaceID, a.McpConfig, a.McpConfigSealed)
	if err != nil {
		logAgentSecretReadFailure(agentsecret.FieldAgentMcpConfig, a.ID, err)
		return nil, err
	}
	if raw == nil {
		return nil, nil
	}
	return json.RawMessage(raw), nil
}

// workspaceMcpServerConfig returns one workspace MCP server entry.
func (h *Handler) workspaceMcpServerConfig(workspaceID, serverID pgtype.UUID, plain, sealed []byte) (json.RawMessage, error) {
	raw, err := h.AgentSecrets.Read(agentsecret.FieldWorkspaceMcpServerConfig, workspaceID, plain, sealed)
	if err != nil {
		logAgentSecretReadFailure(agentsecret.FieldWorkspaceMcpServerConfig, serverID, err)
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// mcpServerTransport opens a stored entry just far enough to name its
// transport; an entry that cannot be opened reports "unknown".
func (h *Handler) mcpServerTransport(workspaceID, serverID pgtype.UUID, plain, sealed []byte) string {
	config, err := h.workspaceMcpServerConfig(workspaceID, serverID, plain, sealed)
	if err != nil {
		return "unknown"
	}
	return mcpTransportOf(config)
}

func (h *Handler) workspaceMcpServerTransport(server db.WorkspaceMcpServer) string {
	return h.mcpServerTransport(server.WorkspaceID, server.ID, server.Config, server.ConfigSealed)
}

func (h *Handler) agentMcpServerTransport(row db.ListAgentMcpServersRow) string {
	return h.mcpServerTransport(row.WorkspaceID, row.ID, row.Config, row.ConfigSealed)
}

// boundMcpServerConfig returns the entry of a workspace MCP server bound to
// agentID, as read for a claim.
func (h *Handler) boundMcpServerConfig(agentID pgtype.UUID, server db.ListEnabledAgentMcpServersRow) (json.RawMessage, error) {
	raw, err := h.AgentSecrets.Read(agentsecret.FieldWorkspaceMcpServerConfig, server.WorkspaceID, server.Config, server.ConfigSealed)
	if err != nil {
		slog.Error("agent secret: cannot open sealed value",
			"field", agentsecret.FieldWorkspaceMcpServerConfig, "agent_id", uuidToString(agentID), "server", server.Name, "error", err)
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// sealAgentCustomEnv returns the (custom_env, custom_env_sealed) pair to store.
func (h *Handler) sealAgentCustomEnv(workspaceID pgtype.UUID, raw []byte) ([]byte, []byte, error) {
	return h.AgentSecrets.Write(agentsecret.FieldAgentCustomEnv, workspaceID, raw, agentEnvPlaceholder)
}

// sealSquadMemberCustomEnv returns the squad member's (custom_env,
// custom_env_sealed) pair to store.
func (h *Handler) sealSquadMemberCustomEnv(workspaceID pgtype.UUID, raw []byte) ([]byte, []byte, error) {
	return h.AgentSecrets.Write(agentsecret.FieldSquadMemberCustomEnv, workspaceID, raw, agentEnvPlaceholder)
}

// sealAgentCustomArgs returns the (custom_args, custom_args_sealed) pair.
func (h *Handler) sealAgentCustomArgs(workspaceID pgtype.UUID, raw []byte) ([]byte, []byte, error) {
	return h.AgentSecrets.Write(agentsecret.FieldAgentCustomArgs, workspaceID, raw, agentArgsPlaceholder)
}

// sealAgentMcpConfig returns the (mcp_config, mcp_config_sealed) pair. A nil
// document stores NULL in both.
func (h *Handler) sealAgentMcpConfig(workspaceID pgtype.UUID, raw []byte) ([]byte, []byte, error) {
	return h.AgentSecrets.Write(agentsecret.FieldAgentMcpConfig, workspaceID, raw, nil)
}

// sealWorkspaceMcpServerConfig returns the (config, config_sealed) pair.
func (h *Handler) sealWorkspaceMcpServerConfig(workspaceID pgtype.UUID, raw []byte) ([]byte, []byte, error) {
	return h.AgentSecrets.Write(agentsecret.FieldWorkspaceMcpServerConfig, workspaceID, raw, nil)
}

// taskRuntimeMcpOverlay opens a task's per-run MCP overlay.
func (h *Handler) taskRuntimeMcpOverlay(task db.AgentTaskQueue, workspaceID pgtype.UUID) (json.RawMessage, error) {
	raw, err := h.AgentSecrets.OpenJSON(agentsecret.FieldTaskRuntimeMcpOverlay, workspaceID, task.RuntimeMcpOverlay)
	if err != nil {
		logAgentSecretReadFailure(agentsecret.FieldTaskRuntimeMcpOverlay, task.ID, err)
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// sealShareLinkCode returns the (code, code_sealed) pair to store.
func (h *Handler) sealShareLinkCode(workspaceID pgtype.UUID, code string) (pgtype.Text, []byte, error) {
	plain, sealed, err := h.AgentSecrets.Write(agentsecret.FieldShareLinkCode, workspaceID, []byte(code), nil)
	return pgtype.Text{String: string(plain), Valid: plain != nil}, sealed, err
}

// shareLinkCode returns the invite code of a listed share link.
func (h *Handler) shareLinkCode(link db.ListShareLinksByWorkspaceRow) (string, error) {
	raw, err := h.AgentSecrets.Read(agentsecret.FieldShareLinkCode, link.WorkspaceID, []byte(link.Code.String), link.CodeSealed)
	if err != nil {
		logAgentSecretReadFailure(agentsecret.FieldShareLinkCode, link.ID, err)
		return "", err
	}
	return string(raw), nil
}
