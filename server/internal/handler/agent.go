package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/logger"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

// Mirrors AGENT_DESCRIPTION_MAX_LENGTH in packages/core/agents/constants.ts
// and the agent_description_length CHECK constraint in migration 060. Counted
// in unicode code points (utf8.RuneCountInString), matching Postgres
// char_length and the front-end's String.prototype.length-with-counter UX.
const maxAgentDescriptionLength = 255

const (
	maxAgentConversationStarters      = 3
	maxAgentConversationStarterLabel  = 80
	maxAgentConversationStarterLength = 4000
)

type AgentConversationStarter struct {
	Label  string `json:"label"`
	Prompt string `json:"prompt"`
}

type AgentResponse struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	// RuntimeID is the empty string when the agent is unbound — it kept its
	// configuration and history when its runtime was deleted, and needs a new
	// runtime before it can run again (MUL-5559). The wire type stays a string
	// so installed clients keep parsing; RuntimeBound is the explicit signal.
	RuntimeID string `json:"runtime_id"`
	CLI       string `json:"cli,omitempty"`
	// RuntimeBound is false exactly when the agent has no runtime. UI should
	// branch on this rather than on RuntimeID being falsy, and must not confuse
	// it with a bound-but-offline runtime (a different user story: reconnect the
	// machine vs. pick a new one).
	RuntimeBound         bool                       `json:"runtime_bound"`
	ShareRuntime         bool                       `json:"share_runtime"`
	RuntimeConfigSummary *AgentRuntimeConfigSummary `json:"runtime_config_summary,omitempty"`
	// RuntimeAvailability is the coarse liveness projection for a runtime that
	// may be hidden from the caller's runtime list. It deliberately carries no
	// timestamp, device, owner, configuration, or credential fields; clients
	// use it only when the full runtime row is unavailable.
	RuntimeAvailability string `json:"runtime_availability,omitempty"`
	Name                string `json:"name"`
	Description         string `json:"description"`
	// Instructions is what this agent's owner wrote. For a system agent it
	// holds only the workspace's own notes — the product half lives in
	// SystemInstructions and is never stored on the row.
	Instructions string `json:"instructions"`
	// ConversationStarters are optional, agent-specific first-turn suggestions. An
	// empty list tells clients to render their localized fallback prompts.
	ConversationStarters []AgentConversationStarter `json:"conversation_starters"`
	// SystemKey identifies a product-defined agent (e.g. "mika"). Empty for
	// every user- or template-created agent. The UI keys "this is maintained
	// by Multica" off this rather than off the display name, which owners may
	// change.
	SystemKey string `json:"system_key,omitempty"`
	// SystemInstructions is the read-only product half of a system agent's
	// prompt, filled from the server binary. Empty for ordinary agents.
	SystemInstructions string          `json:"system_instructions,omitempty"`
	AvatarURL          *string         `json:"avatar_url"`
	RuntimeMode        string          `json:"runtime_mode"`
	RuntimeConfig      any             `json:"runtime_config"`
	CustomArgs         []string        `json:"custom_args"`
	McpConfig          json.RawMessage `json:"mcp_config"`
	// custom_env is intentionally NOT serialized on agent resources. The
	// agent_list/get/create/update/archive/restore responses and WS events
	// only expose coarse metadata (has_custom_env, custom_env_key_count) so
	// the UI can show "N variables configured" without dragging secrets
	// across the API surface. Reading values requires the dedicated, audited
	// `GET /api/agents/{id}/env` endpoint; writing requires `PUT` to the
	// same path. agent-actor tokens are denied there. See MUL-2600.
	HasCustomEnv      bool `json:"has_custom_env"`
	CustomEnvKeyCount int  `json:"custom_env_key_count"`
	McpConfigRedacted bool `json:"mcp_config_redacted"`
	// CustomArgsRedacted reports that credential values in custom_args were
	// replaced by "****" for this caller (same gate as mcp_config).
	CustomArgsRedacted bool   `json:"custom_args_redacted,omitempty"`
	Visibility         string `json:"visibility"`
	// PermissionMode is the invocation-permission mode (MUL-3963):
	// "private" (owner only) or "public_to" (allow-list in InvocationTargets).
	// Replaces Visibility as the authorization source; Visibility is kept as a
	// derived legacy field so old clients never see a permission widening.
	PermissionMode string `json:"permission_mode"`
	// InvocationTargets is the allow-list for a public_to agent. Empty for
	// private agents. Only populated on the detail / list / create / update
	// responses that load it; broadcast payloads leave it empty.
	InvocationTargets  []AgentInvocationTargetDTO `json:"invocation_targets"`
	Status             string                     `json:"status"`
	MaxConcurrentTasks int32                      `json:"max_concurrent_tasks"`
	Model              string                     `json:"model"`
	// ThinkingLevel is the runtime-native reasoning/effort token persisted
	// for this agent (empty = use runtime default). The picker is per-runtime
	// per-model; the API never normalizes across providers. See MUL-2339.
	ThinkingLevel string `json:"thinking_level"`
	// ServiceTier is the runtime-native Codex execution tier persisted for
	// this agent (empty = inherit local Codex configuration).
	ServiceTier string `json:"service_tier"`
	// ComposioToolkitAllowlist is the subset of Composio toolkit slugs this
	// agent is allowed to mount as MCP at task dispatch — for ANY run that
	// passes the agent's invocation permission, using the agent OWNER's
	// Composio connection (MUL-3963; no longer gated on originator == owner).
	// NULL or empty = no overlay. Like mcp_config, this is
	// owner-only data: the slugs themselves are not secret, but the
	// "this is what {agent owner} is willing to surface" view is — surfacing
	// it cross-account is privacy-confusing UX and would let workspace
	// members infer another member's integration footprint. Redacted to
	// `nil` + `composio_toolkit_allowlist_redacted=true` for non-owners,
	// mirroring the existing mcp_config redaction contract.
	ComposioToolkitAllowlist         []string `json:"composio_toolkit_allowlist,omitempty"`
	ComposioToolkitAllowlistRedacted bool     `json:"composio_toolkit_allowlist_redacted,omitempty"`
	// ToolDetailsVisibility is who can read the inputs and outputs of the
	// agent's tool calls in its run logs: "everyone" who can see the run, or
	// "restricted" to the agent's owner and workspace owners/admins.
	ToolDetailsVisibility string                 `json:"tool_details_visibility"`
	OwnerID               *string                `json:"owner_id"`
	Skills                []AgentSkillSummary    `json:"skills"`
	DisabledRuntimeSkills []DisabledRuntimeSkill `json:"disabled_runtime_skills"`
	CreatedAt             string                 `json:"created_at"`
	UpdatedAt             string                 `json:"updated_at"`
	ArchivedAt            *string                `json:"archived_at"`
	ArchivedBy            *string                `json:"archived_by"`
}

// runtimeConfigGatewayTokenMask is the placeholder the API substitutes for
// any non-empty `runtime_config.gateway.token` (openclaw gateway mode, issue
// #3260). The token is a bearer credential; surfacing the real value through
// GET responses would let anyone with read access to the agent dump the
// gateway secret. The mask is a sentinel — when the UI later PATCHes the
// agent and submits the same mask verbatim under that field, the update
// handler restores the persisted token instead of overwriting it.
const runtimeConfigGatewayTokenMask = "***"

func (h *Handler) agentToResponse(a db.Agent) AgentResponse {
	var rc any
	if a.RuntimeConfig != nil {
		json.Unmarshal(a.RuntimeConfig, &rc)
	}
	if rc == nil {
		rc = map[string]any{}
	}
	maskGatewayToken(rc)

	// Compute env metadata WITHOUT exposing the values. We unmarshal here
	// only to count keys; the map never reaches the response. A coarse
	// has_custom_env / key_count is what the UI gets — to read the values
	// the caller must hit GET /api/agents/{id}/env (agent owner or
	// workspace owner/admin, audited).
	// A sealed value that cannot be opened renders as absent (already logged
	// without its contents) rather than failing every list that includes it.
	envKeyCount := 0
	if customEnv, err := h.agentCustomEnv(a); err == nil {
		envKeyCount = len(customEnv)
	}
	customArgs, err := h.agentCustomArgs(a)
	if err != nil {
		customArgs = []string{}
	}
	mcpConfig, _ := h.agentMcpConfig(a)

	conversationStarters := []AgentConversationStarter{}
	if len(a.ConversationStarters) > 0 {
		if err := json.Unmarshal(a.ConversationStarters, &conversationStarters); err != nil {
			slog.Warn("failed to unmarshal agent conversation_starters", "agent_id", uuidToString(a.ID), "error", err)
			conversationStarters = []AgentConversationStarter{}
		}
	}

	// composio_toolkit_allowlist: the column is stored as TEXT[] and arrives
	// here as a []string (sqlc). NULL and `{}` both serialize as nil through
	// the postgres driver — both correctly mean "no toolkits", but the API
	// surface keeps them distinguishable from "owner has not opened the
	// integration yet" only via the trio (slice nil / slice empty / slice
	// non-empty). We hand the slice through verbatim so the redaction +
	// owner-only gate below can decide.
	composioAllowlist := a.ComposioToolkitAllowlist

	return AgentResponse{
		ID:                       uuidToString(a.ID),
		WorkspaceID:              uuidToString(a.WorkspaceID),
		RuntimeID:                uuidToString(a.RuntimeID),
		RuntimeBound:             service.AgentHasRuntimeBinding(a),
		ShareRuntime:             a.ShareRuntime,
		CLI:                      service.RecommendedCLI(a),
		Name:                     a.Name,
		Description:              a.Description,
		Instructions:             a.Instructions,
		ConversationStarters:     conversationStarters,
		SystemKey:                a.SystemKey.String,
		SystemInstructions:       systemInstructionsFor(a),
		AvatarURL:                h.resolveAvatarURLPtr(textToPtr(a.AvatarUrl)),
		RuntimeMode:              a.RuntimeMode,
		RuntimeConfig:            rc,
		CustomArgs:               customArgs,
		McpConfig:                mcpConfig,
		HasCustomEnv:             envKeyCount > 0,
		CustomEnvKeyCount:        envKeyCount,
		Visibility:               a.Visibility,
		PermissionMode:           a.PermissionMode,
		InvocationTargets:        []AgentInvocationTargetDTO{},
		Status:                   a.Status,
		MaxConcurrentTasks:       a.MaxConcurrentTasks,
		Model:                    a.Model.String,
		ThinkingLevel:            a.ThinkingLevel.String,
		ServiceTier:              a.ServiceTier.String,
		ComposioToolkitAllowlist: composioAllowlist,
		ToolDetailsVisibility:    a.ToolDetailsVisibility,
		OwnerID:                  uuidToPtr(a.OwnerID),
		Skills:                   []AgentSkillSummary{},
		DisabledRuntimeSkills:    decodeDisabledRuntimeSkills(a.DisabledRuntimeSkills),
		CreatedAt:                timestampToString(a.CreatedAt),
		UpdatedAt:                timestampToString(a.UpdatedAt),
		ArchivedAt:               timestampToPtr(a.ArchivedAt),
		ArchivedBy:               uuidToPtr(a.ArchivedBy),
	}
}

// maskGatewayToken replaces runtime_config.gateway.token with the public
// mask sentinel when a non-empty value is present. No-op for any other
// shape so non-openclaw / non-gateway agents pass through untouched.
func maskGatewayToken(rc any) {
	root, ok := rc.(map[string]any)
	if !ok {
		return
	}
	gw, ok := root["gateway"].(map[string]any)
	if !ok {
		return
	}
	tok, _ := gw["token"].(string)
	if tok == "" {
		return
	}
	gw["token"] = runtimeConfigGatewayTokenMask
}

// preserveMaskedGatewayToken substitutes the previously persisted gateway
// token back into an incoming runtime_config when the request submitted the
// public mask sentinel under `gateway.token`. Without this the next PATCH
// after a GET would round-trip the masked sentinel into the database and
// silently destroy the real secret. The previous value is taken from the
// agent row the handler has just loaded for ownership / scoping checks.
func preserveMaskedGatewayToken(incoming any, persistedRuntimeConfig []byte) {
	root, ok := incoming.(map[string]any)
	if !ok {
		return
	}
	gw, ok := root["gateway"].(map[string]any)
	if !ok {
		return
	}
	tok, _ := gw["token"].(string)
	if tok != runtimeConfigGatewayTokenMask {
		return
	}
	// The incoming token is the mask — fish the real one out of the row.
	var prev struct {
		Gateway struct {
			Token string `json:"token"`
		} `json:"gateway"`
	}
	if len(persistedRuntimeConfig) == 0 {
		// No prior token to keep; the field becomes effectively empty.
		delete(gw, "token")
		return
	}
	if err := json.Unmarshal(persistedRuntimeConfig, &prev); err != nil || prev.Gateway.Token == "" {
		delete(gw, "token")
		return
	}
	gw["token"] = prev.Gateway.Token
}

// openclawModelOverride reads the agent's persistent underlying-model override
// from runtime_config. Every claim snapshots the current setting until it is
// changed or cleared. Absent, malformed, or whitespace-only values return "".
func openclawModelOverride(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var rc struct {
		ModelOverride string `json:"model_override"`
	}
	if err := json.Unmarshal(trimmed, &rc); err != nil {
		return ""
	}
	return strings.TrimSpace(rc.ModelOverride)
}

// runtimeBriefConfigKey is the runtime_config key that selects an agent's
// runtime brief. The daemon reads it in
// server/internal/daemon/runtime_brief_mode.go.
const runtimeBriefConfigKey = "runtime_brief"

// withoutRuntimeBrief returns runtime_config without the runtime brief choice,
// for a claim made while the minimal_runtime_brief flag is off. Every other
// key is forwarded as stored, and a payload left empty is omitted like any
// empty runtime_config. The key is matched without regard to case because the
// daemon's decoder matches it that way.
func withoutRuntimeBrief(raw json.RawMessage) json.RawMessage {
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cfg); err != nil {
		// Not an object, so the daemon cannot read the key from it either.
		return raw
	}
	found := false
	for key := range cfg {
		if strings.EqualFold(key, runtimeBriefConfigKey) {
			delete(cfg, key)
			found = true
		}
	}
	if !found {
		return raw
	}
	if len(cfg) == 0 {
		return nil
	}
	out, err := json.Marshal(cfg)
	if err != nil {
		return raw
	}
	return out
}

// RepoData holds repository information included in claim responses so the
// daemon can set up worktrees for each workspace repo.
type RepoData struct {
	URL         string   `json:"url"`
	Description string   `json:"description,omitempty"`
	Ref         string   `json:"ref,omitempty"`
	SparsePaths []string `json:"sparse_paths,omitempty"`
}

// ProjectResourceData is the wire shape for a project resource included in a
// claim response. The daemon reads this list and writes it into the agent's
// working directory so skills/agents can discover project-scoped context.
//
// resource_ref is type-specific JSON; the daemon doesn't interpret it beyond
// well-known fields like url for github_repo. New types can be added without
// changing this struct.
type ProjectResourceData struct {
	ID           string          `json:"id"`
	ResourceType string          `json:"resource_type"`
	ResourceRef  json.RawMessage `json:"resource_ref"`
	Label        string          `json:"label,omitempty"`
}

// ConnectedAppData keeps the daemon-claim wire field local to handler types
// while sharing the canonical JSON shape with the runtime app metadata package.
type ConnectedAppData = runtimeapps.ConnectedApp

// taskIssueStatusCap bounds the custom statuses a claim payload carries. A
// defensive ceiling, not a product limit: a real catalog holds a handful of
// entries, and the brief must not grow without bound on a workspace that
// scripted hundreds. Overflow is reported via IssueStatusesOmitted so the
// brief can disclose the truncation.
const taskIssueStatusCap = 30

// TaskIssueStatusData is one active CUSTOM workspace status on the claim wire
// (MUL-6460). Only the fields an agent needs to choose and write the status
// travel: key is the CLI argument, name is what users call it in instructions,
// category uses the legacy wire enum for installed daemons (presentation only,
// not inherited platform behavior), and description is the
// admin's "when to use me" guidance — the disambiguator when a category holds
// more than one status. Color/position/id stay off the wire: they carry no
// behavioral meaning for an agent, and the server already emits entries in
// catalog order (category rank, then position, then key).
type TaskIssueStatusData struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description,omitempty"`
	ParksAgent  bool   `json:"parks_agent,omitempty"`
}

// TaskProjectWorkflowData is the workflow of the project a task's issue
// belongs to (MUL-7420), sent only when that workflow says more than the
// runtime's status rules: a named workflow, or a Default that hands off.
// Brief is the server-rendered text (issueworkflow.Brief); the daemon puts it
// in the per-turn prompt, never in the cached runtime brief.
type TaskProjectWorkflowData struct {
	Brief string `json:"brief"`
	// StatusMap marks a status-map brief, which the daemon pairs with the
	// status-map rules; without it the brief lists per-step commands.
	StatusMap bool `json:"status_map,omitempty"`
	// stepMoved selects the server-side leader briefing without changing the wire.
	stepMoved bool
}

// ClaimParentIssue points a sub-issue's run at its parent issue, where the
// discussion that produced the sub-issue lives. Identifier is empty when the
// workspace prefix could not be loaded; the daemon then names the parent by ID.
type ClaimParentIssue struct {
	ID         string `json:"id"`
	Identifier string `json:"identifier,omitempty"`
	Title      string `json:"title"`
	Status     string `json:"status"`
}

// TaskCancellationActor is the point-in-time actor snapshot attached to a
// cancelled run. Type stays open for forward compatibility; current producers
// emit member, agent, or system.
type TaskCancellationActor struct {
	Type string `json:"type"`
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

type AgentTaskResponse struct {
	// Internal receipt data from the same comment rows used to build the payload.
	deliveredCommentRevisions map[string]int64
	// Restricted marks a run on an issue in a private project the caller
	// cannot see (MUL-8472): only identity, status, timing and usage remain.
	Restricted bool `json:"restricted,omitempty"`

	// NeedsVerificationFrom is the user whose two-step verification this run
	// waits for (status "deferred"); empty when it waits for none.
	NeedsVerificationFrom string `json:"needs_verification_from,omitempty"`

	StartClaimSupported      bool                   `json:"start_claim_supported,omitempty"`
	CancelledByCommentChange bool                   `json:"cancelled_by_comment_change,omitempty"`
	ReassignedToTaskID       string                 `json:"reassigned_to_task_id,omitempty"`
	ReassignedToAgentID      string                 `json:"reassigned_to_agent_id,omitempty"`
	CancelledBy              *TaskCancellationActor `json:"cancelled_by,omitempty"`

	ID                    string                     `json:"id"`
	AgentID               string                     `json:"agent_id"`
	RuntimeID             string                     `json:"runtime_id"`
	RuntimeOwnerID        string                     `json:"runtime_owner_id,omitempty"`
	RuntimeProvider       string                     `json:"runtime_provider,omitempty"`
	ExecutionMemberUserID string                     `json:"execution_member_user_id,omitempty"`
	EffectiveModel        string                     `json:"effective_model,omitempty"`
	RuntimeConfigHint *service.RuntimeConfigHint `json:"runtime_config_hint,omitempty"`

	IssueID              string                 `json:"issue_id"`
	WorkspaceID          string                 `json:"workspace_id"`
	WorkspaceSlug        string                 `json:"workspace_slug,omitempty"`
	IssueIdentifier      string                 `json:"issue_identifier,omitempty"`
	IssueTitle           string                 `json:"issue_title,omitempty"`
	RemoteMCPConnections []remotemcp.Connection `json:"remote_mcp_connections,omitempty"`
	// PluginHookTools are the workspace's agent-trigger plugin hooks, which the
	// daemon renders as MCP tools for this task. Resolved at claim time so
	// disabling or uninstalling a plugin takes effect on the next task rather
	// than whenever a daemon happens to restart.
	PluginHookTools []service.PluginHookTool `json:"plugin_hook_tools,omitempty"`
	// RemoteMCPDaemonToken is a short-lived, workspace-and-daemon scoped
	// credential used only by the local daemon's write-only Remote MCP broker.
	// It is never injected into the agent process.
	RemoteMCPDaemonToken string `json:"remote_mcp_daemon_token,omitempty"`
	// WorkspaceContext is the workspace-level system prompt set in workspace
	// settings (`workspace.context` DB column). Injected into the agent brief
	// as `## Workspace Context` so every agent running in this workspace —
	// regardless of issue / chat / autopilot / quick-create — sees the same
	// shared context. Empty when the workspace owner hasn't set it.
	WorkspaceContext string `json:"workspace_context,omitempty"`
	// IssueStatuses is the workspace's ACTIVE CUSTOM status catalog (MUL-6460),
	// injected into the agent brief so agents can see and use statuses beyond
	// the seven built-ins. Built-ins are omitted: their keys, names, and
	// semantics are locked (is_system rows cannot be renamed or archived), so
	// the daemon already knows them. Empty for a workspace with no custom
	// statuses — the daemon then renders the brief exactly as before, keeping
	// existing deployments byte-identical. Capped at taskIssueStatusCap
	// entries; IssueStatusesOmitted carries the overflow count.
	IssueStatuses []TaskIssueStatusData `json:"issue_statuses,omitempty"`
	// IssueStatusesOmitted is how many active custom statuses were dropped by
	// the cap, so the brief can say the list is incomplete instead of
	// presenting a truncated catalog as the whole one.
	IssueStatusesOmitted int `json:"issue_statuses_omitted,omitempty"`
	// ParkedStatusKeys lists active status keys in this workspace configured
	// with parks_agent=true (MUL-11419). Non-nil empty slice means no status
	// parks agents (e.g. new workspaces where backlog auto-starts); nil means
	// an older server that did not send this field (legacy backlog parking).
	ParkedStatusKeys *[]string `json:"parked_status_keys,omitempty"`
	// ProjectWorkflow is the issue's project workflow, when it has one other
	// than the Default (MUL-7420). Absent keeps the brief unchanged.
	ProjectWorkflow       *TaskProjectWorkflowData `json:"project_workflow,omitempty"`
	ThreadName            string                   `json:"thread_name,omitempty"` // semantic title for provider-native session/thread history
	Status                string                   `json:"status"`
	Priority              int32                    `json:"priority"`
	DispatchedAt          *string                  `json:"dispatched_at"`
	StartedAt             *string                  `json:"started_at"`
	CompletedAt           *string                  `json:"completed_at"`
	TranscriptPurgedAt    *string                  `json:"transcript_purged_at,omitempty"`
	TranscriptPurgedBy    string                   `json:"transcript_purged_by,omitempty"`
	Result                any                      `json:"result"`
	Error                 *string                  `json:"error"`
	FailureReason         string                   `json:"failure_reason,omitempty"` // see TaskService.MaybeRetryFailedTask
	Attempt               int32                    `json:"attempt"`
	MaxAttempts           int32                    `json:"max_attempts"`
	ParentTaskID          *string                  `json:"parent_task_id,omitempty"`
	IsLeaderTask          bool                     `json:"is_leader_task,omitempty"`
	LeaderRoleResolved    bool                     `json:"leader_role_resolved,omitempty"`    // claim-only capability, always true here: IsLeaderTask/SquadID authoritatively answer "is this a leader run", so the daemon must not infer the role from briefing text. Servers predating it make no such promise — before #4951 they sent no is_leader_task at all, after it they sent the flag without guaranteeing a briefing — so a daemon seeing no capability keeps the legacy inference. Never rendered into a prompt; see daemon.taskIsSquadLeader (MUL-5811). Mirror field: internal/daemon/types.go, same JSON name
	DocsEnabled           bool                     `json:"docs_enabled,omitempty"`            // always true: this server serves Docs. The daemon writes the `multica doc` and mention://doc lines into the agent brief only when true, so agents of an older server that gated Docs are not pointed at an API that answers 403. Mirror field: internal/daemon/types.go, same JSON name
	AgentQuestionsEnabled bool                     `json:"agent_questions_enabled,omitempty"` // always true: the agent can ask a structured question with `multica issue question ask` (MUL-7067). The daemon writes that guidance into the brief only when true, so agents of an older server are never pointed at a request it would reject. Mirror field: internal/daemon/types.go, same JSON name
	ReplyActionsEnabled   bool                     `json:"reply_actions_enabled,omitempty"`   // always true: the agent can attach built-in one-click actions via `multica issue comment add --action` (MUL-11939). Mirror field: internal/daemon/types.go, same JSON name
	Agent                 *TaskAgentData           `json:"agent,omitempty"`
	ConnectedApps         []ConnectedAppData       `json:"connected_apps,omitempty"` // daemon-claim only: per-run app capabilities mounted through runtime MCP overlays
	// AppsGatewayToken is minted at claim time only when a connected CLI app
	// (Provider == "multica_cli") needs a daemon-managed local auth sidecar.
	AppsGatewayToken        string                `json:"apps_gateway_token,omitempty"`
	Repos                   []RepoData            `json:"repos,omitempty"`
	ProjectID               string                `json:"project_id,omitempty"`          // issue's project, when present
	ProjectTitle            string                `json:"project_title,omitempty"`       // for surfacing in agent context
	ProjectDescription      string                `json:"project_description,omitempty"` // durable project-level context injected into the brief
	ProjectArchived         bool                  `json:"project_archived,omitempty"`    // project is archived: the brief tells the agent not to file new issues into it
	ProjectResources        []ProjectResourceData `json:"project_resources,omitempty"`   // resources attached to the project
	CreatedAt               string                `json:"created_at"`
	PriorSessionID          string                `json:"prior_session_id,omitempty"` // session ID from a previous task on same issue
	IsProjectMainChat       bool                  `json:"is_project_main_chat,omitempty"`
	ProjectChatMemberLocale string                `json:"project_chat_member_locale,omitempty"` // saved UI locale of this private project chat's member; optional and ignored by installed daemons
	PriorWorkDir            string                `json:"prior_work_dir,omitempty"`             // work_dir from a previous task on same issue
	// ModelOverride snapshots the agent's persistent OpenClaw model override at
	// claim time. Later config edits affect subsequent claims, not this payload.
	// Mirrors internal/daemon/types.go with the same JSON name; empty for other
	// providers.
	ModelOverride string `json:"model_override,omitempty"`
	// PriorSessionResumeUnavailable is set when a more recent Codex session was
	// withheld because its rollout was missing (MUL-5305); PriorSessionID (if
	// any) is then an older fallback, and the daemon surfaces the continuity gap
	// in the brief even when that older session resumes cleanly. It is also set
	// when an automatic retry continues in its parent's workdir under a fresh
	// session (MUL-7034). omitempty keeps it off the wire for the common
	// (no-gap) case and for old daemons.
	PriorSessionResumeUnavailable bool   `json:"prior_session_resume_unavailable,omitempty"`
	WorkDir                       string `json:"work_dir,omitempty"` // local working directory pinned for this task; populated once the daemon reports it
	// RelativeWorkDir is a privacy-safe display form of WorkDir intended for
	// the UI. For standard tasks it strips the daemon's workspaces root while
	// preserving either the legacy or readable workspace/task segments; for local_directory
	// tasks the absolute path lives outside the envRoot layout, so we strip
	// recognised home-directory prefixes (`/Users/<name>/`, `/home/<name>/`,
	// `<drive>:/Users/<name>/`) and otherwise fall back to the basename so
	// the field never carries the user's home dir or account name. Empty
	// when WorkDir is empty, or when stripping leaves nothing. See
	// relativeWorkDir() for the full rules. Older clients can still read
	// WorkDir directly; newer UIs should prefer RelativeWorkDir.
	RelativeWorkDir string `json:"relative_work_dir,omitempty"`
	// DurableWorkDir is the daemon-confirmed directory that remains usable
	// after a disposable task worktree has been finalized and removed. It is a
	// point-in-time task snapshot and does not follow later resource edits.
	DurableWorkDir string `json:"durable_work_dir,omitempty"`
	// RelativeDurableWorkDir is the privacy-safe display form. The absolute
	// value is retained for explicit clipboard actions only.
	RelativeDurableWorkDir string `json:"relative_durable_work_dir,omitempty"`
	// BranchName is the git branch this run delivered its work on, set only by
	// worktree-mode local_directory tasks. Unlike WorkDir it is safe to show
	// verbatim: it is a ref inside the user's own repo, not a filesystem path.
	// Populated on both terminal paths — a failed run can still have committed
	// partial work, and that is when the pointer matters most.
	BranchName            string                 `json:"branch_name,omitempty"`
	TriggerCommentID      *string                `json:"trigger_comment_id,omitempty"`    // comment that triggered this task
	CoalescedCommentIDs   []string               `json:"coalesced_comment_ids,omitempty"` // MUL-4195: earlier comments folded into this run when it had not yet started, so a single run still covers every deliberate comment; trigger_comment_id is the newest. Surfaced so the UI can show which comments a run covered. omitempty so old clients ignore it
	CoalescedComments     []CoalescedCommentData `json:"coalesced_comments,omitempty"`    // MUL-4195: full detail (thread_id/author/created_at/content) of the folded comments, so the daemon prompt can address each without assuming they share the triggering thread. omitempty so old clients ignore it
	DeliveredCommentIDs   []string               `json:"delivered_comment_ids"`           // always present: [] is an authoritative empty receipt, while field absence identifies responses from legacy servers
	SupplementCapability  string                 `json:"supplement_capability,omitempty"`
	SupplementCommentIDs  []string               `json:"supplement_comment_ids,omitempty"`
	CanSupplement         bool                   `json:"can_supplement,omitempty"`
	TriggerThreadID       string                 `json:"trigger_thread_id,omitempty"`       // root comment ID for the triggering thread
	TriggerReplyOverride  bool                   `json:"trigger_reply_override,omitempty"`  // when true, the daemon routes replies to TriggerReplyParentID (or top-level when empty) instead of nesting under TriggerCommentID
	TriggerReplyParentID  string                 `json:"trigger_reply_parent_id,omitempty"` // explicit --parent target when TriggerReplyOverride is true; empty means post a top-level comment
	TriggerCommentContent string                 `json:"trigger_comment_content,omitempty"` // content of the triggering comment
	TriggerSummary        *string                `json:"trigger_summary,omitempty"`         // canonical short description snapshot — comment text / autopilot title — taken at task creation; survives source edits/deletes
	TriggerAuthorType     string                 `json:"trigger_author_type,omitempty"`     // "agent" or "member" — author kind of the triggering comment
	TriggerAuthorName     string                 `json:"trigger_author_name,omitempty"`     // display name of the triggering comment author
	NewCommentCount       int                    `json:"new_comment_count,omitempty"`       // ISSUE-WIDE comments since this agent's last run — every thread, not just the triggering one (CountNewCommentsSince); excludes the injected trigger and the agent's own comments; omitempty so old daemons ignore it
	NewCommentsSince      string                 `json:"new_comments_since,omitempty"`      // RFC3339 anchor (last run's started_at) the count is measured from; omitempty so old daemons ignore it. Suppressed with the count when the delta is zero — NewCommentsDeltaKnown, not this field, is what says the server looked

	ProcessCleanupCapability string `json:"process_cleanup_capability,omitempty"`

	// StartProgressPublished is set only on the start response. It tells the
	// daemon that the server published the run's start milestone, so the daemon
	// must not report it. Absent on older servers, which rely on that report.
	StartProgressPublished bool `json:"start_progress_published,omitempty"`

	// MUL-8218: set only when the trigger comment was edited AFTER the run
	// whose session this claim resumes had started, so that session's history
	// may still hold an earlier version of the text. EditedAt is RFC3339;
	// Revision is the comment's current revision. omitempty so old daemons
	// ignore both.
	TriggerCommentEditedAt string `json:"trigger_comment_edited_at,omitempty"`
	TriggerCommentRevision int64  `json:"trigger_comment_revision,omitempty"`
	// NewCommentsDeltaKnown reports that the issue-wide delta above was
	// actually COMPUTED this claim — both the anchor lookup and the count
	// query succeeded. Without it, NewCommentCount == 0 is ambiguous: a true
	// zero, a failed anchor read, a failed count read, a cold start with no
	// prior run, and an old server that never sends these fields all produce
	// the same zero. Only the first of those answers "has anything else been
	// said on this issue", so only the first may waive the workflow's comment
	// scan. Absent on old servers, which is the safe reading (MUL-6984).
	NewCommentsDeltaKnown bool `json:"new_comments_delta_known,omitempty"`
	// IssueStateDeltaKnown is the same contract as NewCommentsDeltaKnown, for
	// the ISSUE record rather than its comments: the server compared this
	// claim's title / description against the
	// snapshot taken when this agent last ran on this issue, and both the
	// lookup and the decode succeeded. Absent means NOT compared — a cold
	// start, no prior snapshot, a read error, a shape-version mismatch, or an
	// old server — and a daemon must then keep telling the agent to read the
	// issue. An empty IssueChangedFields is only "unchanged" alongside this
	// flag; on its own it is indistinguishable from "nobody looked" (MUL-7344).
	IssueStateDeltaKnown bool     `json:"issue_state_delta_known,omitempty"`
	IssueChangedFields   []string `json:"issue_changed_fields,omitempty"` // subset of title,description in that order; empty alongside IssueStateDeltaKnown means unchanged. Fields outside that set (status, assignee, priority, labels, parent, due date, stage, project, metadata) are NOT compared and must never be reported as checked. Status and assignee are out because IssueStatus / IssueAssigneeType / IssueAssigneeID ship their current values on every claim, so no comparison is needed to learn them; priority is out because it does not change what the agent does
	IssueStatus          string   `json:"issue_status,omitempty"`         // the issue's status key at claim time. Sent whether or not the delta is known: the agent needs it to decide workflow step 3 ("already in progress?") without a read
	IssueAssigneeType    string   `json:"issue_assignee_type,omitempty"`  // "agent", "member" or "squad" at claim time; empty when unassigned. With IssueAssigneeID, lets the agent tell "mine" from "someone else's" without a read
	IssueAssigneeID      string   `json:"issue_assignee_id,omitempty"`    // assignee UUID at claim time; empty when unassigned
	// FirstTurnIssue answers workflow steps 1 and 2 for a run that starts
	// cold on an issue (MUL-11514): it is the issue record as this run's agent
	// would read it with `multica issue get <id> --compact --output json`, and
	// it is sent only when the issue has no comments at all, so its presence
	// is also the comment scan's (empty) answer. Absent whenever either could
	// not be established; the daemon then hands over the reads as before.
	// Claimed only by daemons advertising first-turn-issue-v1.
	FirstTurnIssue           json.RawMessage      `json:"first_turn_issue,omitempty"`
	ChatSessionID            string               `json:"chat_session_id,omitempty"`             // non-empty for chat tasks
	ChatChannelType          string               `json:"chat_channel_type,omitempty"`           // "slack" when the chat session is backed by an IM channel; empty for a web-only chat. Makes the agent channel-aware (read history from the channel, not Multica)
	ChatChannelDeliversFiles bool                 `json:"chat_channel_delivers_files,omitempty"` // server capability: THIS deployment can put a file the agent produced into THIS conversation — the adapter goes back for the bound attachment AND object storage exists to go back to. Absent/false on a server predating it, which is the safe reading: the agent is told to describe its file in words. Never inferred daemon-side from chat_channel_type; see handler.Handler.channelDeliversFiles
	ChatType                 string               `json:"chat_type,omitempty"`                   // channel_chat_session_binding.chat_type — "group" for a shared room, "p2p" for a 1:1 with the bot. Lets the per-turn prompt tell the agent who else can read its replies; empty for a web-only chat
	ChatNoticeLocale         string               `json:"chat_notice_locale,omitempty"`          // locale for bridge-generated delivery notices; optional and ignored by installed daemons
	ChatSource               *protocol.ChatSource `json:"chat_source,omitempty"`
	ChatInThread             bool                 `json:"chat_in_thread,omitempty"`              // true when the latest @mention was a thread reply; tells the agent to start with `multica chat thread` vs `multica chat history`
	ChatMessage              string               `json:"chat_message,omitempty"`                // user message for chat tasks
	ChatSkillMessage         *string              `json:"chat_skill_message,omitempty"`          // verified member-authored input eligible for explicit skill selection
	ChatResumeMessage        *string              `json:"chat_resume_message,omitempty"`         // excludes guidance already delivered to the resumed session
	ChatMessageAttachments   []ChatAttachmentMeta `json:"chat_message_attachments,omitempty"`    // attachments on the user message — agent calls `multica attachment download <id>` per entry
	ChatIntro                bool                 `json:"chat_intro,omitempty"`                  // legacy compatibility for historical is_agent_intro sessions; new agent creation no longer creates these chats
	AutopilotRunID           string               `json:"autopilot_run_id,omitempty"`            // non-empty for autopilot-spawned tasks
	AutopilotID              string               `json:"autopilot_id,omitempty"`                // autopilot that spawned this task
	AutopilotTitle           string               `json:"autopilot_title,omitempty"`             // autopilot title used as task context
	AutopilotDescription     string               `json:"autopilot_description,omitempty"`       // autopilot description used as task prompt
	AutopilotSource          string               `json:"autopilot_source,omitempty"`            // manual, schedule, webhook, or api
	AutopilotTriggerPayload  json.RawMessage      `json:"autopilot_trigger_payload,omitempty"`   // optional trigger payload for webhook/api runs
	DocID                    string               `json:"doc_id,omitempty"`                      // doc discussion runs (MUL-9933): the doc
	DocThreadID              string               `json:"doc_thread_id,omitempty"`               // the discussion's first comment
	DocCommentID             string               `json:"doc_comment_id,omitempty"`              // the comment that triggered the run
	DocTitle                 string               `json:"doc_title,omitempty"`                   // claim only: the doc's title
	DocThreadQuote           string               `json:"doc_thread_quote,omitempty"`            // claim only: the text the discussion is about
	DocCommentContent        string               `json:"doc_comment_content,omitempty"`         // claim only: the triggering comment
	DocCommentAuthorName     string               `json:"doc_comment_author_name,omitempty"`     // claim only: who wrote it
	QuickCreatePrompt        string               `json:"quick_create_prompt,omitempty"`         // user's natural-language input for quick-create tasks
	QuickCreatePriority      string               `json:"quick_create_priority,omitempty"`       // explicit priority selected in quick-create
	QuickCreateDueDate       string               `json:"quick_create_due_date,omitempty"`       // explicit calendar due date selected in quick-create
	QuickCreateAttachmentIDs []string             `json:"quick_create_attachment_ids,omitempty"` // attachment ids uploaded in the quick-create prompt and bound on issue create
	QuickCreateSourceContext json.RawMessage      `json:"quick_create_source_context,omitempty"` // immutable historical context for source-context quick-create
	WakeupID                 string               `json:"wakeup_id,omitempty"`
	WakeupSystemRule         string               `json:"wakeup_system_rule,omitempty"`      // set when a platform rule (e.g. child_done) started the run
	WakeupJoined             string               `json:"wakeup_joined,omitempty"`           // wakeups that fired while this run waited to start and joined it instead of queuing their own
	HandoffNote              string               `json:"handoff_note,omitempty"`            // legacy assignment handoff instruction retained for installed clients; rendered by the daemon only in the per-turn prompt
	SquadID                  string               `json:"squad_id,omitempty"`                // for quick-create tasks where the picker was a squad; Agent is still the resolved leader
	SquadName                string               `json:"squad_name,omitempty"`              // display name for the picker squad
	ParentIssueID            string               `json:"parent_issue_id,omitempty"`         // for quick-create tasks opened from "Add sub issue" — UUID of the parent issue the new issue should be filed under
	ParentIssueIdentifier    string               `json:"parent_issue_identifier,omitempty"` // human-readable identifier (e.g. MUL-123) of the quick-create parent issue, resolved on claim for prompt context
	// ParentIssue is the parent of the issue this run works on, for issue-bound
	// runs on a sub-issue. Unrelated to ParentIssueID above, which is where a
	// quick-create run must file the issue it is about to create. Omitted when
	// the issue has no parent or the parent cannot be read in this workspace;
	// the daemon then renders no parent block.
	ParentIssue *ClaimParentIssue `json:"parent_issue,omitempty"`
	// RequestingUserName + RequestingUserProfileDescription mirror the user
	// the agent is acting on behalf of (see daemon/types.go). v1 sources them
	// from the runtime owner so they're populated for daemon runtimes and
	// empty otherwise. The daemon emits both into the brief under
	// `## Requesting User`; the heading is skipped entirely when description
	// is empty.
	RequestingUserName               string `json:"requesting_user_name,omitempty"`
	RequestingUserProfileDescription string `json:"requesting_user_profile_description,omitempty"`
	// Initiator* are the existing daemon wire fields for the human whose
	// authority this run uses (originator_user_id). Despite their historical
	// names, they are not necessarily the direct trigger author; that actor is
	// represented by trigger_author_* for comment runs. Empty when no
	// originator exists. The daemon renders this per-turn as ## On Behalf Of;
	// credentials remain scoped to the runtime owner. See MUL-2645, GH-8674.
	InitiatorType  string `json:"initiator_type,omitempty"`  // "member" when an originator exists
	InitiatorID    string `json:"initiator_id,omitempty"`    // originator user UUID
	InitiatorName  string `json:"initiator_name,omitempty"`  // originator display name
	InitiatorEmail string `json:"initiator_email,omitempty"` // originator email
	Kind           string `json:"kind"`                      // source discriminator: "comment" | "autopilot" | "chat" | "quick_create" | "doc_comment" | "direct" — quick-create remains stable after its result issue is linked
	// Attribution is the resolved accountable-human provenance for this run
	// (MUL-4302 §9): the source label + precise flag, the initiator (accountable)
	// and originator refs, the evidence pointer, and lineage. Always present (the
	// pure taskToResponse builds the labels + raw ids); initiator/originator names
	// are hydrated from the global user table only on user-facing surfaces.
	Attribution *TaskAttribution `json:"attribution,omitempty"`
	// Usage is this run's own token consumption, one entry per (provider, model)
	// it used — the same grain `task_usage` stores and the same grain the client
	// prices at. Hydrated on issue execution logs and explicit agent-history
	// accounting requests; normal UI history and daemon claims leave it nil so
	// those payloads do not carry accounting they do not use.
	//
	// nil and [] are both "no usage recorded" and the UI renders an em dash for
	// them — a run that predates usage reporting, or one that died before any
	// model call, genuinely has no number, and showing 0 would assert it was
	// free. omitempty keeps both off the wire.
	Usage []TaskUsageData `json:"usage,omitempty"`
	// AuthToken is the task-scoped `mat_` token the daemon must inject as
	// MULTICA_TOKEN in the agent process environment. The server binds it to
	// this (agent_id, task_id) pair at claim time and treats any request
	// authenticated with it as actor=agent, regardless of headers — so the
	// agent process cannot use it to read another agent's secrets via the
	// env-management endpoint. Claim fails closed when the runtime has no
	// owning user; the daemon must not fall back to its own credential. See
	// MUL-3292.
	AuthToken string `json:"auth_token,omitempty"`

	// ChatFeishuSource is the Feishu ids of the message this task answers,
	// from its frozen delivery. Absent for other surfaces.
	ChatFeishuSource *protocol.FeishuSource `json:"chat_feishu_source,omitempty"`

	// Agent Git identity fields (MUL-10855). RuntimeOwnerID is declared with
	// the runtime fields above. Omitted on legacy payloads and safe
	// for older daemons to ignore.
	RuntimeMode          string `json:"runtime_mode,omitempty"`
	AccountableUserID    string `json:"accountable_user_id,omitempty"`
	InitiatorGitHubLogin string `json:"initiator_github_login,omitempty"`
	InitiatorGitName     string `json:"initiator_git_name,omitempty"`
	InitiatorGitEmail    string `json:"initiator_git_email,omitempty"`
	AgentGitIdentityMode string `json:"agent_git_identity_mode,omitempty"`
	GitHubBotName        string `json:"github_bot_name,omitempty"`
	GitHubBotEmail       string `json:"github_bot_email,omitempty"`
}

// TaskAttribution is the wire shape of a run's accountable-human provenance
// (MUL-4302 §9). Source/Precise/Evidence/lineage come straight from the row (pure);
// Initiator/Originator carry the raw user id always and the display name/email/avatar
// only after hydration on a user-facing surface.
type TaskAttribution struct {
	// Source is the waterfall level that resolved the accountable human:
	// direct_human | delegation | comment_source | rule_owner | owner_fallback |
	// backfill | unattributed. Never blank (a pre-migration NULL renders "unattributed").
	Source string `json:"source"`
	// Precise is false for degraded sources (owner_fallback / backfill / unattributed);
	// the UI marks these distinctly and they count against the coverage metric.
	Precise bool `json:"precise"`
	// Initiator is the accountable human (accountable_user_id). Nil when unattributed.
	Initiator *AttributionUser `json:"initiator,omitempty"`
	// Originator is the authorization human (originator_user_id); nil for autopilot
	// (rule_owner / owner_fallback), where no human authorized the run.
	Originator *AttributionUser `json:"originator,omitempty"`
	// Evidence points at the direct cause of the run so the UI can jump to it.
	Evidence            *TaskEvidence `json:"evidence,omitempty"`
	RuleVersionID       string        `json:"rule_version_id,omitempty"`
	DelegatedFromTaskID string        `json:"delegated_from_task_id,omitempty"`
	RetryOfTaskID       string        `json:"retry_of_task_id,omitempty"`
	RerunOfTaskID       string        `json:"rerun_of_task_id,omitempty"`
	// RequestedAt is when the caller asked for the work an agent handoff, an
	// automatic retry or a wakeup now continues. Only the workspace task snapshot sets it, on the
	// caller's own active runs.
	RequestedAt string `json:"requested_at,omitempty"`
}

// AttributionUser is a departed-member-safe user ref, resolved from the global user
// table. Name/Email/AvatarURL are empty until hydrated.
type AttributionUser struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Email       string `json:"email,omitempty"`
	AvatarURL   string `json:"avatar_url,omitempty"`
	GitHubLogin string `json:"github_login,omitempty"`
	GitName     string `json:"git_name,omitempty"`
	GitEmail    string `json:"git_email,omitempty"`
}

// TaskEvidence is the kind-tagged handle to a run's direct cause (a comment,
// autopilot run, rule version, source task, ...).
type TaskEvidence struct {
	Kind  string `json:"kind"`
	RefID string `json:"ref_id"`
}

// taskAttributionBase builds the pure (no-DB) part of a run's attribution from the
// row: the source label + precise flag, evidence, lineage, and the raw initiator /
// originator user ids. Names are filled later by hydrateTaskAttributions.
func taskAttributionBase(t db.AgentTaskQueue) *TaskAttribution {
	src := attribution.Source(t.OriginatorSource.String)
	attr := &TaskAttribution{
		Source:              src.String(), // empty (pre-migration) → "unattributed"
		Precise:             src.Precise(),
		RuleVersionID:       uuidToString(t.RuleVersionID),
		DelegatedFromTaskID: uuidToString(t.DelegatedFromTaskID),
		RetryOfTaskID:       uuidToString(t.RetryOfTaskID),
		RerunOfTaskID:       uuidToString(t.RerunOfTaskID),
	}
	if t.AccountableUserID.Valid {
		attr.Initiator = &AttributionUser{ID: uuidToString(t.AccountableUserID)}
	}
	if t.OriginatorUserID.Valid {
		attr.Originator = &AttributionUser{ID: uuidToString(t.OriginatorUserID)}
	}
	if t.TriggerEvidenceKind.Valid && t.TriggerEvidenceKind.String != "" {
		attr.Evidence = &TaskEvidence{Kind: t.TriggerEvidenceKind.String, RefID: uuidToString(t.TriggerEvidenceRefID)}
	}
	return attr
}

// hydrateTaskAttributions fills the display name / email / avatar on the initiator
// and originator refs of the given attributions, resolving from the GLOBAL user
// table in one batch (departed-safe, N+1-free). Best-effort: on a lookup failure the
// raw user ids already present are left as-is — names are display sugar, not gating.
func (h *Handler) hydrateTaskAttributions(ctx context.Context, attrs []*TaskAttribution) {
	seen := make(map[string]struct{})
	var ids []pgtype.UUID
	add := func(ref *AttributionUser) {
		if ref == nil || ref.ID == "" {
			return
		}
		if _, ok := seen[ref.ID]; ok {
			return
		}
		if u, err := util.ParseUUID(ref.ID); err == nil {
			seen[ref.ID] = struct{}{}
			ids = append(ids, u)
		}
	}
	for _, a := range attrs {
		if a == nil {
			continue
		}
		add(a.Initiator)
		add(a.Originator)
	}
	if len(ids) == 0 {
		return
	}
	users, err := h.Queries.GetUsersByIDs(ctx, ids)
	if err != nil {
		return
	}
	byID := make(map[string]db.GetUsersByIDsRow, len(users))
	for _, u := range users {
		byID[uuidToString(u.ID)] = u
	}
	fill := func(ref *AttributionUser) {
		if ref == nil {
			return
		}
		if u, ok := byID[ref.ID]; ok {
			ref.Name = u.Name
			ref.Email = u.Email
			if u.AvatarUrl.Valid {
				ref.AvatarURL = h.resolveAvatarURL(u.AvatarUrl.String)
			}
			if u.GithubLogin.Valid {
				ref.GitHubLogin = strings.TrimSpace(u.GithubLogin.String)
			}
			ref.GitName, ref.GitEmail = effectiveUserGitIdentity(u.Name, u.GithubUserID, u.GithubLogin, u.GitName, u.GitEmail)
		}
	}
	for _, a := range attrs {
		if a == nil {
			continue
		}
		fill(a.Initiator)
		fill(a.Originator)
	}
}

// attributionsOf collects the (non-nil) TaskAttribution pointers from a slice of
// task responses so a list endpoint can hydrate them all in one batch.
func attributionsOf(resps []AgentTaskResponse) []*TaskAttribution {
	out := make([]*TaskAttribution, 0, len(resps))
	for i := range resps {
		if resps[i].Attribution != nil {
			out = append(out, resps[i].Attribution)
		}
	}
	return out
}

// ChatAttachmentMeta is the structured attachment metadata embedded in
// claim responses for chat tasks. The agent uses these to run
// `multica attachment download <id>` rather than guessing from the
// markdown URL (which is signed and 30-min expiring on private CDN).
// The mirror struct on the daemon side lives in internal/daemon/types.go
// and uses the same JSON field names.
type ChatAttachmentMeta struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type,omitempty"`
}

// CoalescedCommentData carries the full detail of a comment that was folded
// into a not-yet-started run (MUL-4195) so the daemon can embed it directly in
// the prompt. The earlier merge path only shipped comment IDs plus a
// "they are in the triggering thread" hint, which is WRONG when the folded
// comments span multiple threads (an issue's assignee can be triggered from
// different threads). Shipping thread_id / author / created_at / content lets
// the prompt address each folded comment without assuming a single thread or
// relying on a `--recent N` window that may not cover them all. The mirror
// struct on the daemon side lives in internal/daemon/types.go with the same
// JSON field names.
type CoalescedCommentData struct {
	ID         string `json:"id"`
	ThreadID   string `json:"thread_id,omitempty"`
	AuthorType string `json:"author_type,omitempty"`
	AuthorName string `json:"author_name,omitempty"`
	Content    string `json:"content"`
	CreatedAt  string `json:"created_at,omitempty"`
	// MUL-8218: set when this comment was edited after the run whose session
	// this claim resumes had started (see triggerCommentEditedSince). omitempty
	// so old daemons ignore both.
	EditedAt            string `json:"edited_at,omitempty"`
	Revision            int64  `json:"revision,omitempty"`
	ReplyParentOverride bool   `json:"reply_parent_override,omitempty"`
	ReplyParentID       string `json:"reply_parent_id,omitempty"`

	// source is the row this entry was read from, kept so the claim can run
	// the edit check once the resumed session is known. Never serialized.
	source db.Comment
}

// TaskUsageData is one (provider, model) slice of a single run's token usage.
// Field names match the runtime/dashboard usage rows exactly so the client can
// feed it to the same `estimateCost` / `estimateCacheSavings` helpers without
// an adapter.
//
// CostUsdTicks is the provider's own price for these tokens (1e-10 USD) and is
// nil when the provider reported none — the client then estimates that slice
// from its rate table. A pointer, not a zero value: 0 ticks is a real answer
// ("the provider says this was free") and must stay distinguishable from
// "the provider said nothing".
//
// CreditsMicros is the provider's charge in millionths of its own credit unit,
// nil for token-metered providers. It is never converted to USD.
type TaskUsageData struct {
	Provider         string `json:"provider,omitempty"`
	Model            string `json:"model"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	CostUsdTicks     *int64 `json:"cost_usd_ticks,omitempty"`
	CreditsMicros    *int64 `json:"credits_micros,omitempty"`
}

// TaskAgentData holds agent info included in claim responses so the daemon
// can set up the execution environment (branch naming, skill files, instructions).
type TaskAgentData struct {
	ID                    string                      `json:"id"`
	Name                  string                      `json:"name"`
	Instructions          string                      `json:"instructions"`
	Skills                []service.AgentSkillData    `json:"skills,omitempty"`
	SkillRefs             []service.AgentSkillRefData `json:"skill_refs,omitempty"`
	CustomEnv             map[string]string           `json:"custom_env,omitempty"`
	CustomArgs            []string                    `json:"custom_args,omitempty"`
	McpConfig             json.RawMessage             `json:"mcp_config,omitempty"`
	Model                 string                      `json:"model,omitempty"`
	ThinkingLevel         string                      `json:"thinking_level,omitempty"`
	ServiceTier           string                      `json:"service_tier,omitempty"`
	DisabledRuntimeSkills []DisabledRuntimeSkill      `json:"disabled_runtime_skills,omitempty"`
	// RuntimeConfig is the agent's saved runtime_config JSON as-is. The
	// daemon decodes it per-provider — e.g. the openclaw backend reads
	// `mode` + `gateway.*` to choose between embedded and gateway routing
	// (issue #3260). Other providers ignore the payload entirely. Sent
	// raw so the daemon can evolve its schema without a server roundtrip.
	RuntimeConfig json.RawMessage `json:"runtime_config,omitempty"`
	// AppsOverlayMerged reports that McpConfig carries the Connected Apps
	// overlay, and McpConfigWithoutApps is McpConfig before it was merged in:
	// the agent's own servers and its workspace bindings. A daemon whose
	// runtime cannot load Multica-managed MCP runs with that instead, so what
	// the user configured still reaches the runtime and nothing Multica added
	// does (MUL-11297).
	AppsOverlayMerged    bool            `json:"apps_overlay_merged,omitempty"`
	McpConfigWithoutApps json.RawMessage `json:"mcp_config_without_apps,omitempty"`
}

// visibleTaskHistory omits unused assignee fallbacks created by older versions.
// Dispatch only begins preparation, so a fallback cancelled before StartTask
// is still unused. Keep started fallbacks and ordinary cancellations visible,
// and retain the underlying scheduling records for audit.
// Keep this predicate in sync with ListAgentTasks and GetWorkspaceAgentRunCounts
// in pkg/db/queries/agent.sql.
func visibleTaskHistory(tasks []db.AgentTaskQueue) []db.AgentTaskQueue {
	return slices.DeleteFunc(tasks, func(task db.AgentTaskQueue) bool {
		return task.EscalationForTaskID.Valid &&
			!task.StartedAt.Valid &&
			(task.Status == "deferred" || task.Status == "cancelled")
	})
}

// taskToResponse maps a queue row to its wire shape. workspaceID is threaded
// in because the row itself doesn't carry one (workspace lives on the agent
// / issue / chat session) — we ask the caller to resolve it once and pass it
// down. It populates WorkspaceID and powers the privacy-safe RelativeWorkDir
// derivation; pass "" only on daemon-facing paths that genuinely don't have
// it, in which case RelativeWorkDir falls back to the existing WorkDir.
func effectiveTaskSquadID(t db.AgentTaskQueue) pgtype.UUID {
	if t.UsageSquadID.Valid {
		return t.UsageSquadID
	}
	return t.SquadID
}

func taskToResponse(t db.AgentTaskQueue, workspaceID string) AgentTaskResponse {
	var cancellation struct {
		TaskID                  string `json:"comment_change_cancelled_task_id"`
		ReassignedCancelledTask string `json:"reassigned_cancelled_task_id"`
		ReassignedToTaskID      string `json:"reassigned_to_task_id"`
		ReassignedToAgentID     string `json:"reassigned_to_agent_id"`
	}
	_ = json.Unmarshal(t.Context, &cancellation)
	taskIDStr := uuidToString(t.ID)
	reassignedMatch := t.Status == "cancelled" &&
		cancellation.ReassignedCancelledTask != "" &&
		cancellation.ReassignedCancelledTask == taskIDStr
	var result any
	if t.Result != nil {
		json.Unmarshal(t.Result, &result)
	}
	failureReason := ""
	if t.FailureReason.Valid {
		failureReason = t.FailureReason.String
	}
	workDir := ""
	if t.WorkDir.Valid {
		workDir = t.WorkDir.String
	}
	durableWorkDir := ""
	if t.DurableWorkDir.Valid {
		durableWorkDir = t.DurableWorkDir.String
	}
	branchName := ""
	if t.BranchName.Valid {
		branchName = t.BranchName.String
	}
	var wakeupContext struct {
		ID         string `json:"wakeup_id"`
		SystemRule string `json:"wakeup_system"`
	}
	_ = json.Unmarshal(t.Context, &wakeupContext)
	handoffNote := ""
	if t.HandoffNote.Valid {
		handoffNote = t.HandoffNote.String
	}
	needsVerificationFrom := ""
	if service.TaskHeldForVerification(t) {
		needsVerificationFrom = uuidToString(t.OriginatorUserID)
	}
	return AgentTaskResponse{
		// Task-scoped provenance must not transfer through copied retry context.
		CancelledByCommentChange: t.Status == "cancelled" && cancellation.TaskID != "" && cancellation.TaskID == taskIDStr,
		ReassignedToTaskID: func() string {
			if reassignedMatch {
				return cancellation.ReassignedToTaskID
			}
			return ""
		}(),
		ReassignedToAgentID: func() string {
			if reassignedMatch {
				return cancellation.ReassignedToAgentID
			}
			return ""
		}(),
		CancelledBy: taskCancellationActorToResponse(t),

		ID:                     uuidToString(t.ID),
		AgentID:                uuidToString(t.AgentID),
		RuntimeID:              uuidToString(t.RuntimeID),
		ExecutionMemberUserID:  uuidToString(service.TaskContextExecutionMember(t)),
		EffectiveModel:         t.EffectiveModel.String,
		RuntimeConfigHint:      service.DecodeRuntimeConfigHint(t.RuntimeConfigHint),
		IssueID:                uuidToString(t.IssueID),
		WorkspaceID:            workspaceID,
		Status:                 t.Status,
		NeedsVerificationFrom:  needsVerificationFrom,
		Priority:               t.Priority,
		// Sub-second precision keeps the mention popover's run ordering
		// (agentTaskSortTime) distinguishable within one second — the sticky
		// continuation recovery sorts by the same instants server-side, so
		// both must see the same granularity.
		DispatchedAt:           timestampToNanoPtr(t.DispatchedAt),
		StartedAt:              timestampToNanoPtr(t.StartedAt),
		CompletedAt:            timestampToNanoPtr(t.CompletedAt),
		TranscriptPurgedAt:     timestampToPtr(t.TranscriptPurgedAt),
		TranscriptPurgedBy:     uuidToString(t.TranscriptPurgedBy),
		Result:                 result,
		Error:                  textToPtr(t.Error),
		FailureReason:          failureReason,
		BranchName:             branchName,
		Attempt:                t.Attempt,
		MaxAttempts:            t.MaxAttempts,
		ParentTaskID:           uuidToPtr(t.ParentTaskID),
		IsLeaderTask:           t.IsLeaderTask,
		SquadID:                uuidToString(effectiveTaskSquadID(t)),
		CreatedAt:              timestampToString(t.CreatedAt),
		TriggerCommentID:       uuidToPtr(t.TriggerCommentID),
		CoalescedCommentIDs:    uuidsToStrings(t.CoalescedCommentIds),
		DeliveredCommentIDs:    uuidStringsOrEmpty(t.DeliveredCommentIds),
		TriggerSummary:         textToPtr(t.TriggerSummary),
		HandoffNote:            service.EffectiveWakeupHandoffNote(handoffNote, t.Context),
		WakeupID:               wakeupContext.ID,
		WakeupSystemRule:       wakeupContext.SystemRule,
		WakeupJoined:           service.JoinedWakeupNotes(t.Context),
		WorkDir:                workDir,
		RelativeWorkDir:        relativeWorkDir(workDir, workspaceID, uuidToString(t.ID)),
		DurableWorkDir:         durableWorkDir,
		RelativeDurableWorkDir: relativeWorkDir(durableWorkDir, "", ""),
		// Surface the stable task source. A successful quick-create gains an
		// issue link for navigation but retains its quick_create kind.
		ChatSessionID:  uuidToString(t.ChatSessionID),
		AutopilotRunID: uuidToString(t.AutopilotRunID),
		DocID:          uuidToString(t.DocID),
		DocThreadID:    uuidToString(t.DocThreadID),
		DocCommentID:   uuidToString(t.DocCommentID),
		Kind:           computeTaskKind(t),
		// Attribution labels + evidence + lineage + raw user ids (pure). Names are
		// hydrated separately on user-facing surfaces (MUL-4302 §9).
		Attribution: taskAttributionBase(t),
	}
}

func taskCancellationActorToResponse(t db.AgentTaskQueue) *TaskCancellationActor {
	if t.Status != "cancelled" || !t.CancelledByType.Valid || t.CancelledByType.String == "" {
		return nil
	}
	actor := &TaskCancellationActor{
		Type: t.CancelledByType.String,
		ID:   uuidToString(t.CancelledByID),
	}
	if t.CancelledByName.Valid {
		actor.Name = t.CancelledByName.String
	}
	return actor
}

// relativeWorkDir produces a privacy-safe display form of the daemon-reported
// absolute work_dir. The contract: the returned string must never contain
// the user's home directory prefix or their account name. The chip is
// rendered in transcripts that frequently end up in screen shares,
// screenshots, and recordings, so this function is the only guard.
//
//   - For standard tasks, it validates the adjacent workspace/task segments
//     by their stable ID suffixes, then strips everything before them. This
//     accepts both legacy `<wsUUID>/<taskShort>` roots and readable
//     `<workspaceSlug>-<wsShort>/<issueKey>-<taskShort>` roots without treating
//     the labels as identity.
//   - For local_directory tasks the absolute path lives outside the envRoot
//     layout. We try to recognise common home-directory prefixes
//     (`/Users/<name>/`, `/home/<name>/`, `<drive>:/Users/<name>/`) and strip
//     them, returning the remainder (e.g. `repos/foo`). When the prefix
//     can't be recognised — unusual home layouts, network mounts, paths
//     under `/opt`, `/srv`, etc. — we fall back to the basename so we never
//     accidentally render a path component that happens to be a username.
//
// Returns empty when work_dir is empty, or when stripping leaves nothing
// (i.e. work_dir was exactly the user's home — rendering nothing is
// preferable to a chip that says `<name>`). taskDirSegment() must stay in
// lock-step with server/internal/daemon/execenv/git.go:taskKey — both
// consume the same task UUID. legacyTaskDirSegment keeps privacy-safe display
// working for pre-#7347 roots and roots created by an earlier build of this PR.
func relativeWorkDir(workDir, workspaceID, taskID string) string {
	if workDir == "" {
		return ""
	}
	// Normalize Windows separators so the rest of the function only
	// reasons about forward slashes.
	normalized := strings.ReplaceAll(workDir, "\\", "/")

	if workspaceID != "" && taskID != "" {
		parts := strings.Split(normalized, "/")
		for i := 0; i+1 < len(parts); i++ {
			if matchesWorkspacePathSegment(parts[i], workspaceID) &&
				matchesTaskPathSegment(parts[i+1], taskID) {
				return strings.Join(parts[i:], "/")
			}
		}
	}

	if stripped, ok := stripHomePrefix(normalized); ok {
		return stripped
	}

	return basename(normalized)
}

func matchesWorkspacePathSegment(segment, workspaceID string) bool {
	lower := strings.ToLower(segment)
	legacy := legacyTaskDirSegment(workspaceID)
	current := strings.ToLower(taskDirSegment(workspaceID))
	return strings.EqualFold(segment, workspaceID) ||
		strings.HasSuffix(lower, "-"+legacy) || strings.HasSuffix(lower, "-"+current)
}

func matchesTaskPathSegment(segment, taskID string) bool {
	lower := strings.ToLower(segment)
	legacy := legacyTaskDirSegment(taskID)
	current := strings.ToLower(taskDirSegment(taskID))
	return strings.EqualFold(segment, legacy) || strings.EqualFold(segment, current) ||
		strings.HasSuffix(lower, "-"+legacy) || strings.HasSuffix(lower, "-"+current)
}

// taskDirSegmentLen and taskDirSegment mirror execenv.taskKeyLen /
// execenv.taskKey — the LAST 12 hex chars of the task id. Kept inline here so
// the agent handler has zero imports from the daemon package (which would
// create an unwanted cycle between handler and daemon).
//
// It must keep taking the TAIL. A UUIDv7's leading hex chars are timestamp
// bits shared by every task created within ~65.5s (#7326); the daemon stopped
// reading from that end, and this reconstruction only matches while both sides
// agree.
const taskDirSegmentLen = 12

func taskDirSegment(uuid string) string {
	s := strings.ReplaceAll(uuid, "-", "")
	if len(s) > taskDirSegmentLen {
		return s[len(s)-taskDirSegmentLen:]
	}
	return s
}

// legacyTaskDirSegment mirrors the historical shortID layout: the first eight
// dash-free characters. It is display compatibility only, never new identity.
func legacyTaskDirSegment(uuid string) string {
	s := strings.ReplaceAll(uuid, "-", "")
	if len(s) > 8 {
		return strings.ToLower(s[:8])
	}
	return strings.ToLower(s)
}

// homeDirPattern matches the well-known per-user home layouts on macOS,
// Linux, and Windows after backslash normalization:
//
//	/Users/<name>[/<rest>]
//	/home/<name>[/<rest>]
//	<drive>:/Users/<name>[/<rest>]
//
// Case-insensitive because macOS and Windows are case-insensitive at the
// filesystem layer; matching `/users/...` the same as `/Users/...` keeps
// the strip robust against unusual casings seen on shared drives.
// Capture group 1 is the optional remainder after the username segment.
var homeDirPattern = regexp.MustCompile(`(?i)^(?:[A-Za-z]:)?/(?:Users|home)/[^/]+(?:/(.*))?$`)

// stripHomePrefix recognises common home-directory layouts and returns
// the path remainder after the username segment. Returns (remainder, true)
// when a known home prefix matched. The remainder may be the empty string
// (work_dir was exactly the home directory) — the caller treats that as
// "nothing safe to display".
func stripHomePrefix(p string) (string, bool) {
	m := homeDirPattern.FindStringSubmatch(p)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// basename returns the last non-empty segment of a forward-slash path.
// Used as the ultimate privacy-safe fallback when we can't otherwise
// recognise the path: a single segment can never expose the home prefix,
// and the leaf is almost always the most useful piece of context anyway
// (typically the repo directory name for local_directory tasks).
func basename(p string) string {
	p = strings.TrimRight(p, "/")
	if p == "" {
		return ""
	}
	if idx := strings.LastIndex(p, "/"); idx >= 0 {
		return p[idx+1:]
	}
	return p
}

// computeTaskKind picks the stable source-discriminator string task UIs use.
// Chat and autopilot have dedicated FKs; quick-create must inspect its context
// because completion links the newly created issue back onto the task. The
// remaining issue tasks split into comment-triggered and direct runs.
func computeTaskKind(t db.AgentTaskQueue) string {
	if uuidToString(t.ChatSessionID) != "" {
		return "chat"
	}
	if uuidToString(t.AutopilotRunID) != "" {
		return "autopilot"
	}
	if uuidToString(t.DocID) != "" {
		return "doc_comment"
	}
	var contextKind struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(t.Context, &contextKind) == nil && contextKind.Type == service.QuickCreateContextType {
		return "quick_create"
	}
	// Preserve the historical classification for issue-less rows from before
	// quick-create stored a typed context.
	if uuidToString(t.IssueID) == "" {
		return "quick_create"
	}
	if uuidToString(t.TriggerCommentID) != "" {
		return "comment"
	}
	return "direct"
}

// loadAgentRuntimeAvailability returns only a coarse liveness bucket for
// agent presence. Runtime rows are loaded internally even when the caller is
// not allowed to list or inspect the private runtime; no runtime fields are
// copied onto an agent response. The existing runtime-list visibility contract
// is mirrored so the bucket is only copied when the full row is hidden.
func (h *Handler) loadAgentRuntimeAvailability(ctx context.Context, agents []db.Agent, workspaceID, viewerID, viewerRole string, now time.Time) (map[string]string, error) {
	// Owner/admin runtime lists already contain every row, so their normal
	// client-side derivation is authoritative and no projection query is needed.
	if roleAllowed(viewerRole, "owner", "admin") {
		return map[string]string{}, nil
	}

	runtimeIDs := make([]pgtype.UUID, 0, len(agents))
	for _, agent := range agents {
		// Archived presence always resolves to "archived", so its runtime state
		// is neither user-visible nor a reason for clients to keep polling.
		if !agent.ArchivedAt.Valid && agent.RuntimeID.Valid {
			runtimeIDs = append(runtimeIDs, agent.RuntimeID)
		}
	}
	result := make(map[string]string, len(runtimeIDs))
	if len(runtimeIDs) == 0 {
		return result, nil
	}

	// Read directly rather than through RuntimeLookup: this resolves rows for a
	// list of agents instead of resolving a runtime a caller asked for, so it
	// has no honest source label on multica_agent_runtime_lookup_total yet. See
	// the exception noted on service.RuntimeLookup (MUL-6884).
	runtimes, err := h.Queries.GetAgentRuntimes(ctx, runtimeIDs)
	if err != nil {
		return nil, err
	}
	for _, runtime := range runtimes {
		// Agent/runtime workspace consistency is normally enforced at bind time;
		// keep the projection fail-closed if a legacy row violates it.
		if uuidToString(runtime.WorkspaceID) != workspaceID {
			continue
		}
		// ListAgentRuntimes exposes every row to workspace owner/admin and only
		// owner/shared/public rows to regular members. Keep the coarse bridge for the
		// rows that the viewer's runtime list cannot carry.
		if runtime.Visibility == "public" ||
			service.RuntimeAllowsUser(runtime, parseUUID(viewerID)) {
			continue
		}
		result[uuidToString(runtime.ID)] = deriveAgentRuntimeAvailability(runtime, now)
	}
	return result, nil
}

func deriveAgentRuntimeAvailability(runtime db.AgentRuntime, now time.Time) string {
	status := pgtype.Text{String: runtime.Status, Valid: runtime.Status != ""}
	return deriveRuntimeAvailability(status, runtime.LastSeenAt, now)
}

func (h *Handler) ListAgents(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	userID := requestUserID(r)

	needsFullRows := agentListNeedsFullRows(r)
	var agents []db.Agent
	var err error
	if needsFullRows {
		if r.URL.Query().Get("include_archived") == "true" {
			agents, err = h.Queries.ListAllAgents(r.Context(), parseUUID(workspaceID))
		} else {
			agents, err = h.Queries.ListAgents(r.Context(), parseUUID(workspaceID))
		}
	} else {
		// Summary clients read prompts and skill descriptions from the agent
		// detail endpoint, so leave `instructions` in the database instead of
		// de-TOASTing every row and trimming it during serialization.
		rows, listErr := h.Queries.ListAgentSummaries(r.Context(), db.ListAgentSummariesParams{
			WorkspaceID:     parseUUID(workspaceID),
			IncludeArchived: r.URL.Query().Get("include_archived") == "true",
		})
		if listErr != nil {
			err = listErr
		} else {
			agents = make([]db.Agent, len(rows))
			for i, row := range rows {
				agents[i] = db.Agent(row)
			}
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list agents")
		return
	}
	if projectaccess.IsGuestRole(member.Role) {
		// Not the agent directory: only the agents the guest meets in its
		// projects, with just enough to render their names.
		seen, err := h.guestAgentIDs(r.Context(), member)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list agents")
			return
		}
		names := make([]AgentResponse, 0, len(seen))
		for _, a := range agents {
			if seen[a.ID.Bytes] {
				names = append(names, guestAgentView(h.agentToResponse(a)))
			}
		}
		writeAgentList(w, r, names)
		return
	}
	runtimeAvailabilityByID, err := h.loadAgentRuntimeAvailability(r.Context(), agents, workspaceID, userID, member.Role, time.Now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent runtime availability")
		return
	}

	// Batch-load skills for all agents to avoid N+1. Summary clients do not
	// receive skill descriptions, so skip reading them from the skill rows.
	var skillRows []db.ListAgentSkillsByWorkspaceRow
	if needsFullRows {
		skillRows, err = h.Queries.ListAgentSkillsByWorkspace(r.Context(), parseUUID(workspaceID))
	} else {
		var summaryRows []db.ListAgentSkillSummariesByWorkspaceRow
		summaryRows, err = h.Queries.ListAgentSkillSummariesByWorkspace(r.Context(), parseUUID(workspaceID))
		if err == nil {
			skillRows = make([]db.ListAgentSkillsByWorkspaceRow, len(summaryRows))
			for i, row := range summaryRows {
				skillRows[i] = db.ListAgentSkillsByWorkspaceRow(row)
			}
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent skills")
		return
	}
	skillViewer, err := h.skillViewerFor(r, parseUUID(workspaceID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent skills")
		return
	}
	skillMap := map[string][]AgentSkillSummary{}
	for _, row := range skillRows {
		agentID := uuidToString(row.AgentID)
		access := skillAccessOfSummary(row.ID, row.CreatedBy, row.Visibility, row.VisibleTo)
		skillMap[agentID] = append(skillMap[agentID], agentSkillSummaryFor(skillViewer, access, row.Name, row.Description, row.Enabled))
	}

	// mcp_config still uses the workspace-level always-redact setting and
	// the per-row owner/admin gate — secrets in MCP server configs follow
	// the same exposure rules as custom_env used to. custom_env itself is
	// never serialized on agent resources anymore (MUL-2600); see the
	// AgentResponse comment.
	ws, err := h.Queries.GetWorkspace(r.Context(), parseUUID(workspaceID))
	if err != nil {
		slog.Warn("GetWorkspace failed for redact check", "workspace_id", workspaceID, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	alwaysRedact := workspaceAlwaysRedactSecrets(ws.Settings)

	// Resolve the request actor once. Agents bypass the view gate to preserve
	// A2A collaboration; members see a private agent only when they own it or
	// are workspace owner/admin, and a public_to agent only when on its
	// invocation allow-list. Targets are batch-loaded to avoid an N+1 and
	// reused to enrich each response's invocation_targets.
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	targetsByAgent, ok := h.loadInvocationTargetsByAgent(r.Context(), agents)
	if !ok {
		writeError(w, http.StatusInternalServerError, "failed to load agent invocation targets")
		return
	}
	visible := make([]AgentResponse, 0, len(agents))
	for _, a := range agents {
		targets := targetsByAgent[uuidToString(a.ID)]
		if actorType == "member" {
			if !memberAllowedToViewAgent(a, targets, actorID, member.Role) {
				continue
			}
		}
		resp := h.agentToResponse(a)
		// The map is keyed by runtime, and active + archived agents may share one.
		// Keep the archived guard here as well as in the loader so an active sibling
		// cannot leak its projection onto an archived response.
		if availability, ok := runtimeAvailabilityByID[resp.RuntimeID]; ok && !a.ArchivedAt.Valid {
			resp.RuntimeAvailability = availability
		}
		applyInvocationTargetsToResponse(&resp, targets)
		if skills, ok := skillMap[resp.ID]; ok {
			resp.Skills = skills
		}
		// Agent actors NEVER see mcp_config secrets, even when their host's
		// PAT would normally satisfy the owner/admin role gate. Otherwise an
		// agent running under an owner's daemon could read other agents'
		// MCP configs (which routinely embed third-party API tokens) — the
		// same lateral-movement vector MUL-2600 closed for custom_env.
		if actsAsAgent(r, actorType) || alwaysRedact || !canViewAgentSecrets(a, userID, member.Role) {
			redactMcpConfig(&resp)
		}
		// composio_toolkit_allowlist is owner-only — not because the slugs
		// are secret but because surfacing "what {owner} has opted into"
		// across the workspace leaks the owner's integration footprint and
		// confuses non-owners who cannot actually edit it. Workspace
		// owner/admin do NOT bypass this gate (unlike mcp_config): the overlay
		// uses the OWNER's connection and follows invocation permission
		// (MUL-3963), so surfacing the slugs to admins gives them nothing
		// actionable. Agent actors are also redacted (same A2A
		// lateral-movement reasoning as mcp_config).
		if !h.composioMCPAppsEnabled(r.Context()) {
			suppressComposioToolkitAllowlist(&resp)
		} else if actsAsAgent(r, actorType) || uuidToString(a.OwnerID) != userID {
			redactComposioToolkitAllowlist(&resp)
		}
		if actorType != "agent" && !alwaysRedact && !a.ShareRuntime {
			h.attachRuntimeConfigSummaryForMember(r.Context(), &resp, a, member)
		}
		visible = append(visible, resp)
	}

	writeAgentList(w, r, visible)
}

// AgentNameResponse is all a member learns about an agent they may not open.
type AgentNameResponse struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	AvatarURL *string `json:"avatar_url"`
}

// ListAgentNames returns the name and avatar of the agents ListAgents leaves
// out for this member but that appear in issues, projects and docs they can
// read. ListAgents itself stays the directory: clients build pickers and
// profile links from it, so an agent the member may not open cannot be added
// there. Agents, owners and admins are listed every agent and get none here.
func (h *Handler) ListAgentNames(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	names := []AgentNameResponse{}
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	if actorType != "member" || roleAllowed(member.Role, "owner", "admin") || projectaccess.IsGuestRole(member.Role) {
		writeJSON(w, http.StatusOK, names)
		return
	}
	access, err := h.Queries.ListAgentAccessRows(r.Context(), member.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list agent names")
		return
	}
	agents := agentAccessFromUserRows(access)
	targets, ok := h.loadVisibilityTargets(r.Context(), agents, actorID, member.Role)
	if !ok {
		writeError(w, http.StatusInternalServerError, "failed to list agent names")
		return
	}
	var unlisted []pgtype.UUID
	for _, a := range agents {
		if !memberAllowedToViewAgentAccess(a, targets[uuidToString(a.ID)], actorID, member.Role) {
			unlisted = append(unlisted, a.ID)
		}
	}
	if len(unlisted) == 0 {
		writeJSON(w, http.StatusOK, names)
		return
	}
	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return
	}
	rows, err := h.Queries.ListMetAgentNames(r.Context(), db.ListMetAgentNamesParams{
		WorkspaceID:      member.WorkspaceID,
		ViewerID:         h.docViewerID(r),
		AgentIds:         unlisted,
		HiddenProjectIds: hidden.Param(),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list agent names")
		return
	}
	for _, row := range rows {
		names = append(names, AgentNameResponse{
			ID:        uuidToString(row.ID),
			Name:      row.Name,
			AvatarURL: h.resolveAvatarURLPtr(textToPtr(row.AvatarUrl)),
		})
	}
	writeJSON(w, http.StatusOK, names)
}

func (h *Handler) GetAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	agent, ok := h.loadAgentForUser(w, r, id)
	if !ok {
		return
	}
	// Private-agent gate: members must be in allowed_principals to view
	// (and therefore navigate to) a private agent. The 403 lets the front-end
	// render an explicit "no access" placeholder instead of a 404 — see
	// agent-detail-page.tsx.
	workspaceID := uuidToString(agent.WorkspaceID)
	userID := requestUserID(r)
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	if !h.canAccessPrivateAgent(r.Context(), agent, actorType, actorID, workspaceID) {
		writeError(w, http.StatusForbidden, "you do not have access to this agent")
		return
	}
	resp := h.agentToResponse(agent)
	viewerRole := ""
	if member, ok := ctxMember(r.Context()); ok {
		viewerRole = member.Role
		if actorType != "agent" && !agent.ShareRuntime {
			h.attachRuntimeConfigSummaryForMember(r.Context(), &resp, agent, member)
		}
	}
	runtimeAvailability, err := h.loadAgentRuntimeAvailability(r.Context(), []db.Agent{agent}, workspaceID, userID, viewerRole, time.Now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent runtime availability")
		return
	}
	if availability, ok := runtimeAvailability[resp.RuntimeID]; ok {
		resp.RuntimeAvailability = availability
	}
	if !h.enrichAgentResponseWithTargetsHTTP(w, r, &resp, agent.ID) {
		return
	}
	// Use the summary query (no `content` column) — the embedded
	// AgentSkillSummary only needs id/name/description, and reading large
	// SKILL.md bodies just to discard them is the exact regression we fixed
	// in #2174.
	if err := h.attachAgentSkills(r, &resp, agent.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent skills")
		return
	}

	// mcp_config redaction (custom_env was removed from this response shape
	// in MUL-2600; secrets are now fetched via GET /api/agents/{id}/env).
	if err := h.redactAgentSecretsForViewer(r, agent, actorType, userID, &resp); err != nil {
		slog.Warn("GetWorkspace failed for redact check", "workspace_id", uuidToString(agent.WorkspaceID), "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

// redactAgentSecretsForViewer applies the single-agent read rules for
// mcp_config and composio_toolkit_allowlist to resp.
func (h *Handler) redactAgentSecretsForViewer(r *http.Request, agent db.Agent, actorType, userID string, resp *AgentResponse) error {
	ctx := r.Context()
	ws, err := h.Queries.GetWorkspace(ctx, agent.WorkspaceID)
	if err != nil {
		return err
	}
	alwaysRedact := workspaceAlwaysRedactSecrets(ws.Settings)
	// Agent actors NEVER see mcp_config (see ListAgents for the rationale).
	if actsAsAgent(r, actorType) || alwaysRedact {
		redactMcpConfig(resp)
	} else if member, ok := ctxMember(ctx); ok {
		if !canViewAgentSecrets(agent, userID, member.Role) {
			redactMcpConfig(resp)
		}
	}
	// composio_toolkit_allowlist visibility is strictly owner-only (see
	// ListAgents for the rationale). No workspace owner/admin bypass.
	if !h.composioMCPAppsEnabled(ctx) {
		suppressComposioToolkitAllowlist(resp)
	} else if actsAsAgent(r, actorType) || uuidToString(agent.OwnerID) != userID {
		redactComposioToolkitAllowlist(resp)
	}
	return nil
}

// redactAgentMutationResponse applies the GET /api/agents/{id} read rules to
// the response of a mutation the caller is allowed to make (update, archive,
// restore). Managing an agent does not widen what the caller may read: the
// workspace's always-redact setting and the owner-only Composio allowlist
// still apply. The mutation has already committed, so a failed workspace
// lookup redacts everything instead of failing the request.
func (h *Handler) redactAgentMutationResponse(r *http.Request, agent db.Agent, actorType, userID string, resp *AgentResponse) {
	if err := h.redactAgentSecretsForViewer(r, agent, actorType, userID, resp); err != nil {
		slog.Warn("agent response: redact check failed; redacting secrets", append(logger.RequestAttrs(r), "error", err, "agent_id", uuidToString(agent.ID))...)
		redactMcpConfig(resp)
		redactComposioToolkitAllowlist(resp)
	}
}

type CreateAgentRequest struct {
	ShareRuntime         *bool                      `json:"share_runtime"`
	CLI                  string                     `json:"cli"`
	Name                 string                     `json:"name"`
	Description          string                     `json:"description"`
	Instructions         string                     `json:"instructions"`
	ConversationStarters []AgentConversationStarter `json:"conversation_starters"`
	AvatarURL            *string                    `json:"avatar_url"`
	RuntimeID            string                     `json:"runtime_id"`
	RuntimeConfig        any                        `json:"runtime_config"`
	CustomEnv            map[string]string          `json:"custom_env"`
	CustomArgs           []string                   `json:"custom_args"`
	McpConfig            json.RawMessage            `json:"mcp_config"`
	Visibility           string                     `json:"visibility"`
	// PermissionMode + InvocationTargets are the new invocation-permission
	// inputs (MUL-3963). When permission_mode is present it is authoritative
	// and Visibility is ignored; when absent, legacy Visibility is mapped
	// (private -> private, workspace -> public_to+workspace target). On create
	// only the caller can be the owner, so targets are accepted unconditionally.
	PermissionMode     *string                    `json:"permission_mode"`
	InvocationTargets  []AgentInvocationTargetDTO `json:"invocation_targets"`
	MaxConcurrentTasks int32                      `json:"max_concurrent_tasks"`
	Model              string                     `json:"model"`
	ThinkingLevel      string                     `json:"thinking_level"`
	ServiceTier        string                     `json:"service_tier"`
	// ComposioToolkitAllowlist seeds the per-task overlay gate (MUL-3869). On
	// create only the calling user can be the owner, so we accept the field
	// unconditionally here; the cross-owner permission gate lives on PUT.
	// Nil = leave column NULL (no overlay). Empty slice = explicit `{}` (no
	// overlay either, but the column reads as "configured" — distinct from
	// "owner has never opened the integration").
	ComposioToolkitAllowlist []string `json:"composio_toolkit_allowlist"`
	// Template records the creation-source attribution used by the
	// `agent_created` analytics event (for example, "agent_builder"). Empty
	// identifies a manually authored agent.
	Template string `json:"template"`
	// SkillIDs are attached inside the same transaction as the agent row so a
	// create never becomes visible in a partially configured state.
	SkillIDs []string `json:"skill_ids"`
}

func decodeJSONBodyWithRawFields(body io.Reader, dst any) (map[string]json.RawMessage, error) {
	payload, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}

	if err := json.Unmarshal(payload, dst); err != nil {
		return nil, err
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(payload, &raw); err != nil {
		return nil, err
	}
	if raw == nil {
		raw = map[string]json.RawMessage{}
	}

	return raw, nil
}

func normaliseAgentConversationStarters(starters []AgentConversationStarter) ([]AgentConversationStarter, error) {
	if len(starters) > maxAgentConversationStarters {
		return nil, fmt.Errorf("conversation_starters must contain at most %d items", maxAgentConversationStarters)
	}

	normalised := make([]AgentConversationStarter, 0, len(starters))
	for i, item := range starters {
		item.Label = strings.TrimSpace(item.Label)
		item.Prompt = strings.TrimSpace(item.Prompt)
		if item.Label == "" {
			return nil, fmt.Errorf("conversation_starters[%d].label is required", i)
		}
		if item.Prompt == "" {
			return nil, fmt.Errorf("conversation_starters[%d].prompt is required", i)
		}
		if utf8.RuneCountInString(item.Label) > maxAgentConversationStarterLabel {
			return nil, fmt.Errorf("conversation_starters[%d].label must be %d characters or fewer", i, maxAgentConversationStarterLabel)
		}
		if utf8.RuneCountInString(item.Prompt) > maxAgentConversationStarterLength {
			return nil, fmt.Errorf("conversation_starters[%d].prompt must be %d characters or fewer", i, maxAgentConversationStarterLength)
		}
		normalised = append(normalised, item)
	}
	return normalised, nil
}

// isAgentNameConflict reports whether err is a collision on the unique index
// that keeps agent names distinct among a workspace's active agents (migration
// 824). Archived agents are outside the index, so they do not hold their name.
func isAgentNameConflict(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "agent_workspace_active_name_unique"
}

func (h *Handler) CreateAgent(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)

	var req CreateAgentRequest
	rawFields, err := decodeJSONBodyWithRawFields(r.Body, &req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	ownerID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if utf8.RuneCountInString(req.Description) > maxAgentDescriptionLength {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("description must be %d characters or fewer", maxAgentDescriptionLength))
		return
	}
	conversationStarters, err := normaliseAgentConversationStarters(req.ConversationStarters)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Visibility == "" {
		req.Visibility = "private"
	}
	if err := defaultAndValidateAgentMaxConcurrentTasks(rawFields, &req.MaxConcurrentTasks); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	share := req.ShareRuntime == nil || *req.ShareRuntime
	var runtimeUUID pgtype.UUID
	var cli string
	if share {
		if req.RuntimeID == "" {
			writeError(w, http.StatusBadRequest, "runtime_id is required")
			return
		}
		var ok bool
		runtimeUUID, ok = parseUUIDOrBadRequest(w, req.RuntimeID, "runtime_id")
		if !ok {
			return
		}
	} else {
		var ok bool
		cli, ok = service.NormalizeRecommendedCLI(req.CLI)
		if !ok || req.RuntimeID != "" {
			writeError(w, http.StatusBadRequest, "smart strategy requires a CLI and no runtime_id")
			return
		}
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}

	// Resolve invocation permission (MUL-3963). permission_mode is
	// authoritative when present; otherwise the legacy visibility value is
	// mapped. On create the caller is always the owner, so targets are
	// accepted unconditionally.
	_, hasTargets := rawFields["invocation_targets"]
	legacyVis := req.Visibility
	perm, _, permErr := parsePermissionInput(wsUUID, req.PermissionMode, req.InvocationTargets, req.PermissionMode != nil, hasTargets, &legacyVis)
	if permErr != nil {
		writeError(w, http.StatusBadRequest, permErr.Error())
		return
	}
	runtime := db.AgentRuntime{Provider: cli, RuntimeMode: "local"}
	if share {
		runtime, err = h.Queries.GetAgentRuntimeForWorkspace(r.Context(), db.GetAgentRuntimeForWorkspaceParams{
			ID:          runtimeUUID,
			WorkspaceID: wsUUID,
		})
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid runtime_id")
			return
		}

	}

	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	if share && !h.canUseRuntimeForAgent(r, member, runtime) {
		writeError(w, http.StatusForbidden, "this runtime is private; ask its owner to grant you access before creating agents")
		return
	}

	if err := agent.ValidateCustomArgs(runtime.Provider, req.CustomArgs); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if agentsecret.HasMaskedValue(req.CustomArgs) {
		writeError(w, http.StatusBadRequest, maskedCustomArgsError)
		return
	}
	if runtime.Provider == "qoder_cloud" {
		raw, _ := json.Marshal(req.RuntimeConfig)
		if err := validateQoderAgentConfig(raw); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		overrides := qoderOverrides{skills: len(req.SkillIDs), customEnv: len(req.CustomEnv), customArgs: len(req.CustomArgs), mcpConfig: req.McpConfig, model: req.Model, thinkingLevel: req.ThinkingLevel, serviceTier: req.ServiceTier}
		if err := overrides.validate(); err != nil {
			writeError(w, 400, err.Error())
			return
		}
	}
	// thinking_level validation: fixed-enum providers reject unknown literals;
	// dynamic-catalog providers (Codex/OpenCode) reject malformed tokens here.
	// Pi has a fixed token universe and a daemon-discovered per-model subset.
	// Per-model gaps are enforced by the daemon at execution time (MUL-2339):
	// combination-invalid values are logged and omitted from the invocation.
	if !agent.IsKnownThinkingValue(runtime.Provider, req.ThinkingLevel) {
		writeError(w, http.StatusBadRequest, thinkingLevelRejection(runtime.Provider, req.ThinkingLevel))
		return
	}
	// For ACP-catalog providers the provider name is not the capability answer
	// — this runtime's own discovered catalog is. Keeps a Hermes Agent user's
	// clear 400 instead of accepting a level the daemon would later drop.
	if req.ThinkingLevel != "" {
		switch h.acpThinkingDecision(r.Context(), runtime.Provider, runtime.ID, req.Model, req.ThinkingLevel) {
		case acpEffortAbsent:
			writeError(w, http.StatusBadRequest, thinkingCapabilityRejection(runtime.Provider))
			return
		case acpEffortUnknown:
			writeError(w, http.StatusBadRequest, thinkingCapabilityUnknownRejection(runtime.Provider))
			return
		}
	}
	// An effort with no pinned model is not storable for runtimes that resolve
	// their own default model out of sight — it would save cleanly, show as set,
	// and then run at a different level. Reject it here instead of letting the
	// daemon drop it silently at launch (MUL-7412).
	if agent.ThinkingLevelRejectedWithoutModel(runtime.Provider) &&
		req.ThinkingLevel != "" && strings.TrimSpace(req.Model) == "" {
		writeError(w, http.StatusBadRequest, thinkingNeedsExplicitModelRejection(runtime.Provider))
		return
	}
	if !agent.IsKnownServiceTier(runtime.Provider, req.ServiceTier) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("service_tier %q is not a recognised value for runtime %q", req.ServiceTier, runtime.Provider))
		return
	}

	// Probe workspace agent count BEFORE the insert so the funnel has a
	// clean "first agent ever in this workspace" signal — Step 4 of
	// onboarding always lands in this branch. A non-fatal read: if the
	// list fails we fall through with isFirstAgent=false rather than
	// blocking creation, since the primary DB operation is the insert.
	existingAvatars, listErr := h.Queries.ListActiveAgentAvatars(r.Context(), wsUUID)
	isFirstAgent := listErr == nil && len(existingAvatars) == 0

	// A create has no prior token to restore, so if the caller submitted the
	// public mask sentinel as gateway.token (e.g. replayed a masked GET body)
	// drop it rather than persisting a literal "***" as a real bearer token.
	preserveMaskedGatewayToken(req.RuntimeConfig, nil)
	rc, _ := json.Marshal(req.RuntimeConfig)
	if req.RuntimeConfig == nil {
		rc = []byte("{}")
	}

	ce, _ := json.Marshal(req.CustomEnv)
	if req.CustomEnv == nil {
		ce = []byte("{}")
	}

	ca, _ := json.Marshal(req.CustomArgs)
	if req.CustomArgs == nil {
		ca = []byte("[]")
	}

	sp, _ := json.Marshal(conversationStarters)

	var mc []byte
	if rawMcpConfig, ok := rawFields["mcp_config"]; ok && !bytes.Equal(bytes.TrimSpace(rawMcpConfig), []byte("null")) {
		mc = append([]byte(nil), rawMcpConfig...)
	}
	ce, ceSealed, err := h.sealAgentCustomEnv(wsUUID, ce)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encrypt agent settings")
		return
	}
	ca, caSealed, err := h.sealAgentCustomArgs(wsUUID, ca)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encrypt agent settings")
		return
	}
	mc, mcSealed, err := h.sealAgentMcpConfig(wsUUID, mc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encrypt agent settings")
		return
	}

	// composio_toolkit_allowlist: the JSON field is a list-of-slugs that gets
	// stored as TEXT[]. We normalise here (lowercase + trim + dedupe) so the
	// dispatch path can compare against per-user connection rows with a
	// straight equality. A nil slice (or absent JSON key) maps to a NULL
	// column on insert. An explicitly empty list (`[]`) is preserved as an
	// empty TEXT[] (the dispatch path treats NULL and `{}` identically).
	allowlist := normaliseComposioToolkitAllowlist(req.ComposioToolkitAllowlist)
	if !h.composioMCPAppsEnabled(r.Context()) {
		allowlist = nil
	}

	skillUUIDs, ok := parseUUIDSliceOrBadRequest(w, req.SkillIDs, "skill_ids")
	if !ok {
		return
	}
	if len(skillUUIDs) > 0 {
		viewer, err := h.skillViewerFor(r, wsUUID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to resolve skill access")
			return
		}
		for _, skillID := range skillUUIDs {
			skill, err := h.Queries.GetSkillInWorkspace(r.Context(), db.GetSkillInWorkspaceParams{
				ID:          skillID,
				WorkspaceID: wsUUID,
			})
			if err != nil || !viewer.canViewSkill(skillAccessOf(skill)) {
				writeError(w, http.StatusBadRequest, "skill does not belong to this workspace")
				return
			}
		}
	}

	avatarURL, ok := h.newAgentAvatar(w, r, req.AvatarURL, existingAvatars)
	if !ok {
		return
	}

	// Paid feature check after every permission and validation check, so a
	// caller who could not create this agent anyway gets the ordinary error.
	var invocationAdmission featureAdmission
	if agentInvocationMembersAdds(permissionModePrivate, nil, perm) {
		if invocationAdmission, ok = h.requireFeatureAddition(w, r, wsUUID, entitlement.FeatureAgentInvocationMembers, agentInvocationOpCreate); !ok {
			return
		}
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start agent create transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	// The preflight runtime can become private while validation is in flight.
	// Serialize with revocation and keep the authorization lock through INSERT.
	// Workspace teardown takes workspace -> runtime/agent locks in that order.
	if _, err := qtx.LockWorkspaceForChatSessionCreate(r.Context(), wsUUID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "workspace not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to lock workspace")
		}
		return
	}
	if share {
		runtime, err = qtx.LockAgentRuntimeForAccessChange(r.Context(), runtimeUUID)
		if err != nil || runtime.WorkspaceID != wsUUID {
			writeError(w, http.StatusBadRequest, "invalid runtime_id")
			return
		}
		if !h.canUseRuntimeForAgent(r, member, runtime) {
			writeError(w, http.StatusForbidden, "this runtime is private; ask its owner to grant you access before creating agents")
			return
		}

	}

	created, err := qtx.CreateAgent(r.Context(), db.CreateAgentParams{
		WorkspaceID:              wsUUID,
		Name:                     req.Name,
		Description:              req.Description,
		Instructions:             req.Instructions,
		AvatarUrl:                avatarURL,
		RuntimeMode:              runtime.RuntimeMode,
		RuntimeConfig:            rc,
		RuntimeID:                runtime.ID,
		ShareRuntime:             pgtype.Bool{Bool: share, Valid: true},
		RecommendedCli:           pgtype.Text{String: cli, Valid: true},
		Visibility:               perm.legacyVisibility(),
		PermissionMode:           pgtype.Text{String: perm.mode, Valid: true},
		MaxConcurrentTasks:       req.MaxConcurrentTasks,
		OwnerID:                  parseUUID(ownerID),
		CustomEnv:                ce,
		CustomArgs:               ca,
		McpConfig:                mc,
		CustomEnvSealed:          ceSealed,
		CustomArgsSealed:         caSealed,
		McpConfigSealed:          mcSealed,
		Model:                    pgtype.Text{String: req.Model, Valid: req.Model != ""},
		ThinkingLevel:            pgtype.Text{String: req.ThinkingLevel, Valid: req.ThinkingLevel != ""},
		ServiceTier:              pgtype.Text{String: req.ServiceTier, Valid: req.ServiceTier != ""},
		ConversationStarters:     sp,
		ComposioToolkitAllowlist: allowlist,
	})
	if err != nil {
		// Active agent names are unique per workspace — return a clear conflict
		// error so the UI can show the right message instead of a generic 500.
		if isAgentNameConflict(err) {
			writeError(w, http.StatusConflict, fmt.Sprintf("an agent named %q already exists in this workspace", req.Name))
			return
		}
		slog.Warn("create agent failed", append(logger.RequestAttrs(r), "error", err, "workspace_id", workspaceID)...)
		writeError(w, http.StatusInternalServerError, "failed to create agent")
		return
	}
	if err := replaceInvocationTargetsWithQueries(r.Context(), qtx, created.ID, parseUUID(ownerID), perm.targets); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save agent access")
		return
	}
	if len(allowlist) > 0 {
		if err := syncAgentAppsFromAllowlist(r.Context(), qtx, created, allowlist, parseUUID(ownerID)); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save agent apps")
			return
		}
	}
	for _, skillID := range skillUUIDs {
		if err := qtx.AddAgentSkill(r.Context(), db.AddAgentSkillParams{
			AgentID: created.ID,
			SkillID: skillID,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to attach agent skill")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit agent create")
		return
	}
	invocationAdmission.admitted(r.Context())
	slog.Info("agent created", append(logger.RequestAttrs(r), "agent_id", uuidToString(created.ID), "name", created.Name, "workspace_id", workspaceID)...)

	if runtime.Status == "online" {
		h.TaskService.ReconcileAgentStatus(r.Context(), created.ID)
		created, _ = h.Queries.GetAgent(r.Context(), created.ID)
	}

	resp := h.agentToResponse(created)
	if !created.ShareRuntime && !isMachineCredentialActor(r) {
		h.attachRuntimeConfigSummaryForMember(r.Context(), &resp, created, member)
	}
	if err := h.attachAgentSkills(r, &resp, created.ID); err != nil {
		slog.Warn("create agent: load skills for response failed", append(logger.RequestAttrs(r), "error", err, "agent_id", uuidToString(created.ID))...)
	}
	if err := h.enrichAgentResponseWithTargets(r.Context(), &resp, created.ID); err != nil {
		slog.Warn("create agent: load invocation targets for response failed", append(logger.RequestAttrs(r), "error", err, "agent_id", uuidToString(created.ID))...)
	}
	actorType, actorID := h.resolveActor(r, ownerID, workspaceID)
	h.publish(protocol.EventAgentCreated, workspaceID, actorType, actorID, map[string]any{"agent": broadcastAgentResponse(resp)})

	obsmetrics.RecordEvent(h.Analytics, h.Metrics, analytics.AgentCreated(
		ownerID,
		workspaceID,
		uuidToString(created.ID),
		runtime.Provider,
		runtime.RuntimeMode,
		req.Template,
		isFirstAgent,
	))

	redactAgentResponseForActor(&resp, r, actorType)
	if !h.composioMCPAppsEnabled(r.Context()) {
		suppressComposioToolkitAllowlist(&resp)
	}
	writeJSON(w, http.StatusCreated, resp)
}

type UpdateAgentRequest struct {
	ShareRuntime         *bool                       `json:"share_runtime"`
	CLI                  *string                     `json:"cli"`
	Name                 *string                     `json:"name"`
	Description          *string                     `json:"description"`
	Instructions         *string                     `json:"instructions"`
	ConversationStarters *[]AgentConversationStarter `json:"conversation_starters"`
	AvatarURL            *string                     `json:"avatar_url"`
	RuntimeID            *string                     `json:"runtime_id"`
	RuntimeConfig        any                         `json:"runtime_config"`
	// custom_env is intentionally NOT updatable through this endpoint.
	// Use `PUT /api/agents/{id}/env` for env changes — that path admits
	// the agent owner or a workspace owner/admin, denies agent actors,
	// and writes a persisted audit log entry. A `PUT /api/agents/{id}`
	// body that carries
	// `custom_env` is rejected with 400 in the handler below so a
	// caller never believes they rotated a secret when the value is
	// actually unchanged, and so a client that round-tripped a
	// previously-returned masked map cannot silently overwrite real
	// secret values with literal `****`. See MUL-2600.
	CustomArgs *[]string        `json:"custom_args"`
	McpConfig  *json.RawMessage `json:"mcp_config"`
	Visibility *string          `json:"visibility"`
	// PermissionMode + InvocationTargets are the invocation-permission inputs
	// (MUL-3963). Owner-only writes (like composio_toolkit_allowlist): a
	// non-owner admin passing them is silently ignored, because the invoke
	// gate is owner/allow-list based and an admin-authored allow-list would
	// confuse the owner about who can run their agent. permission_mode is
	// authoritative when present; otherwise legacy visibility is mapped.
	PermissionMode     *string                     `json:"permission_mode"`
	InvocationTargets  *[]AgentInvocationTargetDTO `json:"invocation_targets"`
	Status             *string                     `json:"status"`
	MaxConcurrentTasks *int32                      `json:"max_concurrent_tasks"`
	Model              *string                     `json:"model"`
	// ThinkingLevel is treated as a tri-state per-MUL-2339:
	//   - field omitted → no change (leave existing value alone)
	//   - field present with "" → explicit clear (use runtime default)
	//   - field present with non-empty value → set (validated server-side)
	// Distinguishing those modes is why this is a pointer; the raw-fields
	// map captured at decode time tells us whether the key was sent.
	ThinkingLevel *string `json:"thinking_level"`
	// ServiceTier follows the same tri-state contract as ThinkingLevel:
	// omitted preserves, empty clears, and non-empty sets a Codex catalog ID.
	ServiceTier *string `json:"service_tier"`
	// ComposioToolkitAllowlist is a tri-state, same pattern as
	// thinking_level, mcp_config:
	//   - field omitted → no change (column preserved as-is)
	//   - field present with null → explicit clear (ClearAgent... query)
	//   - field present with [] → store empty TEXT[] (configured, no toolkits)
	//   - field present with non-empty → store deduped lowercase slugs
	// The decode-time raw fields map disambiguates "omitted" from "explicit
	// null" (a *[]string can't, because a nil pointer is the same wire
	// representation as both). MUL-3869.
	ComposioToolkitAllowlist *[]string `json:"composio_toolkit_allowlist"`
	// ToolDetailsVisibility is "everyone" or "restricted". Only a person may
	// change it: it decides who reads the agent's tool calls, so neither the
	// agent itself nor any other machine credential gets to widen that.
	ToolDetailsVisibility *string `json:"tool_details_visibility"`
}

// workspaceAlwaysRedactSecrets reports whether the workspace has opted
// into unconditional redaction of secret-bearing fields (currently
// `mcp_config`) on read responses, regardless of the caller's role.
//
// The legacy JSON key is still `always_redact_env` for backwards-
// compatibility with workspaces that flipped the setting before MUL-2600
// shipped. The setting no longer affects `custom_env` because that field
// is never serialized on agent resources anymore — secrets there are
// fetched exclusively through `GET /api/agents/{id}/env` with audit
// logging — so the flag now only governs `mcp_config` exposure.
func workspaceAlwaysRedactSecrets(settings []byte) bool {
	if len(settings) == 0 {
		return false
	}
	var s struct {
		AlwaysRedactEnv bool `json:"always_redact_env"`
	}
	if err := json.Unmarshal(settings, &s); err != nil {
		return false
	}
	return s.AlwaysRedactEnv
}

// canViewAgentSecrets checks whether the requesting user is allowed to
// see the agent's secret-bearing fields (currently `mcp_config`). Only
// the agent owner or workspace owner/admin qualify; for everyone else
// the response is redacted. `custom_env` is no longer part of an agent
// resource response (see MUL-2600), so this predicate is shared only by
// the remaining mcp_config redaction path.
func canViewAgentSecrets(agent db.Agent, userID string, memberRole string) bool {
	if roleAllowed(memberRole, "owner", "admin") {
		return true
	}
	return uuidToString(agent.OwnerID) == userID
}

// broadcastAgentResponse strips secret-bearing fields from an
// AgentResponse before it goes onto the WebSocket bus. Mutation
// handlers call this when fanning out create/update/archive/restore
// events: subscribers (which include agent processes that have
// authenticated with their own task tokens) must not learn another
// agent's mcp_config via a WS push that bypassed the read-path
// redaction in ListAgents / GetAgent. The caller still receives the
// canonical form in the HTTP response; only the broadcast copy is
// redacted.
//
// composio_toolkit_allowlist follows the same fan-out rule: every
// workspace member subscribes to agent:created/updated/archived, so
// a non-redacted broadcast would leak the agent owner's per-toolkit
// allowlist to every member regardless of whether they would have
// been allowed to read it via GET. Redact unconditionally on the
// broadcast copy.
func broadcastAgentResponse(resp AgentResponse) AgentResponse {
	out := resp
	// Every member receives the broadcast, so members-only skills show only
	// their names.
	out.Skills = publicAgentSkills(resp.Skills)
	out.RuntimeConfigSummary = nil
	redactMcpConfig(&out)
	redactComposioToolkitAllowlist(&out)
	// Belt-and-suspenders: agentToResponse already masks gateway.token on
	// every read, so by the time a response reaches this broadcast helper
	// the field is already "***". Re-mask anyway so a future refactor that
	// bypasses agentToResponse (e.g. constructing AgentResponse from raw
	// db.Agent in a new handler) cannot silently leak the token to every
	// WebSocket subscriber on the workspace, agent processes included.
	maskGatewayToken(out.RuntimeConfig)
	return out
}

// maskedCustomArgsError rejects a custom_args list that still carries the mask
// placeholder, so a redacted copy can never be persisted as the real value.
const maskedCustomArgsError = "custom_args contains a masked value (****); provide the real value or remove the argument"

// redactMcpConfig removes the agent's secret-bearing fields from the response when the
// caller is not authorised to view them. mcp_config is set to null with McpConfigRedacted
// so callers know a config exists without seeing its contents; credential values inside
// custom_args are replaced by agentsecret.ArgMask with CustomArgsRedacted. The flags and
// the rest of the args stay visible, and an update that echoes the masked list back
// keeps the stored values (see UpdateAgent).
func redactMcpConfig(resp *AgentResponse) {
	if resp.McpConfig != nil {
		resp.McpConfig = nil
		resp.McpConfigRedacted = true
	}
	if masked, changed := agentsecret.MaskArgs(resp.CustomArgs); changed {
		resp.CustomArgs = masked
		resp.CustomArgsRedacted = true
	}
}

// redactComposioToolkitAllowlist removes the composio_toolkit_allowlist
// value from the response when the caller is not the agent owner. The slug
// list itself is not secret, but the "what {agent owner} has opted into"
// view leaks the owner's integration footprint across the workspace, which
// is the same privacy concern that gates mcp_config visibility behind
// owner-only canViewAgentSecrets. We surface a coarse `_redacted` flag so
// the front-end can render "Configured" without the contents (parity with
// mcp_config_redacted). The clearing matters: the JSON `omitempty` only
// drops nil slices, so reset to nil rather than `[]string{}`.
func redactComposioToolkitAllowlist(resp *AgentResponse) {
	if resp.ComposioToolkitAllowlist != nil {
		resp.ComposioToolkitAllowlist = nil
		resp.ComposioToolkitAllowlistRedacted = true
	}
}

func suppressComposioToolkitAllowlist(resp *AgentResponse) {
	resp.ComposioToolkitAllowlist = nil
	resp.ComposioToolkitAllowlistRedacted = false
}

// normaliseComposioToolkitAllowlist canonicalises an incoming allowlist
// payload before persisting. Each slug is trimmed + lowercased so the
// dispatch path (which compares against user_composio_connection.toolkit_slug,
// stored lowercased by the Composio service) does a flat string match
// without needing a CITEXT or per-query LOWER(). Empty / whitespace-only
// strings are dropped and duplicates collapsed so a sloppy UI payload
// can't waste DB row-length or surface twice in the response.
//
// Contract:
//   - nil in → nil out: "field absent / explicit null" preserved. Combined
//     with sqlc.narg('composio_toolkit_allowlist')::text[] in UpdateAgent,
//     this is what makes "omit field" mean "leave column alone".
//   - empty slice in → empty slice out: "owner cleared all toolkits".
//     Distinct from nil only at the column-NULL level; the dispatch path
//     treats both identically as "no overlay".
//   - non-empty in → trimmed, lowercased, deduped, stable order.
func normaliseComposioToolkitAllowlist(in []string) []string {
	if in == nil {
		return nil
	}
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// redactAgentResponseForActor strips secret-bearing fields from an agent
// resource HTTP response when the request actor is an agent. Read
// handlers already gate on actorType — mutation handlers
// (create/update/archive/restore) must apply the same rule, otherwise
// an agent with a host owner/admin token can do an unrelated mutation
// (e.g. flip max_concurrent_tasks) on a target agent and harvest the
// target's mcp_config from the mutation response. MUL-2600.
//
// composio_toolkit_allowlist is redacted under the same logic: an agent
// runs with its host owner's PAT, so a mutation against a sibling agent
// could otherwise return the sibling owner's allowlist in the response.
func redactAgentResponseForActor(resp *AgentResponse, r *http.Request, actorType string) {
	if actsAsAgent(r, actorType) {
		redactMcpConfig(resp)
		redactComposioToolkitAllowlist(resp)
	}
}

// canManageAgent checks whether the current user can update or archive an agent.
// Only the agent owner or workspace owner/admin can manage any agent,
// regardless of whether it is public or private.
func (h *Handler) canManageAgent(w http.ResponseWriter, r *http.Request, agent db.Agent) bool {
	wsID := uuidToString(agent.WorkspaceID)
	member, ok := h.requireWorkspaceRole(w, r, wsID, "agent not found", "owner", "admin", "member")
	if !ok {
		return false
	}
	isAdmin := roleAllowed(member.Role, "owner", "admin")
	isAgentOwner := h.requestIsUser(r, agent.OwnerID)
	if !isAdmin && !isAgentOwner {
		writeError(w, http.StatusForbidden, "only the agent owner can manage this agent")
		return false
	}
	return true
}

func (h *Handler) UpdateAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	existing, ok := h.loadAgentForUser(w, r, id)
	if !ok {
		return
	}
	if !h.canManageAgent(w, r, existing) {
		return
	}

	var req UpdateAgentRequest
	rawFields, err := decodeJSONBodyWithRawFields(r.Body, &req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Hard-reject any attempt to write custom_env through the generic
	// update endpoint. Silently dropping the field (which is what an
	// `omitempty` field would do) was the pre-PR behaviour and led to
	// users believing they had rotated a secret when the value was
	// actually unchanged. env values move only through `PUT
	// /api/agents/{id}/env` — that endpoint admits the agent owner or a
	// workspace owner/admin, denies agent actors, and writes a queryable
	// audit row.
	if _, ok := rawFields["custom_env"]; ok {
		writeError(w, http.StatusBadRequest, "custom_env is no longer accepted on this endpoint; use PUT /api/agents/{id}/env (or `multica agent env set`)")
		return
	}
	// What an agent executes is set by a person. An agent run, even one its
	// owner started, may be steered by the content it works on.
	// encoding/json matches keys case-insensitively, so a field counts as sent
	// under any casing of its name.
	if isMachineCredentialActor(r) {
		sent := req.McpConfig != nil || req.CustomArgs != nil
		for key := range rawFields {
			sent = sent || strings.EqualFold(key, "mcp_config") || strings.EqualFold(key, "custom_args")
		}
		if sent {
			writeError(w, http.StatusForbidden, "mcp_config and custom_args can only be changed by a person, not by an agent run")
			return
		}
	}
	if req.Name != nil && *req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}

	params := db.UpdateAgentParams{
		ID: existing.ID,
	}
	if req.ToolDetailsVisibility != nil {
		if !validToolDetailsVisibility(*req.ToolDetailsVisibility) {
			writeError(w, http.StatusBadRequest, `tool_details_visibility must be "everyone" or "restricted"`)
			return
		}
		if actorType, _ := h.resolveActor(r, requestUserID(r), uuidToString(existing.WorkspaceID)); isMachineCredentialActor(r) || actorType != "member" {
			writeError(w, http.StatusForbidden, "only a person can change who sees this agent's tool details")
			return
		}
		params.ToolDetailsVisibility = pgtype.Text{String: *req.ToolDetailsVisibility, Valid: true}
	}
	if req.Name != nil {
		params.Name = pgtype.Text{String: *req.Name, Valid: true}
	}
	if req.Description != nil {
		if utf8.RuneCountInString(*req.Description) > maxAgentDescriptionLength {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("description must be %d characters or fewer", maxAgentDescriptionLength))
			return
		}
		params.Description = pgtype.Text{String: *req.Description, Valid: true}
	}
	if req.Instructions != nil {
		params.Instructions = pgtype.Text{String: *req.Instructions, Valid: true}
	}
	if req.ConversationStarters != nil {
		conversationStarters, err := normaliseAgentConversationStarters(*req.ConversationStarters)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		encoded, _ := json.Marshal(conversationStarters)
		params.ConversationStarters = encoded
	}
	if req.AvatarURL != nil {
		avatarURL, ok := h.acceptAvatarURL(w, r, *req.AvatarURL, existing.AvatarUrl.String)
		if !ok {
			return
		}
		params.AvatarUrl = pgtype.Text{String: avatarURL, Valid: true}
	}
	if req.RuntimeConfig != nil {
		// Restore the persisted gateway token when the request submitted the
		// public mask sentinel. Without this, a UI that GETs the agent and
		// PATCHes the same payload back round-trips "***" into the database
		// and silently destroys the real secret (issue #3260).
		preserveMaskedGatewayToken(req.RuntimeConfig, existing.RuntimeConfig)
		rc, _ := json.Marshal(req.RuntimeConfig)
		params.RuntimeConfig = rc
	}
	if req.CustomArgs != nil {
		// A caller that was shown masked args and echoes them back keeps the
		// stored credentials; anything still masked after that is refused.
		stored, err := h.agentCustomArgs(existing)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read existing custom_args")
			return
		}
		restored := agentsecret.RestoreMaskedArgs(*req.CustomArgs, stored)
		if agentsecret.HasMaskedValue(restored) {
			writeError(w, http.StatusBadRequest, maskedCustomArgsError)
			return
		}
		req.CustomArgs = &restored
		ca, _ := json.Marshal(restored)
		params.CustomArgs, params.CustomArgsSealed, err = h.sealAgentCustomArgs(existing.WorkspaceID, ca)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to encrypt agent settings")
			return
		}
	}
	rawMcpConfig, hasMcpConfig := rawFields["mcp_config"]
	shouldClearMcpConfig := hasMcpConfig && bytes.Equal(bytes.TrimSpace(rawMcpConfig), []byte("null"))
	if hasMcpConfig && !shouldClearMcpConfig {
		params.SetMcpConfig = pgtype.Bool{Bool: true, Valid: true}
		params.McpConfig, params.McpConfigSealed, err = h.sealAgentMcpConfig(existing.WorkspaceID, append([]byte(nil), rawMcpConfig...))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to encrypt agent settings")
			return
		}
	}

	// Resolve the runtime that will be in force after this update so the
	// thinking_level validation hits the right provider enum. When the
	// request doesn't move the agent, we still need to load the *current*
	// runtime to validate a thinking_level change. Resolve once and reuse.
	targetRuntimeID := existing.RuntimeID
	targetProvider := ""
	share := existing.ShareRuntime
	if req.ShareRuntime != nil {
		share = *req.ShareRuntime
		params.ShareRuntime = pgtype.Bool{Bool: share, Valid: true}
	}
	if !share {
		targetProvider = service.RecommendedCLI(existing)
		if req.CLI != nil {
			targetProvider, _ = service.NormalizeRecommendedCLI(*req.CLI)
		}
		if targetProvider == "" || (req.RuntimeID != nil && *req.RuntimeID != "") {
			writeError(w, http.StatusBadRequest, "smart strategy requires a CLI and no runtime_id")
			return
		}
		params.RecommendedCli = pgtype.Text{String: targetProvider, Valid: true}
		targetRuntimeID = pgtype.UUID{}
		params.RuntimeMode = pgtype.Text{String: "local", Valid: true}
	} else if req.ShareRuntime != nil || req.CLI != nil {
		if !existing.RuntimeID.Valid && req.RuntimeID == nil {
			writeError(w, http.StatusBadRequest, "fixed strategy requires runtime_id")
			return
		}
		params.RecommendedCli = pgtype.Text{Valid: true}
	}
	if share && req.RuntimeID != nil {
		runtimeUUID, ok := parseUUIDOrBadRequest(w, *req.RuntimeID, "runtime_id")
		if !ok {
			return
		}
		runtime, err := h.Queries.GetAgentRuntimeForWorkspace(r.Context(), db.GetAgentRuntimeForWorkspaceParams{
			ID:          runtimeUUID,
			WorkspaceID: existing.WorkspaceID,
		})
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid runtime_id")
			return
		}
		// Same gate as CreateAgent — prevents UpdateAgent from being used to
		// re-bind an agent onto someone else's private runtime, which would
		// otherwise be a quiet end-run around the CreateAgent check.
		member, ok := h.workspaceMember(w, r, uuidToString(existing.WorkspaceID))
		if !ok {
			return
		}
		if !h.canUseRuntimeForAgent(r, member, runtime) {
			writeError(w, http.StatusForbidden, "this runtime is private; ask its owner to grant you access before moving agents onto it")
			return
		}
		// Task delivery authorizes private runtimes against the agent owner,
		// not the member making this update. Admin management permission must
		// not save a binding that the existing delivery gate will reject.
		if runtime.Visibility == "private" && !service.RuntimeAllowsUser(runtime, existing.OwnerID) {
			writeError(w, http.StatusForbidden, "this runtime is private; its owner must grant the agent owner access")
			return
		}
		params.RuntimeID = runtime.ID
		params.RuntimeMode = pgtype.Text{String: runtime.RuntimeMode, Valid: true}
		targetRuntimeID = runtime.ID
		targetProvider = runtime.Provider
	}
	// Validate the settings the agent will have after this update, not only the
	// fields in the request: a Qoder agent must never be left with settings the
	// bridge refuses at run time.
	runtimeChange := req.RuntimeConfig != nil || req.RuntimeID != nil
	if runtimeChange || req.CustomArgs != nil || req.McpConfig != nil || req.Model != nil || req.ThinkingLevel != nil || req.ServiceTier != nil {
		provider := targetProvider
		if provider == "" {
			var ok bool
			provider, ok = h.resolveAgentProvider(r, existing.WorkspaceID, targetRuntimeID)
			if !ok {
				writeError(w, 400, "cannot resolve agent runtime")
				return
			}
		}
		if req.CustomArgs != nil || req.RuntimeID != nil {
			var customArgs []string
			if req.CustomArgs != nil {
				customArgs = *req.CustomArgs
			} else {
				stored, err := h.agentCustomArgs(existing)
				if err != nil {
					writeError(w, http.StatusInternalServerError, "failed to read existing custom_args")
					return
				}
				customArgs = stored
			}
			if err := agent.ValidateCustomArgs(provider, customArgs); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		if provider == "qoder_cloud" {
			if runtimeChange {
				raw := existing.RuntimeConfig
				if req.RuntimeConfig != nil {
					raw, _ = json.Marshal(req.RuntimeConfig)
				}
				if err := validateQoderAgentConfig(raw); err != nil {
					writeError(w, 400, err.Error())
					return
				}
			}
			overrides, err := h.storedQoderOverrides(existing)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to read agent settings")
				return
			}
			if req.RuntimeID != nil {
				skills, err := h.Queries.ListAgentSkills(r.Context(), existing.ID)
				if err != nil {
					writeError(w, http.StatusInternalServerError, "failed to load agent skills")
					return
				}
				overrides.skills = len(skills)
			}
			if req.CustomArgs != nil {
				overrides.customArgs = len(*req.CustomArgs)
			}
			if req.McpConfig != nil {
				overrides.mcpConfig = *req.McpConfig
			}
			if req.Model != nil {
				overrides.model = *req.Model
			}
			if req.ThinkingLevel != nil {
				overrides.thinkingLevel = *req.ThinkingLevel
			}
			if req.ServiceTier != nil {
				overrides.serviceTier = *req.ServiceTier
			}
			if err := overrides.validate(); err != nil {
				writeError(w, 400, err.Error())
				return
			}
		}
	}
	// Invocation permission (MUL-3963). OWNER-ONLY write: access is the one
	// agent property a workspace admin may NOT change (only the owner decides
	// who can run their agent — the overlay uses the owner's own Composio
	// connection, so admin-authored access would be confusing and unsafe).
	//
	// Non-owner behaviour: a *real* change is rejected with 403 so the contract
	// is explicit and matches the owner-only UI (the picker is read-only for
	// non-owners). A no-op resubmit — an admin editing OTHER fields via a
	// PATCH-as-PUT client that echoes the unchanged permission back — is
	// tolerated (dropped) so it doesn't break legitimate admin edits.
	_, hasPermissionMode := rawFields["permission_mode"]
	_, hasTargets := rawFields["invocation_targets"]
	permissionTouched := hasPermissionMode || hasTargets || req.Visibility != nil
	replacePermissionTargets := false
	invocationAddition := false
	var resolvedPerm resolvedPermission
	if permissionTouched {
		isAgentOwner := h.requestIsUser(r, existing.OwnerID)
		machine := isMachineCredentialActor(r)
		if !isAgentOwner || machine {
			changed, permErr := h.permissionInputChangesAgent(r.Context(), existing, req, hasPermissionMode, hasTargets)
			if permErr != nil {
				writeError(w, http.StatusInternalServerError, "failed to evaluate invocation permission change")
				return
			}
			if changed && machine {
				writeError(w, http.StatusForbidden, "access (permission_mode / invocation_targets) can only be changed by a person, not by an agent run")
				return
			}
			if changed {
				writeError(w, http.StatusForbidden, "only the agent owner can change access (permission_mode / invocation_targets)")
				return
			}
			slog.Debug("update agent: non-owner permission fields matched current state; ignored",
				append(logger.RequestAttrs(r), "agent_id", id)...)
		} else {
			var targetsDTO []AgentInvocationTargetDTO
			if req.InvocationTargets != nil {
				targetsDTO = *req.InvocationTargets
			}
			perm, _, permErr := parsePermissionInput(existing.WorkspaceID, req.PermissionMode, targetsDTO, hasPermissionMode, hasTargets, req.Visibility)
			if permErr != nil {
				writeError(w, http.StatusBadRequest, permErr.Error())
				return
			}
			resolvedPerm = perm
			replacePermissionTargets = true
			params.PermissionMode = pgtype.Text{String: perm.mode, Valid: true}
			params.Visibility = pgtype.Text{String: perm.legacyVisibility(), Valid: true}
			if agentPermissionNeedsCurrentTargets(perm) {
				current, err := h.Queries.ListAgentInvocationTargets(r.Context(), existing.ID)
				if err != nil {
					writeError(w, http.StatusInternalServerError, "failed to load agent invocation targets")
					return
				}
				invocationAddition = agentInvocationMembersAdds(existing.PermissionMode, current, perm)
			}
		}
	}
	if req.Status != nil {
		params.Status = pgtype.Text{String: *req.Status, Valid: true}
	}
	if req.MaxConcurrentTasks != nil {
		if err := validateAgentMaxConcurrentTasks(*req.MaxConcurrentTasks); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		params.MaxConcurrentTasks = pgtype.Int4{Int32: *req.MaxConcurrentTasks, Valid: true}
	}
	if req.Model != nil {
		params.Model = pgtype.Text{String: *req.Model, Valid: true}
	} else if req.RuntimeID != nil && existing.Model.Valid && agent.ModelKnownIncompatibleWithProvider(targetProvider, existing.Model.String) {
		// Model is runtime-native. When moving an agent across known provider
		// families and the caller did not choose a replacement model, clear the
		// old value so the new runtime falls back to its own default instead of
		// receiving an obvious foreign model ID (e.g. Claude Code -> Codex).
		// Unknown/custom model strings are preserved by the helper.
		params.Model = pgtype.Text{String: "", Valid: true}
	}

	// thinking_level handling (MUL-2339). Tri-state semantics:
	//   - field omitted  → leave column alone (COALESCE narg), but if a
	//     runtime change in this same request would make the *existing*
	//     value invalid for the new provider's fixed enum or token syntax,
	//     reject 400. Exact dynamic-catalog compatibility is daemon-owned.
	//   - field set to "" → explicit clear (run ClearAgentThinkingLevel post-update)
	//   - field set to value → validate against the target runtime's fixed enum
	//     or dynamic-token syntax; reject literal-invalid with 400. Per-model
	//     combination checks run in the daemon at execution time, not here.
	shouldClearThinkingLevel := false
	if req.ThinkingLevel != nil {
		value := *req.ThinkingLevel
		if value == "" {
			shouldClearThinkingLevel = true
		} else {
			// Need the target runtime's provider to validate. Re-fetch only when
			// we haven't already loaded it above (i.e. the request didn't change
			// runtime_id), to keep the no-change path one DB roundtrip.
			provider := targetProvider
			if provider == "" {
				var ok bool
				provider, ok = h.resolveAgentProvider(r, existing.WorkspaceID, targetRuntimeID)
				if !ok {
					writeError(w, http.StatusInternalServerError, "failed to resolve runtime for thinking_level validation")
					return
				}
			}
			if !agent.IsKnownThinkingValue(provider, value) {
				writeError(w, http.StatusBadRequest, thinkingLevelRejection(provider, value))
				return
			}
			switch h.acpThinkingDecision(r.Context(), provider, targetRuntimeID, effectiveModelValue(params, existing), value) {
			case acpEffortAbsent:
				writeError(w, http.StatusBadRequest, thinkingCapabilityRejection(provider))
				return
			case acpEffortUnknown:
				writeError(w, http.StatusBadRequest, thinkingCapabilityUnknownRejection(provider))
				return
			}
			params.ThinkingLevel = pgtype.Text{String: value, Valid: true}
		}
	} else if req.RuntimeID != nil && existing.ThinkingLevel.Valid && existing.ThinkingLevel.String != "" {
		// Runtime is changing but the caller didn't touch thinking_level.
		// If the existing value is not in the new provider's enum at all,
		// preserving it would smuggle a literal-invalid token to the daemon.
		// Hold the same line as the explicit-set path: always 400 on
		// literal-invalid, never silently coerce. The caller can either
		// pass `thinking_level: ""` to clear or pick a value valid for the
		// new runtime.
		provider := targetProvider
		if provider == "" {
			var ok bool
			provider, ok = h.resolveAgentProvider(r, existing.WorkspaceID, targetRuntimeID)
			if !ok {
				writeError(w, http.StatusInternalServerError, "failed to resolve runtime for thinking_level validation")
				return
			}
		}
		if !agent.IsKnownThinkingValue(provider, existing.ThinkingLevel.String) {
			writeError(w, http.StatusBadRequest, existingThinkingLevelRejection(provider, existing.ThinkingLevel.String))
			return
		}
		switch h.acpThinkingDecision(r.Context(), provider, targetRuntimeID, effectiveModelValue(params, existing), existing.ThinkingLevel.String) {
		case acpEffortAbsent:
			writeError(w, http.StatusBadRequest, existingThinkingCapabilityRejection(provider, existing.ThinkingLevel.String))
			return
		case acpEffortUnknown:
			writeError(w, http.StatusBadRequest, existingThinkingCapabilityUnknownRejection(provider, existing.ThinkingLevel.String))
			return
		}
	}

	// Same combination check as CreateAgent, but against the state the request
	// actually lands on: a cleared model with a carried-over effort, or a new
	// effort on an agent that never had a model, are both the invalid pair. The
	// caller can always recover by pinning a model or clearing the level, so
	// this cannot lock an agent out of editing (MUL-7412).
	if effectiveThinking := effectiveThinkingLevel(params, existing, shouldClearThinkingLevel); effectiveThinking != "" &&
		strings.TrimSpace(effectiveModelValue(params, existing)) == "" {
		provider := targetProvider
		if provider == "" {
			var ok bool
			provider, ok = h.resolveAgentProvider(r, existing.WorkspaceID, targetRuntimeID)
			if !ok {
				writeError(w, http.StatusInternalServerError, "failed to resolve runtime for thinking_level validation")
				return
			}
		}
		if agent.ThinkingLevelRejectedWithoutModel(provider) {
			writeError(w, http.StatusBadRequest, thinkingNeedsExplicitModelRejection(provider))
			return
		}
	}

	shouldClearServiceTier := false
	if req.ServiceTier != nil {
		value := *req.ServiceTier
		if value == "" {
			shouldClearServiceTier = true
		} else {
			provider := targetProvider
			if provider == "" {
				var ok bool
				provider, ok = h.resolveAgentProvider(r, existing.WorkspaceID, targetRuntimeID)
				if !ok {
					writeError(w, http.StatusInternalServerError, "failed to resolve runtime for service_tier validation")
					return
				}
			}
			if !agent.IsKnownServiceTier(provider, value) {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("service_tier %q is not a recognised value for runtime %q", value, provider))
				return
			}
			params.ServiceTier = pgtype.Text{String: value, Valid: true}
		}
	} else if req.RuntimeID != nil && existing.ServiceTier.Valid && existing.ServiceTier.String != "" {
		provider := targetProvider
		if provider == "" {
			var ok bool
			provider, ok = h.resolveAgentProvider(r, existing.WorkspaceID, targetRuntimeID)
			if !ok {
				writeError(w, http.StatusInternalServerError, "failed to resolve runtime for service_tier validation")
				return
			}
		}
		if !agent.IsKnownServiceTier(provider, existing.ServiceTier.String) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf(
				"existing service_tier %q is not valid for runtime %q; pass service_tier=\"\" to clear or set a value valid for the new runtime",
				existing.ServiceTier.String, provider,
			))
			return
		}
	}

	// composio_toolkit_allowlist handling (MUL-3869). Tri-state semantics
	// mirror thinking_level (see above): omitted → no change, null →
	// ClearAgentComposioToolkitAllowlist, slice → wholesale replace.
	//
	// Owner-only WRITE. The caller is already past canManageAgent, which lets
	// workspace owner/admins through alongside the agent owner — but the
	// Composio overlay uses the agent OWNER's connection (MUL-3963), so an
	// admin editing someone else's allowlist would silently reshape what the
	// OWNER exposes through their own connected apps, confusing the owner
	// about what their agent surfaces. Keep it owner-only.
	// Drop the field with a debug log instead of erroring so an over-eager
	// UI that sends the whole agent payload back on every save (PATCH-as-PUT)
	// keeps working — same "silent ignore" stance the issue calls out, and
	// the same one mcp_config takes for the broader admin pattern.
	shouldClearComposioAllowlist := false
	if _, hasAllowlist := rawFields["composio_toolkit_allowlist"]; hasAllowlist {
		isAgentOwner := h.requestIsUser(r, existing.OwnerID)
		if !h.composioMCPAppsEnabled(r.Context()) {
			slog.Debug("update agent: composio_toolkit_allowlist write dropped because feature flag is disabled",
				append(logger.RequestAttrs(r), "agent_id", id)...)
		} else if !isAgentOwner {
			slog.Debug("update agent: composio_toolkit_allowlist write by non-owner silently dropped",
				append(logger.RequestAttrs(r), "agent_id", id)...)
		} else if req.ComposioToolkitAllowlist == nil {
			// JSON null → explicit clear via the dedicated query.
			shouldClearComposioAllowlist = true
		} else {
			// Normalise (trim/lowercase/dedupe). Empty slice is preserved as
			// an empty TEXT[] so the persisted value distinguishes "owner
			// cleared every toolkit" from "owner has never opened the
			// integration" (the dispatch path treats both as "no overlay"
			// either way, but the column tells UX whether to show a primed
			// vs empty picker).
			params.ComposioToolkitAllowlist = normaliseComposioToolkitAllowlist(*req.ComposioToolkitAllowlist)
		}
	}

	if h.submitInstructionChange(w, r, existing, req, rawFields) {
		return
	}
	if !h.verifyAgentUpdate(w, r, existing, targetRuntimeID, req, rawMcpConfig, hasMcpConfig) {
		return
	}

	// Paid feature check after every permission and validation check above.
	var invocationAdmission featureAdmission
	if invocationAddition {
		if invocationAdmission, ok = h.requireFeatureAddition(w, r, existing.WorkspaceID, entitlement.FeatureAgentInvocationMembers, agentInvocationOpAddMembers); !ok {
			return
		}
	}

	// Only binding writes need this transaction. Hold the same runtime lock as
	// revocation until the new binding commits; a preflight-only check is stale
	// as soon as a public runtime becomes private.
	updateQueries := h.Queries
	var bindingTx pgx.Tx
	// Set when queued/deferred rows were re-stamped, so the new runtime's daemon
	// is woken after commit instead of waiting out its empty-claim cache.
	var pendingMovedTo pgtype.UUID
	if req.RuntimeID != nil {
		member, ok := h.workspaceMember(w, r, uuidToString(existing.WorkspaceID))
		if !ok {
			return
		}
		bindingTx, err = h.TxStarter.Begin(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to start agent binding transaction")
			return
		}
		defer bindingTx.Rollback(r.Context())
		updateQueries = h.Queries.WithTx(bindingTx)
		if _, err := updateQueries.LockWorkspaceForChatSessionCreate(r.Context(), existing.WorkspaceID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusNotFound, "workspace not found")
			} else {
				writeError(w, http.StatusInternalServerError, "failed to lock workspace")
			}
			return
		}
		runtime, err := updateQueries.LockAgentRuntimeForAccessChange(r.Context(), params.RuntimeID)
		if err != nil || runtime.WorkspaceID != existing.WorkspaceID {
			writeError(w, http.StatusBadRequest, "invalid runtime_id")
			return
		}
		if !h.canUseRuntimeForAgent(r, member, runtime) {
			writeError(w, http.StatusForbidden, "this runtime is private; ask its owner to grant you access before moving agents onto it")
			return
		}
		if runtime.Visibility == "private" && !service.RuntimeAllowsUser(runtime, existing.OwnerID) {
			writeError(w, http.StatusForbidden, "the agent owner does not have access to this runtime")
			return
		}
		params.RuntimeMode = pgtype.Text{String: runtime.RuntimeMode, Valid: true}

		// Runtime row, then agent row: the order teardown and revocation use.
		// FOR UPDATE waits out an enqueue holding the agent FOR KEY SHARE, so its
		// row is committed with the old runtime before the re-stamp below sees it.
		locked, err := updateQueries.GetAgentForUpdate(r.Context(), existing.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to lock agent")
			return
		}
		if locked.RuntimeID != runtime.ID {
			reassignment, err := updateQueries.ReassignPendingAgentTasksToRuntime(r.Context(), db.ReassignPendingAgentTasksToRuntimeParams{
				AgentID:      existing.ID,
				NewRuntimeID: runtime.ID,
			})
			if err != nil {
				slog.Warn("update agent: reassign pending tasks failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
				writeError(w, http.StatusInternalServerError, "failed to move queued tasks to the new runtime")
				return
			}
			if !reassignment.FenceOk {
				writeError(w, http.StatusConflict, "the agent or runtime was removed while switching runtimes")
				return
			}
			pendingMovedTo = runtime.ID
		}
	}
	updated, err := updateQueries.UpdateAgent(r.Context(), params)
	if err != nil {
		// A rename onto another active agent's name — mirror CreateAgent and
		// return a clear conflict instead of a 500 that leaks the raw index
		// name.
		if isAgentNameConflict(err) {
			name := ""
			if req.Name != nil {
				name = *req.Name
			}
			writeError(w, http.StatusConflict, fmt.Sprintf("an agent named %q already exists in this workspace", name))
			return
		}
		slog.Warn("update agent failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
		writeError(w, http.StatusInternalServerError, "failed to update agent")
		return
	}

	if bindingTx != nil {
		if err := bindingTx.Commit(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to commit agent binding")
			return
		}
		if pendingMovedTo.Valid {
			// Runs held for the old machine wait for a verification that may no
			// longer be needed, or for another machine's now.
			held, err := h.Queries.ListHeldTasksForAgent(r.Context(), existing.ID)
			if err == nil {
				err = h.TaskService.RecheckHeldRuns(r.Context(), held)
			}
			if err != nil {
				slog.Warn("update agent: recheck held runs failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
			}
			h.TaskService.NotifyRuntimeMayHaveWork(pendingMovedTo)
		}
	}
	// A cap change can make the agent's queued work claimable right away
	// (#10455). Nudge its runtime now that the write is visible, as a runtime
	// cap change does, instead of leaving the queue to the daemon's next poll.
	// A runtime switch above already woke the same runtime.
	capChanged := req.MaxConcurrentTasks != nil && *req.MaxConcurrentTasks != existing.MaxConcurrentTasks
	if capChanged && updated.RuntimeID.Valid && updated.RuntimeID != pendingMovedTo && h.TaskService != nil {
		h.TaskService.NotifyRuntimeCapacityChanged(updated.RuntimeID)
	}

	// Nullable runtime overrides: null/empty in the request means explicitly
	// clear the field. COALESCE in UpdateAgent cannot set a column to NULL, so
	// mcp_config, thinking_level, and service_tier use dedicated clear queries.
	if shouldClearMcpConfig {
		updated, err = h.Queries.ClearAgentMcpConfig(r.Context(), updated.ID)
		if err != nil {
			slog.Warn("clear agent mcp_config failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
			writeError(w, http.StatusInternalServerError, "failed to clear mcp_config")
			return
		}
	}
	if shouldClearThinkingLevel {
		updated, err = h.Queries.ClearAgentThinkingLevel(r.Context(), updated.ID)
		if err != nil {
			slog.Warn("clear agent thinking_level failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
			writeError(w, http.StatusInternalServerError, "failed to clear thinking_level")
			return
		}
	}
	if shouldClearServiceTier {
		updated, err = h.Queries.ClearAgentServiceTier(r.Context(), updated.ID)
		if err != nil {
			slog.Warn("clear agent service_tier failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
			writeError(w, http.StatusInternalServerError, "failed to clear service_tier")
			return
		}
	}
	if shouldClearComposioAllowlist {
		updated, err = h.Queries.ClearAgentComposioToolkitAllowlist(r.Context(), updated.ID)
		if err != nil {
			slog.Warn("clear agent composio_toolkit_allowlist failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
			writeError(w, http.StatusInternalServerError, "failed to clear composio_toolkit_allowlist")
			return
		}
	}
	if shouldClearComposioAllowlist || params.ComposioToolkitAllowlist != nil {
		if err := syncAgentAppsFromAllowlist(r.Context(), h.Queries, updated, params.ComposioToolkitAllowlist, parseUUID(requestUserID(r))); err != nil {
			slog.Warn("update agent: sync agent apps failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
			writeError(w, http.StatusInternalServerError, "failed to update agent apps")
			return
		}
	}

	// Invocation targets (MUL-3963): replace wholesale when the owner touched
	// permission. Done after the row update so a permission_mode flip and its
	// targets land together.
	if replacePermissionTargets {
		if err := h.replaceInvocationTargets(r.Context(), updated.ID, parseUUID(requestUserID(r)), resolvedPerm.targets); err != nil {
			slog.Warn("update agent: persist invocation targets failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
			writeError(w, http.StatusInternalServerError, "failed to update invocation targets")
			return
		}
	}
	invocationAdmission.admitted(r.Context())

	resp := h.agentToResponse(updated)
	if viewer, ok := ctxMember(r.Context()); ok && !updated.ShareRuntime && !isMachineCredentialActor(r) {
		h.attachRuntimeConfigSummaryForMember(r.Context(), &resp, updated, viewer)
	}
	if err := h.enrichAgentResponseWithTargets(r.Context(), &resp, updated.ID); err != nil {
		slog.Warn("update agent: load invocation targets for response failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
		writeError(w, http.StatusInternalServerError, "failed to load agent invocation targets")
		return
	}
	// agentToResponse always initialises Skills as []; junction-table rows
	// are untouched by the SQL update, so we reload them here to keep the
	// response (and the broadcast that mirrors it) in sync with reality.
	// Without this, callers see "skills": [] after every metadata-only
	// update and assume their bindings were cleared — see #3459.
	if err := h.attachAgentSkills(r, &resp, updated.ID); err != nil {
		slog.Warn("load agent skills after update failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
		writeError(w, http.StatusInternalServerError, "failed to load agent skills")
		return
	}
	slog.Info("agent updated", append(logger.RequestAttrs(r), "agent_id", id, "workspace_id", uuidToString(updated.WorkspaceID))...)
	userID := requestUserID(r)
	actorType, actorID := h.resolveActor(r, userID, uuidToString(updated.WorkspaceID))
	h.publish(protocol.EventAgentStatus, uuidToString(updated.WorkspaceID), actorType, actorID, map[string]any{"agent": broadcastAgentResponse(resp)})
	// Workspace admins / non-owner members pass canManageAgent for legitimate
	// admin actions (e.g. bulk reassigning agents off a leaving member's
	// runtime), but they must not learn more from the mutation response than
	// GET /api/agents/{id} shows them.
	h.redactAgentMutationResponse(r, updated, actorType, userID, &resp)
	if h.composioMCPAppsEnabled(r.Context()) && !h.requestIsUser(r, updated.OwnerID) {
		redactComposioToolkitAllowlist(&resp)
	}
	writeJSON(w, http.StatusOK, resp)
}

// attachAgentSkills populates resp.Skills from the agent_skill junction
// table for the given agent, as the request may see them (see
// agentSkillSummaryFor). agentToResponse zeros the field;
// mutation handlers that don't refresh it would otherwise serve a misleading
// empty array on every successful response (#3459).
func (h *Handler) attachAgentSkills(r *http.Request, resp *AgentResponse, agentID pgtype.UUID) error {
	skills, err := h.Queries.ListAgentSkillSummaries(r.Context(), agentID)
	if err != nil {
		return err
	}
	if len(skills) == 0 {
		return nil
	}
	viewer, err := h.skillViewerFor(r, parseUUID(resp.WorkspaceID))
	if err != nil {
		return err
	}
	out := make([]AgentSkillSummary, len(skills))
	for i, s := range skills {
		access := skillAccessOfSummary(s.ID, s.CreatedBy, s.Visibility, s.VisibleTo)
		out[i] = agentSkillSummaryFor(viewer, access, s.Name, s.Description, s.Enabled)
	}
	resp.Skills = out
	return nil
}

// resolveAgentProvider returns the provider name for the runtime that
// will own this agent after the in-flight update applies. Used by the
// thinking_level validator so a runtime/model swap and a level swap
// validated in the same request both consult the same provider.
func (h *Handler) resolveAgentProvider(r *http.Request, workspaceID pgtype.UUID, runtimeID pgtype.UUID) (string, bool) {
	rt, err := h.Queries.GetAgentRuntimeForWorkspace(r.Context(), db.GetAgentRuntimeForWorkspaceParams{
		ID:          runtimeID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		return "", false
	}
	return rt.Provider, true
}

// thinkingNeedsExplicitModelRejection is the copy for a level that is valid for
// the runtime but cannot be stored without a model. It names both ways out so
// the caller does not have to guess that clearing is allowed.
func thinkingNeedsExplicitModelRejection(provider string) string {
	return fmt.Sprintf(
		"runtime %q resolves its own default model, so a reasoning effort needs an explicit model; set model or pass thinking_level=\"\" to clear",
		provider,
	)
}

// effectiveModelValue is the model the update lands on: the requested value
// when this request sets one (including an explicit clear), otherwise what the
// agent already holds.
func effectiveModelValue(params db.UpdateAgentParams, existing db.Agent) string {
	if params.Model.Valid {
		return params.Model.String
	}
	return existing.Model.String
}

// effectiveThinkingLevel is the effort the update lands on. An explicit clear
// wins over everything; otherwise a value set by this request wins over the
// stored one, which is carried when the field was omitted.
func effectiveThinkingLevel(params db.UpdateAgentParams, existing db.Agent, cleared bool) string {
	if cleared {
		return ""
	}
	if params.ThinkingLevel.Valid {
		return params.ThinkingLevel.String
	}
	if existing.ThinkingLevel.Valid {
		return existing.ThinkingLevel.String
	}
	return ""
}

// thinkingLevelRejection explains why the target runtime will not take this
// thinking_level. Two different failures used to share one sentence: a token
// the runtime's catalog doesn't list, and a runtime with no reasoning control
// at all. The second one made "high" look like a spelling mistake and sent
// users hunting for a value that does not exist for that runtime (MUL-5770),
// so it now names the capability gap instead.
func thinkingLevelRejection(provider, value string) string {
	if !agent.ThinkingControlSupported(provider) {
		return thinkingCapabilityRejection(provider)
	}
	return fmt.Sprintf("thinking_level %q is not a recognised value for runtime %q", value, provider)
}

// existingThinkingCapabilityRejection is the carry-over path's capability
// sentence — same answer as thinkingCapabilityRejection, but it names the value
// already on the agent and the escape hatch that clears it.
func existingThinkingCapabilityRejection(provider, value string) string {
	return fmt.Sprintf(
		"runtime %q does not support a per-agent reasoning effort; pass thinking_level=\"\" to clear the existing %q",
		provider, value,
	)
}

// thinkingCapabilityUnknownRejection covers the ambiguous case: the provider
// name does not say which binary is installed and no catalog has been reported
// yet, so we can neither confirm nor deny the capability.
//
// It deliberately does NOT reuse the "does not support" sentence. That claim
// would be actively wrong for a jcode runtime — sending its owner off to look
// for a limitation that does not exist — whereas naming the missing evidence
// points at the thing that resolves it.
func thinkingCapabilityUnknownRejection(provider string) string {
	return fmt.Sprintf(
		"cannot confirm whether runtime %q supports a per-agent reasoning effort: it has not reported a model catalog yet. Open the model picker for this runtime to trigger discovery and retry, or leave thinking_level empty to use the runtime default",
		provider,
	)
}

// existingThinkingCapabilityUnknownRejection is the carry-over path's version of
// the same answer: it names the value already on the agent and the escape hatch.
func existingThinkingCapabilityUnknownRejection(provider, value string) string {
	return fmt.Sprintf(
		"cannot confirm whether runtime %q supports a per-agent reasoning effort: it has not reported a model catalog yet. Pass thinking_level=\"\" to clear the existing %q, or retry once the runtime has reported its models",
		provider, value,
	)
}

// thinkingCapabilityRejection is the "this runtime has no reasoning dial"
// sentence. Split out because the same answer can now be reached two ways: from
// the provider name alone, or — for ACP-catalog providers, where the provider
// name is not decisive — from a discovered catalog that advertises no effort.
func thinkingCapabilityRejection(provider string) string {
	return fmt.Sprintf(
		"runtime %q does not support a per-agent reasoning effort; leave thinking_level empty to use the runtime default",
		provider,
	)
}

// acpEffortEvidence is what the discovered model catalog says about a runtime's
// reasoning-effort support.
type acpEffortEvidence int

const (
	// acpEffortUnknown — no catalog has been discovered for this runtime.
	//
	// This is NOT a transient cold-start state. The catalog is written only by
	// ReportModelListResult, i.e. only after a client explicitly asks for a
	// model list, so a caller who never opens a model picker (pure CLI use) can
	// sit here indefinitely. Treating unknown as "supported" is therefore not a
	// brief window — it is a permanent hole for anyone who works this way.
	acpEffortUnknown acpEffortEvidence = iota
	// acpEffortAbsent — a catalog exists and no model in it advertises an effort.
	acpEffortAbsent
	// acpEffortPresent — a catalog exists and at least one model advertises one.
	acpEffortPresent
)

// ambiguousACPEffortProviders are providers whose name does not determine which
// binary is actually installed, so "not discovered yet" cannot be read as
// "supported".
//
// `hermes` is the only one: it covers jcode (advertises an effort and applies
// it) and Hermes Agent (advertises none). reasonix is deliberately absent — that
// provider means one binary, which does support an effort, so an undiscovered
// reasonix runtime is safely allowed rather than blocked before its first
// discovery.
var ambiguousACPEffortProviders = map[string]bool{
	"hermes": true,
}

// acpThinkingDecision answers whether this runtime may carry a thinking level,
// consulting the model catalog its daemon reported.
//
// acpEffortPresent means "allow". Providers outside the ACP-catalog set, and
// unambiguous ACP providers with no catalog yet, are reported as present — their
// capability is already settled by the provider name. Only an ambiguous provider
// turns an undiscovered catalog into a refusal, because for those the name
// genuinely does not answer the question and guessing "yes" is what let a Hermes
// Agent user persist a level the daemon would later drop.
func partialEffortCatalogKey(runtimeID string) string {
	return "partial-effort:" + runtimeID
}

func (h *Handler) acpThinkingDecision(ctx context.Context, provider string, runtimeID pgtype.UUID, model, level string) acpEffortEvidence {
	if !agent.UsesACPCatalogThinking(provider) {
		return acpEffortPresent
	}
	snapshot, partial := h.currentModelCatalog(ctx, uuidToString(runtimeID), provider)
	if partial {
		for _, entry := range snapshot.Models {
			if model == "" && !entry.Default || model != "" && entry.ID != model {
				continue
			}
			if entry.Thinking != nil {
				for _, option := range entry.Thinking.SupportedLevels {
					if option.Value == level {
						return acpEffortPresent
					}
				}
			}
			break
		}
		return acpEffortUnknown
	}
	if snapshot == nil || len(snapshot.Models) == 0 {
		if ambiguousACPEffortProviders[provider] {
			return acpEffortUnknown
		}
		return acpEffortPresent
	}
	for _, m := range snapshot.Models {
		if m.Thinking != nil && len(m.Thinking.SupportedLevels) > 0 {
			return acpEffortPresent
		}
	}
	return acpEffortAbsent
}

// existingThinkingLevelRejection is thinkingLevelRejection for the carry-over
// path, where the caller changed runtime without touching a level the new
// runtime cannot take. Both branches point at the same escape hatch, so the
// user does not have to guess that clearing is allowed.
func existingThinkingLevelRejection(provider, value string) string {
	if !agent.ThinkingControlSupported(provider) {
		return existingThinkingCapabilityRejection(provider, value)
	}
	return fmt.Sprintf(
		"existing thinking_level %q is not valid for runtime %q; pass thinking_level=\"\" to clear or set a value valid for the new runtime",
		value, provider,
	)
}

func (h *Handler) ArchiveAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	agent, ok := h.loadAgentForUser(w, r, id)
	if !ok {
		return
	}
	if !h.canManageAgent(w, r, agent) {
		return
	}
	if agent.ArchivedAt.Valid {
		writeError(w, http.StatusConflict, "agent is already archived")
		return
	}

	// Mika is the one product-defined agent a workspace may archive; the Mika
	// bootstrap refuses to provision past an archived one. Other system agents
	// are runtime infrastructure with no lifecycle of their own.
	if agent.SystemKey.Valid && agent.SystemKey.String != "" && agent.SystemKey.String != service.MikaSystemKey {
		writeError(w, http.StatusBadRequest, "this agent is built into Multica and cannot be archived")
		return
	}

	userID := requestUserID(r)
	archived, err := h.Queries.ArchiveAgent(r.Context(), db.ArchiveAgentParams{
		ID:         agent.ID,
		ArchivedBy: parseUUID(userID),
	})
	if err != nil {
		slog.Warn("archive agent failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
		writeError(w, http.StatusInternalServerError, "failed to archive agent")
		return
	}

	// Cancel all pending/active tasks for this agent. The cancel and its
	// delegated-failure settlement commit together — a settlement issued after
	// the cancel committed could never be repaired. Chat tasks publish
	// task:cancelled after commit for chat lifecycle consumers; the aggregate
	// agent:archived event below remains unchanged.
	if _, err := h.TaskService.CancelTasksForArchivedAgent(r.Context(), agent.ID); err != nil {
		slog.Warn("cancel agent tasks on archive failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
	}

	wsID := uuidToString(archived.WorkspaceID)
	slog.Info("agent archived", append(logger.RequestAttrs(r), "agent_id", id, "workspace_id", wsID)...)
	resp := h.agentToResponse(archived)
	if err := h.attachAgentSkills(r, &resp, archived.ID); err != nil {
		slog.Warn("load agent skills after archive failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
		writeError(w, http.StatusInternalServerError, "failed to load agent skills")
		return
	}
	actorType, actorID := h.resolveActor(r, userID, wsID)
	h.publish(protocol.EventAgentArchived, wsID, actorType, actorID, map[string]any{"agent": broadcastAgentResponse(resp)})
	h.redactAgentMutationResponse(r, archived, actorType, userID, &resp)
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) RestoreAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	agent, ok := h.loadAgentForUser(w, r, id)
	if !ok {
		return
	}
	if !h.canManageAgent(w, r, agent) {
		return
	}
	if !agent.ArchivedAt.Valid {
		writeError(w, http.StatusConflict, "agent is not archived")
		return
	}

	restored, err := h.Queries.RestoreAgent(r.Context(), agent.ID)
	if err != nil {
		// Archiving freed the name, so an active agent may have taken it since.
		if isAgentNameConflict(err) {
			writeError(w, http.StatusConflict, fmt.Sprintf("an active agent named %q already exists in this workspace; rename one of them before restoring", agent.Name))
			return
		}
		slog.Warn("restore agent failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
		writeError(w, http.StatusInternalServerError, "failed to restore agent")
		return
	}

	wsID := uuidToString(restored.WorkspaceID)
	slog.Info("agent restored", append(logger.RequestAttrs(r), "agent_id", id, "workspace_id", wsID)...)
	resp := h.agentToResponse(restored)
	if err := h.attachAgentSkills(r, &resp, restored.ID); err != nil {
		slog.Warn("load agent skills after restore failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
		writeError(w, http.StatusInternalServerError, "failed to load agent skills")
		return
	}
	userID := requestUserID(r)
	actorType, actorID := h.resolveActor(r, userID, wsID)
	h.publish(protocol.EventAgentRestored, wsID, actorType, actorID, map[string]any{"agent": broadcastAgentResponse(resp)})
	h.redactAgentMutationResponse(r, restored, actorType, userID, &resp)
	writeJSON(w, http.StatusOK, resp)
}

// CancelAgentTasks bulk-cancels every active task (queued/dispatched/running)
// belonging to an agent. Powers the agents-list "Cancel all tasks" row
// action. Same permission gate as archive (canManageAgent — owner or
// workspace admin/owner). Each cancelled row triggers a task:cancelled WS
// event so connected clients clear their live cards immediately.
//
// Note: a `running` task on the daemon side won't actually halt for up to
// ~5 seconds (daemon polls GetTaskStatus on that interval). The DB row is
// marked cancelled instantly, but the child process keeps going briefly;
// see daemon/daemon.go:919-942 for the polling loop. Surface this in the
// confirm-dialog copy so users aren't surprised by trailing transcript
// lines.
type cancelAgentTasksResponse struct {
	Cancelled int `json:"cancelled"`
}

func (h *Handler) CancelAgentTasks(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	agent, ok := h.loadAgentForUser(w, r, id)
	if !ok {
		return
	}
	if !h.canManageAgent(w, r, agent) {
		return
	}

	cancelled, err := h.TaskService.CancelTasksForAgent(r.Context(), parseUUID(id))
	if err != nil {
		slog.Warn("cancel agent tasks failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
		writeError(w, http.StatusInternalServerError, "failed to cancel tasks")
		return
	}

	slog.Info("agent tasks cancelled",
		append(logger.RequestAttrs(r), "agent_id", id, "count", len(cancelled))...)
	writeJSON(w, http.StatusOK, cancelAgentTasksResponse{Cancelled: len(cancelled)})
}

// HeaderAgentTasksNextCursor preserves the array response used by installed clients.
// An absent header means this is the last page.
const HeaderAgentTasksNextCursor = "X-Agent-Tasks-Next-Cursor"

const defaultAgentTasksLimit = 200
const maxAgentTasksLimit = 200

func (h *Handler) ListAgentTasks(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	agent, ok := h.loadAgentForUser(w, r, id)
	if !ok {
		return
	}
	// Run history is part of the private-agent gate ("查看历史会话"). Same
	// 403 semantics as GetAgent.
	workspaceID := uuidToString(agent.WorkspaceID)
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	if !h.canAccessPrivateAgent(r.Context(), agent, actorType, actorID, workspaceID) {
		writeError(w, http.StatusForbidden, "you do not have access to this agent")
		return
	}

	includeUsage := false
	switch raw := strings.TrimSpace(r.URL.Query().Get("include_usage")); raw {
	case "", "false":
	case "true":
		includeUsage = true
	default:
		writeError(w, http.StatusBadRequest, "include_usage must be true or false")
		return
	}

	limit := defaultAgentTasksLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = min(n, maxAgentTasksLimit)
	}
	// An infinite upper bound gives both first and subsequent pages an indexed
	// tuple comparison, without an optional-cursor OR in the query plan.
	beforeCreatedAt := pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true}
	beforeID := agent.ID
	if raw := r.URL.Query().Get("before"); raw != "" {
		beforeCreatedAt, beforeID = parseTranscriptCursor(raw)
		if !beforeCreatedAt.Valid || !beforeID.Valid {
			writeError(w, http.StatusBadRequest, "invalid before cursor")
			return
		}
	}
	// Run history is a display read the client refetches after task events, so
	// it reads the replica when one is configured; the access checks above and
	// the redaction below still read primary. A lagging replica can show a run's
	// previous state until the next task event refetches it.
	rows, err := dbreader.Read(r.Context(), h.ReadSelector, dbreader.BusinessAgentTasks, dbreader.EventualConsistency,
		func(ctx context.Context, q *db.Queries) ([]db.ListAgentTasksRow, error) {
			return q.ListAgentTasks(ctx, db.ListAgentTasksParams{
				AgentID: agent.ID, BeforeCreatedAt: beforeCreatedAt, BeforeID: beforeID,
				PageLimit: int32(limit + 1),
			})
		})
	if err != nil {
		if writeQueryCancellation(w, r, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to list agent tasks")
		return
	}

	nextCursor := ""
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		nextCursor = transcriptCursor(last.CreatedAt.Time, last.ID)
	}
	// Run history does not return a run's final output: the query leaves result
	// unread, so every row answers "result": null. One issue's runs, read
	// through ListTasksByIssue, still carry it.
	tasks := make([]db.AgentTaskQueue, len(rows))
	for i, row := range rows {
		// The conversion compiles only while the query names every column of
		// the table, so a new column cannot silently go missing from history.
		tasks[i] = db.AgentTaskQueue(row)
	}
	resp := make([]AgentTaskResponse, len(tasks))
	var taskIDs []pgtype.UUID
	if includeUsage {
		taskIDs = make([]pgtype.UUID, len(tasks))
	}
	for i, t := range tasks {
		resp[i] = taskToResponse(t, workspaceID)
		if includeUsage {
			taskIDs[i] = t.ID
		}
	}
	h.hydrateTaskRuntimeIdentity(r.Context(), agent.WorkspaceID, tasks, resp)
	if err := h.redactForeignChatTaskContent(r.Context(), h.privateViewerID(r), tasks, resp); err != nil {
		if writeQueryCancellation(w, r, err) {
			return
		}
		slog.Warn("list agent tasks: resolve chat owners failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
		writeError(w, http.StatusInternalServerError, "failed to list agent tasks")
		return
	}
	if err := h.redactHiddenDocTasks(r.Context(), agent.WorkspaceID, h.privateViewerID(r), tasks, resp); err != nil {
		if writeQueryCancellation(w, r, err) {
			return
		}
		slog.Warn("list agent tasks: resolve doc visibility failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
		writeError(w, http.StatusInternalServerError, "failed to list agent tasks")
		return
	}
	h.hydrateTaskSupplementMetadata(r.Context(), r, agent.WorkspaceID, tasks, resp)
	if err := h.redactHiddenProjectTasks(r, workspaceID, tasks, resp); err != nil {
		if writeQueryCancellation(w, r, err) {
			return
		}
		slog.Warn("list agent tasks: resolve project access failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
		writeError(w, http.StatusInternalServerError, "failed to list agent tasks")
		return
	}
	h.hydrateTaskAttributions(r.Context(), attributionsOf(resp))
	if includeUsage {
		if err := h.hydrateAgentTaskUsage(r.Context(), taskIDs, resp); err != nil {
			if writeQueryCancellation(w, r, err) {
				return
			}
			slog.Warn("list agent task usage failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
			writeError(w, http.StatusInternalServerError, "failed to list agent task usage")
			return
		}
	}

	if writeQueryCancellation(w, r, r.Context().Err()) {
		return
	}
	if nextCursor != "" {
		w.Header().Set(HeaderAgentTasksNextCursor, nextCursor)
	}
	writeJSON(w, http.StatusOK, resp)
}

// AgentActivityBucket is one day-bucketed throughput sample for the
// Agents-list ACTIVITY sparkline. bucket_at is midnight UTC of the day.
type AgentActivityBucket struct {
	AgentID        string  `json:"agent_id"`
	BucketAt       string  `json:"bucket_at"`
	TaskCount      int32   `json:"task_count"`
	FailedCount    int32   `json:"failed_count"`
	CompletedCount int32   `json:"completed_count"`
	CancelledCount int32   `json:"cancelled_count"`
	DurationMs     float64 `json:"duration_ms"`
	DurationCount  int32   `json:"duration_count"`
}

// AgentRunCount is the trailing-30-day total task run count per agent,
// powering the Agents-list RUNS column.
type AgentRunCount struct {
	AgentID  string `json:"agent_id"`
	RunCount int32  `json:"run_count"`
}

// WorkspaceWorkingAgent is the privacy-safe agent summary returned by the
// workspace working-agents endpoint. It deliberately carries only display
// information plus the current running-task count and referenced issue ids;
// full AgentResponse fields include runtime and integration configuration that
// this chip does not need.
type WorkspaceWorkingAgent struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	AvatarURL        *string  `json:"avatar_url"`
	RunningTaskCount int32    `json:"running_task_count"`
	IssueIDs         []string `json:"issue_ids"`
}

// ListWorkspaceWorkingAgents returns currently working user-authored agents in
// the workspace, independent of issue filters or Table pagination. The
// optional type query selects issue, autopilot, or chat work; omitting it keeps
// the all-sources projection. scope=mine narrows issue work to the authenticated
// member's selected My Issues relation; parent and project narrow it to one
// issue's children or one project's issues. Access filtering mirrors the other
// workspace-wide agent aggregations so a private/non-allow-listed agent is
// never exposed by its name, avatar, count, or even presence.
func (h *Handler) ListWorkspaceWorkingAgents(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}

	workType := strings.TrimSpace(r.URL.Query().Get("type"))
	switch workType {
	case "", "issue", "autopilot", "chat":
	default:
		writeError(w, http.StatusBadRequest, "invalid type: must be issue, autopilot, or chat")
		return
	}

	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	mineRelation := strings.TrimSpace(r.URL.Query().Get("relation"))
	var memberID pgtype.UUID
	switch scope {
	case "":
		if mineRelation != "" {
			writeError(w, http.StatusBadRequest, "relation requires scope=mine")
			return
		}
	case "mine":
		if workType != "issue" {
			writeError(w, http.StatusBadRequest, "scope=mine requires type=issue")
			return
		}
		if mineRelation == "" {
			mineRelation = "any"
		}
		switch mineRelation {
		case "assigned", "created", "involved", "any":
		default:
			writeError(w, http.StatusBadRequest, "invalid relation: must be assigned, created, involved, or any")
			return
		}
		userID, ok := requireUserID(w, r)
		if !ok {
			return
		}
		var err error
		memberID, err = util.ParseUUID(userID)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "user not authenticated")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid scope: must be mine")
		return
	}

	// Narrows the projection to one issue's direct children, so an issue
	// detail's sub-issue header reads this endpoint instead of deriving a
	// count client-side. Left zero when absent, which the query treats as
	// NULL and therefore as "no narrowing" — an older client that never
	// sends it keeps the exact workspace-wide behaviour.
	var parentIssueID pgtype.UUID
	if raw := strings.TrimSpace(r.URL.Query().Get("parent")); raw != "" {
		if workType != "issue" {
			writeError(w, http.StatusBadRequest, "parent requires type=issue")
			return
		}
		if scope != "" {
			writeError(w, http.StatusBadRequest, "parent cannot be combined with scope")
			return
		}
		var ok bool
		parentIssueID, ok = parseUUIDOrBadRequest(w, raw, "parent")
		if !ok {
			return
		}
	}

	// Narrows the projection to one project's issues, for the project page.
	// Like parent, absent means workspace-wide.
	var projectID pgtype.UUID
	if raw := strings.TrimSpace(r.URL.Query().Get("project")); raw != "" {
		if workType != "issue" {
			writeError(w, http.StatusBadRequest, "project requires type=issue")
			return
		}
		if scope != "" || parentIssueID.Valid {
			writeError(w, http.StatusBadRequest, "project cannot be combined with scope or parent")
			return
		}
		var ok bool
		projectID, ok = parseUUIDOrBadRequest(w, raw, "project")
		if !ok {
			return
		}
	}

	// A project, or a parent issue's project, that is private and that the
	// caller cannot see (MUL-8472) is answered like one with nobody working,
	// so its agents and run count stay hidden.
	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return
	}
	if projectID.Valid && !hidden.CanSeeProject(projectID) {
		writeJSON(w, http.StatusOK, []WorkspaceWorkingAgent{})
		return
	}
	if parentIssueID.Valid && !hidden.Empty() {
		parentProjectID, err := h.Queries.GetIssueProjectID(r.Context(), parentIssueID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			writeProjectAccessError(w, r, workspaceID, err)
			return
		}
		// A parent primary no longer has answers empty too: a lagging replica
		// can still list its children.
		if err != nil || !hidden.CanSeeProject(parentProjectID) {
			writeJSON(w, http.StatusOK, []WorkspaceWorkingAgent{})
			return
		}
	}

	// Working-agent presence is a display read that clients refetch after task
	// lifecycle events, so it reads the replica when one is configured. Agent
	// access and hidden projects are still resolved on primary below. A lagging
	// replica can show the previous membership until the next task event.
	rows, err := dbreader.Read(r.Context(), h.ReadSelector, dbreader.BusinessWorkingAgents, dbreader.EventualConsistency,
		func(ctx context.Context, q *db.Queries) ([]db.ListWorkspaceWorkingAgentsRow, error) {
			return q.ListWorkspaceWorkingAgents(ctx, db.ListWorkspaceWorkingAgentsParams{
				WorkspaceID:   parseUUID(workspaceID),
				WorkType:      workType,
				MineRelation:  mineRelation,
				MemberID:      memberID,
				ParentIssueID: parentIssueID,
				ProjectID:     projectID,
			})
		})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list workspace working agents")
		return
	}

	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	allowed, ok := h.accessibleAgentIDs(r.Context(), workspaceID, actorType, actorID, member.Role)
	if !ok {
		writeError(w, http.StatusInternalServerError, "failed to resolve agent access")
		return
	}

	// Issues in private projects the caller cannot see (MUL-8472) are left
	// out of issue_ids; the agent and its running count stay, as on the
	// redacted run list.
	var issueIDs []pgtype.UUID
	for _, row := range rows {
		issueIDs = append(issueIDs, row.IssueIds...)
	}
	hiddenIssues, err := h.hiddenIssueIDs(r, hidden, issueIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve project access")
		return
	}

	resp := make([]WorkspaceWorkingAgent, 0, len(rows))
	for _, row := range rows {
		agentID := uuidToString(row.ID)
		if _, ok := allowed[agentID]; !ok {
			continue
		}
		visibleIssues := row.IssueIds
		if len(hiddenIssues) > 0 {
			visibleIssues = make([]pgtype.UUID, 0, len(row.IssueIds))
			for _, id := range row.IssueIds {
				if _, hide := hiddenIssues[id]; !hide {
					visibleIssues = append(visibleIssues, id)
				}
			}
		}
		resp = append(resp, WorkspaceWorkingAgent{
			ID:               agentID,
			Name:             row.Name,
			AvatarURL:        h.resolveAvatarURLPtr(textToPtr(row.AvatarUrl)),
			RunningTaskCount: row.RunningTaskCount,
			IssueIDs:         uuidStringsOrEmpty(visibleIssues),
		})
	}

	writeJSON(w, http.StatusOK, resp)
}

// GetWorkspaceAgentRunCounts returns 30-day total run counts for every
// agent in the workspace. Same single-fetch pattern as live-tasks /
// activity to keep the Agents list cheap regardless of agent count.
func (h *Handler) GetWorkspaceAgentRunCounts(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}

	rows, err := h.Queries.GetWorkspaceAgentRunCounts(r.Context(), parseUUID(workspaceID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get agent run counts")
		return
	}

	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	allowed, ok := h.accessibleAgentIDs(r.Context(), workspaceID, actorType, actorID, member.Role)
	if !ok {
		writeError(w, http.StatusInternalServerError, "failed to resolve agent access")
		return
	}

	resp := make([]AgentRunCount, 0, len(rows))
	for _, row := range rows {
		agentID := uuidToString(row.AgentID)
		if _, ok := allowed[agentID]; !ok {
			continue
		}
		resp = append(resp, AgentRunCount{
			AgentID:  agentID,
			RunCount: row.RunCount,
		})
	}

	writeJSON(w, http.StatusOK, resp)
}

// GetWorkspaceAgentActivity30d returns per-agent daily task counts for the
// last 30 days, anchored on completed_at. Single workspace-wide read backs
// both the Agents list sparkline (uses the trailing 7 buckets) and the
// agent detail "Last 30 days" panel (uses all 30) — one fetch is cheaper
// than two. Front-end fills missing days with zero; the back-end omits
// empty buckets to keep the response small.
func (h *Handler) GetWorkspaceAgentActivity30d(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	// Optional caller filter (?originator_user_id=<uuid>): absent spans every
	// caller, so the Agents-list sparkline reads the same workspace-wide
	// series as before.
	originatorUserID, ok := parseOriginatorUserIDParam(w, r)
	if !ok {
		return
	}

	var rows []db.GetWorkspaceAgentActivity30dRow
	var err error
	if originatorUserID.Valid {
		filtered, ferr := h.Queries.GetWorkspaceAgentActivity30dByOriginator(r.Context(), db.GetWorkspaceAgentActivity30dByOriginatorParams{
			WorkspaceID:      parseUUID(workspaceID),
			OriginatorUserID: originatorUserID,
		})
		err = ferr
		if err == nil {
			rows = make([]db.GetWorkspaceAgentActivity30dRow, len(filtered))
			for i, row := range filtered {
				rows[i] = db.GetWorkspaceAgentActivity30dRow(row)
			}
		}
	} else {
		rows, err = h.Queries.GetWorkspaceAgentActivity30d(r.Context(), parseUUID(workspaceID))
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get agent activity")
		return
	}

	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	allowed, ok := h.accessibleAgentIDs(r.Context(), workspaceID, actorType, actorID, member.Role)
	if !ok {
		writeError(w, http.StatusInternalServerError, "failed to resolve agent access")
		return
	}

	resp := make([]AgentActivityBucket, 0, len(rows))
	for _, row := range rows {
		agentID := uuidToString(row.AgentID)
		if _, ok := allowed[agentID]; !ok {
			continue
		}
		resp = append(resp, AgentActivityBucket{
			AgentID:        agentID,
			BucketAt:       timestampToString(row.Bucket),
			TaskCount:      row.TaskCount,
			FailedCount:    row.FailedCount,
			CompletedCount: row.CompletedCount,
			CancelledCount: row.CancelledCount,
			DurationMs:     row.DurationMs,
			DurationCount:  row.DurationCount,
		})
	}

	writeJSON(w, http.StatusOK, resp)
}

// ListWorkspaceAgentTaskSnapshot returns the workspace-wide task data the
// front-end reads for two things: every active task
// (queued/dispatched/running/waiting_local_directory), which is the current
// workload presence derives from, plus each agent's most recent OUTCOME task
// (completed/failed only), which is no longer part of presence since #1823 and
// only feeds the Squad hover card's "last activity" line. Cancelled tasks are
// excluded from the outcome half by design — cancel is a procedural signal
// ("attempt aborted"), not an outcome, so it must not mask a prior failure.
// Per-agent filtering happens in the front-end against this snapshot.
//
// The outcome half is deliberately still served here so shipped desktop builds
// keep working; MUL-5436 tracks moving it to a dedicated lazy endpoint.
func (h *Handler) ListWorkspaceAgentTaskSnapshot(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}

	// Stays on primary: the rows carry each agent's latest run output, which a
	// lagging replica could still return after an admin purged that run's log,
	// and the issue menu's Stop action picks its tasks from this snapshot.
	tasks, err := h.Queries.ListWorkspaceAgentTaskSnapshot(r.Context(), parseUUID(workspaceID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list agent task snapshot")
		return
	}

	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	allowed, ok := h.accessibleAgentIDs(r.Context(), workspaceID, actorType, actorID, member.Role)
	if !ok {
		writeError(w, http.StatusInternalServerError, "failed to resolve agent access")
		return
	}

	resp := make([]AgentTaskResponse, 0, len(tasks))
	kept := make([]db.AgentTaskQueue, 0, len(tasks))
	for _, t := range tasks {
		if _, ok := allowed[uuidToString(t.AgentID)]; !ok {
			continue
		}
		resp = append(resp, taskToResponse(t, workspaceID))
		kept = append(kept, t)
	}
	h.hydrateTaskRuntimeIdentity(r.Context(), parseUUID(workspaceID), kept, resp)
	if err := h.redactForeignChatTaskContent(r.Context(), h.privateViewerID(r), kept, resp); err != nil {
		slog.Warn("agent task snapshot: resolve chat owners failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to list agent task snapshot")
		return
	}
	if err := h.redactHiddenDocTasks(r.Context(), parseUUID(workspaceID), h.privateViewerID(r), kept, resp); err != nil {
		slog.Warn("agent task snapshot: resolve doc visibility failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to list agent task snapshot")
		return
	}
	if err := h.redactHiddenProjectTasks(r, workspaceID, kept, resp); err != nil {
		slog.Warn("agent task snapshot: resolve project access failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to list agent task snapshot")
		return
	}
	h.hydrateSnapshotIssueMetadata(r.Context(), workspaceID, resp)
	h.hydrateTaskAttributions(r.Context(), attributionsOf(resp))
	h.hydrateSnapshotRequestTimes(r.Context(), h.privateViewerID(r), kept, resp)

	writeJSON(w, http.StatusOK, resp)
}

// hydrateSnapshotRequestTimes sets Attribution.RequestedAt on the viewer's own
// active issue runs that they did not start themselves: an agent, a wakeup or
// an automatic retry (which copies direct_human) did. The Inbox compares it
// with a notification's time to tell whether the viewer asked for more work
// after it. Limited to those runs because every client reads the snapshot often.
// Best-effort: without it, the Inbox keeps the issue in Needs me.
func (h *Handler) hydrateSnapshotRequestTimes(ctx context.Context, viewerID string, tasks []db.AgentTaskQueue, resp []AgentTaskResponse) {
	if viewerID == "" {
		return
	}
	byID := make(map[string]*TaskAttribution)
	var ids []pgtype.UUID
	for i, t := range tasks {
		if resp[i].Restricted || resp[i].Attribution == nil || !t.IssueID.Valid ||
			t.Status == "completed" || t.Status == "failed" ||
			(t.OriginatorSource.String == attribution.SourceDirectHuman.String() && !t.RetryOfTaskID.Valid) ||
			uuidToString(t.OriginatorUserID) != viewerID {
			continue
		}
		byID[uuidToString(t.ID)] = resp[i].Attribution
		ids = append(ids, t.ID)
	}
	if len(ids) == 0 {
		return
	}
	rows, err := h.Queries.ListTaskRequestTimes(ctx, ids)
	if err != nil {
		slog.Warn("agent task snapshot: resolve request times failed", "error", err)
		return
	}
	for _, row := range rows {
		byID[uuidToString(row.TaskID)].RequestedAt = timestampToString(row.RequestedAt)
	}
}

// hydrateSnapshotIssueMetadata populates issue_identifier and issue_title on
// non-restricted issue tasks in one batch read. Called after
// redactHiddenProjectTasks so restricted private-project tasks never receive
// issue titles or identifiers.
func (h *Handler) hydrateSnapshotIssueMetadata(ctx context.Context, workspaceID string, resp []AgentTaskResponse) {
	seen := make(map[string]struct{})
	issueIDs := make([]pgtype.UUID, 0)
	for i := range resp {
		if resp[i].Restricted || resp[i].IssueID == "" {
			continue
		}
		if _, dup := seen[resp[i].IssueID]; dup {
			continue
		}
		seen[resp[i].IssueID] = struct{}{}
		issueIDs = append(issueIDs, parseUUID(resp[i].IssueID))
	}
	if len(issueIDs) == 0 {
		return
	}
	wsUUID := parseUUID(workspaceID)
	ws, err := h.Queries.GetWorkspace(ctx, wsUUID)
	if err != nil {
		slog.Warn("agent task snapshot: get workspace for issue metadata failed", "workspace_id", workspaceID, "error", err)
		return
	}
	refs, err := h.Queries.ListIssueRefsInWorkspace(ctx, db.ListIssueRefsInWorkspaceParams{
		WorkspaceID: wsUUID,
		Ids:         issueIDs,
	})
	if err != nil {
		slog.Warn("agent task snapshot: list issue refs failed", "workspace_id", workspaceID, "error", err)
		return
	}
	type issueMeta struct {
		identifier string
		title      string
	}
	byID := make(map[string]issueMeta, len(refs))
	for _, ref := range refs {
		byID[uuidToString(ref.ID)] = issueMeta{
			identifier: service.IssueIdentifier(ws.IssuePrefix, ref.Number),
			title:      ref.Title,
		}
	}
	for i := range resp {
		if resp[i].Restricted || resp[i].IssueID == "" {
			continue
		}
		if meta, ok := byID[resp[i].IssueID]; ok {
			resp[i].IssueIdentifier = meta.identifier
			resp[i].IssueTitle = meta.title
		}
	}
}

// hydrateTaskRuntimeIdentity projects the machine recorded on each task.
func (h *Handler) hydrateTaskRuntimeIdentity(ctx context.Context, workspaceID pgtype.UUID, tasks []db.AgentTaskQueue, responses []AgentTaskResponse) {
	ids := make([]pgtype.UUID, 0, len(tasks))
	seen := make(map[pgtype.UUID]bool)
	for _, task := range tasks {
		if task.RuntimeID.Valid && !seen[task.RuntimeID] {
			ids = append(ids, task.RuntimeID)
			seen[task.RuntimeID] = true
		}
	}
	if len(ids) == 0 {
		return
	}
	runtimes, err := h.runtimeLookup(obsmetrics.RuntimeLookupSourceTask).GetMany(ctx, ids)
	if err != nil {
		slog.WarnContext(ctx, "load task runtime identity", "error", err)
		return
	}
	for i, response := range responses {
		runtime, ok := runtimes[response.RuntimeID]
		if ok && runtime.WorkspaceID == workspaceID {
			responses[i].RuntimeOwnerID = uuidToString(runtime.OwnerID)
			responses[i].RuntimeProvider = runtime.Provider
		}
	}
}
