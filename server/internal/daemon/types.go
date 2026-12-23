package daemon

import (
	"encoding/json"

	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

// AgentEntry describes a single available agent CLI.
type AgentEntry struct {
	Path string // stable startup-resolved CLI entry point; launch resolution may follow platform links to a concrete path
	// Command is the bare command name or MULTICA_*_PATH value that Path was
	// resolved from at startup. It is kept so the daemon can re-resolve Path
	// if the pinned executable later vanishes — e.g. a version manager
	// (Homebrew Cask, nvm/fnm) does an in-place upgrade that deletes the old
	// versioned directory Path points into. Empty for synthesized entries
	// (custom runtime profiles) that carry an absolute path directly. See
	// Daemon.resolveAgentEntry and MUL-4486.
	Command string
	Model   string // model override (optional)
}

// Runtime represents a registered daemon runtime.
type Runtime struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Status   string `json:"status"`
	// ProfileID is non-empty when this runtime was registered from a
	// workspace custom runtime profile (MUL-3284). It links the runtime row
	// back to the profile so the daemon can resolve the profile's
	// command_name to the executable to launch. Built-in (provider-detected)
	// runtimes leave this empty.
	ProfileID string `json:"profile_id,omitempty"`
}

// RepoData holds repository information from the workspace.
type RepoData struct {
	URL         string   `json:"url"`
	Description string   `json:"description,omitempty"`
	Ref         string   `json:"ref,omitempty"`
	SparsePaths []string `json:"sparse_paths,omitempty"`
}

// ProjectResourceData mirrors handler.ProjectResourceData — a single project
// resource as delivered to the daemon. resource_ref is type-specific JSON.
type ProjectResourceData struct {
	ID           string          `json:"id"`
	ResourceType string          `json:"resource_type"`
	ResourceRef  json.RawMessage `json:"resource_ref"`
	Label        string          `json:"label,omitempty"`
}

// ConnectedAppData keeps the claim-response field local to daemon types while
// sharing the canonical JSON shape with the runtime app metadata package.
type ConnectedAppData = runtimeapps.ConnectedApp

// IssueStatusData mirrors one active custom workspace status from the claim
// payload (MUL-6460). Mirror field: internal/handler/agent.go
// TaskIssueStatusData, same JSON names.
type IssueStatusData struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description,omitempty"`
	ParksAgent  bool   `json:"parks_agent,omitempty"`
}

// ProjectWorkflowData mirrors the claim payload's project workflow (MUL-7420).
// Brief is rendered by the server for this run — the assignee's or an
// observer's — and goes into the per-turn prompt as is.
type ProjectWorkflowData struct {
	Brief string `json:"brief"`
	// StatusMap marks a status-map brief (MUL-9913); an older server sends
	// the per-step command brief and leaves it false.
	StatusMap     bool   `json:"status_map,omitempty"`
	StatusKey     string `json:"status_key,omitempty"`
	NextStatusKey string `json:"next_status_key,omitempty"`
	BackStatusKey string `json:"back_status_key,omitempty"`
	IsAssignee    bool   `json:"is_assignee,omitempty"`
	StepMoved     bool   `json:"step_moved,omitempty"`
}

// Task represents a claimed task from the server.
// Agent data (name, skills) is populated by the claim endpoint.
type Task struct {
	// StartClaimSupported gates retries when talking to older servers.
	StartClaimSupported  bool                   `json:"start_claim_supported,omitempty"`
	DispatchedAt         string                 `json:"dispatched_at,omitempty"`
	ID                   string                 `json:"id"`
	AgentID              string                 `json:"agent_id"`
	RuntimeID            string                 `json:"runtime_id"`
	IssueID              string                 `json:"issue_id"`
	WorkspaceID          string                 `json:"workspace_id"`
	WorkspaceSlug        string                 `json:"workspace_slug,omitempty"`
	IssueIdentifier      string                 `json:"issue_identifier,omitempty"`
	RemoteMCPConnections []remotemcp.Connection `json:"remote_mcp_connections,omitempty"`
	// RemoteMCPDaemonToken stays inside the daemon and authenticates the local
	// broker's credential-resolution calls. It must never enter agent env/config.
	RemoteMCPDaemonToken string `json:"remote_mcp_daemon_token,omitempty"`
	// PluginHookTools are this workspace's agent-trigger plugin hooks, which
	// the local MCP server presents to the agent as tools. Resolved by the
	// server at claim time; the daemon never reads plugin state itself.
	PluginHookTools []PluginHookTool `json:"plugin_hook_tools,omitempty"`
	// WorkspaceContext mirrors workspace.context (the per-workspace system
	// prompt set in Settings → General). Server populates this on every claim
	// regardless of task kind so the daemon can inject `## Workspace Context`
	// into the brief. Empty when the owner hasn't set one.
	WorkspaceContext string `json:"workspace_context,omitempty"`
	// IssueStatuses mirrors the claim payload's active CUSTOM status catalog
	// (MUL-6460): key/name/category/description per status, already in catalog
	// order. Rendered into the brief's status-command line; empty (including on
	// old servers that never send the field) keeps the brief byte-identical to
	// the built-in-only form. IssueStatusesOmitted is the cap overflow count.
	IssueStatuses                 []IssueStatusData      `json:"issue_statuses,omitempty"`
	IssueStatusesOmitted          int                    `json:"issue_statuses_omitted,omitempty"`
	ParkedStatusKeys              *[]string              `json:"parked_status_keys,omitempty"`
	ProjectWorkflow               *ProjectWorkflowData   `json:"project_workflow,omitempty"`
	ThreadName                    string                 `json:"thread_name,omitempty"` // semantic title for provider-native session/thread history
	Agent                         *AgentData             `json:"agent,omitempty"`
	ModelOverride                 string                 `json:"model_override,omitempty"`     // claim-time snapshot of the agent's persistent OpenClaw model override
	ConnectedApps                 []ConnectedAppData     `json:"connected_apps,omitempty"`     // per-run app capabilities mounted through runtime MCP overlays
	AppsGatewayToken              string                 `json:"apps_gateway_token,omitempty"` // task-scoped run token minted for daemon-managed CLI app auth sidecars
	Repos                         []RepoData             `json:"repos,omitempty"`
	ProjectID                     string                 `json:"project_id,omitempty"`                       // active project for this task, when present
	ProjectTitle                  string                 `json:"project_title,omitempty"`                    // human-readable project title for context injection
	ProjectDescription            string                 `json:"project_description,omitempty"`              // durable project-level context injected into the brief
	ProjectArchived               bool                   `json:"project_archived,omitempty"`                 // project is archived; the brief says so
	ProjectResources              []ProjectResourceData  `json:"project_resources,omitempty"`                // project-scoped resources to expose to the agent
	IsLeaderTask                  bool                   `json:"is_leader_task,omitempty"`                   // true when executing in the squad-leader coordinator role
	LeaderRoleResolved            bool                   `json:"leader_role_resolved,omitempty"`             // server capability: IsLeaderTask/SquadID authoritatively answer "is this a leader run". Absent on servers predating it — those before #4951 never sent is_leader_task at all, later ones send it without this guarantee — so taskIsSquadLeader falls back to the briefing marker for both (MUL-5811)
	DocsEnabled                   bool                   `json:"docs_enabled,omitempty"`                     // whether the server serves Docs; current servers always send true. Absent on servers predating it, or false where an older server's docs_v1 flag was off: the brief leaves out the `multica doc` and mention://doc lines
	AgentQuestionsEnabled         bool                   `json:"agent_questions_enabled,omitempty"`          // whether the server takes agent questions (MUL-7067); current servers always send true. Absent on older servers, or false where an older server's agent_questions flag was off: the brief leaves out `multica issue question ask`
	ReplyActionsEnabled           bool                   `json:"reply_actions_enabled,omitempty"`            // whether the server takes built-in reply actions (MUL-11939); current servers always send true. Absent on older servers: the brief leaves out `--action`
	PriorSessionID                string                 `json:"prior_session_id,omitempty"`                 // Claude session ID from a previous task on this issue
	IsProjectMainChat             bool                   `json:"is_project_main_chat,omitempty"`
	PriorWorkDir                  string                 `json:"prior_work_dir,omitempty"`                   // work_dir from a previous task on this issue
	IssueBranchName               string                 `json:"issue_branch_name,omitempty"`                // latest delivered git branch on this issue (from prior task runs or linked PRs)
	IssueRepoURL                  string                 `json:"issue_repo_url,omitempty"`                   // repository URL associated with the issue's linked PR, when present
	IssueWorkDir                  string                 `json:"issue_work_dir,omitempty"`                   // latest durable/task work_dir from prior runs on this issue
	PriorSessionResumeUnavailable bool                   `json:"prior_session_resume_unavailable,omitempty"` // MUL-5305: server signals a more recent Codex session was withheld (rollout missing) and PriorSessionID (if any) is an older fallback; the run must disclose the continuity gap even if that older session resumes cleanly. Absent/false on old servers.
	TriggerCommentID              string                 `json:"trigger_comment_id,omitempty"`               // comment that triggered this task
	CoalescedCommentIDs           []string               `json:"coalesced_comment_ids,omitempty"`            // MUL-4195: earlier comments folded into this run while it was still queued; the agent must address these in addition to the (newest) triggering comment. Empty for old servers / non-merged runs
	CoalescedComments             []CoalescedCommentData `json:"coalesced_comments,omitempty"`               // MUL-4195: full detail of the folded comments (thread_id/author/created_at/content) so the prompt can address each without assuming a shared thread. Empty for old servers / non-merged runs
	TriggerThreadID               string                 `json:"trigger_thread_id,omitempty"`                // root comment ID for the triggering thread; falls back to trigger_comment_id on old servers
	TriggerReplyOverride          bool                   `json:"trigger_reply_override,omitempty"`           // when true, route replies to TriggerReplyParentID (or top-level when empty) instead of nesting under TriggerCommentID
	TriggerReplyParentID          string                 `json:"trigger_reply_parent_id,omitempty"`          // explicit --parent target when TriggerReplyOverride is true; empty means top-level comment
	TriggerCommentContent         string                 `json:"trigger_comment_content,omitempty"`          // content of the triggering comment
	TriggerAuthorType             string                 `json:"trigger_author_type,omitempty"`              // "agent" or "member" — author kind for the triggering comment
	TriggerAuthorName             string                 `json:"trigger_author_name,omitempty"`              // display name of the triggering comment author
	TriggerCommentEditedAt        string                 `json:"trigger_comment_edited_at,omitempty"`        // MUL-8218: set when the trigger comment was edited after the resumed session's run started, so the resumed history may quote an earlier version. Empty on old servers / unedited comments
	TriggerCommentRevision        int64                  `json:"trigger_comment_revision,omitempty"`         // MUL-8218: current revision of the trigger comment; sent alongside TriggerCommentEditedAt
	NewCommentCount               int                    `json:"new_comment_count,omitempty"`                // issue-wide comments since this agent's last run (excludes its own and the injected trigger); 0/omitted for old daemons or cold start
	NewCommentsSince              string                 `json:"new_comments_since,omitempty"`               // RFC3339 anchor (last run's started_at) the count is measured from; empty on cold start
	NewCommentsDeltaKnown         bool                   `json:"new_comments_delta_known,omitempty"`         // the server actually computed the issue-wide delta this claim (both reads succeeded). A zero NewCommentCount means "nothing was said" only when this is true; otherwise the zero is a failed read, a cold start, or an old server, and the prompt must not present it as the comment scan's answer (MUL-6984)
	IssueStateDeltaKnown          bool                   `json:"issue_state_delta_known,omitempty"`          // MUL-7344: the server compared the issue's title/description against the snapshot taken at this agent's previous run on this issue. Same contract as NewCommentsDeltaKnown — absent means NOT compared (cold start, no prior snapshot, read error, old server), and the prompt must then keep telling the agent to read the issue
	IssueChangedFields            []string               `json:"issue_changed_fields,omitempty"`             // subset of title,description in that order; empty alongside IssueStateDeltaKnown means unchanged. Fields outside that set (status, assignee, priority, labels, parent, due, stage, project, metadata) are not compared and must never be reported as checked; status and assignee ship their current values instead
	IssueStatus                   string                 `json:"issue_status,omitempty"`                     // the issue's status key at claim time; sent whether or not the delta is known
	IssueAssigneeType             string                 `json:"issue_assignee_type,omitempty"`              // "agent", "member" or "squad" at claim time; empty when unassigned
	IssueAssigneeID               string                 `json:"issue_assignee_id,omitempty"`                // assignee UUID at claim time; empty when unassigned
	FirstTurnIssue                json.RawMessage        `json:"first_turn_issue,omitempty"`                 // MUL-11514: on a cold start on an issue with no comments, the issue record as `multica issue get <id> --compact --output json` prints it for this run's agent. Present only when the server established both, so it answers workflow steps 1 and 2; absent (old server, any read failed, comments exist, record too large) keeps the opening reads
	ChatSessionID                 string                 `json:"chat_session_id,omitempty"`                  // non-empty for chat tasks
	ChatChannelType               string                 `json:"chat_channel_type,omitempty"`                // "slack" when the chat session is backed by an IM channel; empty for a web-only chat. Drives the channel-awareness block in the prompt
	ChatChannelDeliversFiles      bool                   `json:"chat_channel_delivers_files,omitempty"`      // server capability: this deployment carries a file the agent produces the last hop into this conversation. Absent on a server predating it, which reads as false — the run is told to describe its file in words, and the worst case is a delivery that could have happened did not. Must never be re-derived from chat_channel_type: whether the hop exists depends on the SERVER's storage and adapter wiring, which no daemon can see (MUL-4899)
	ChatType                      string                 `json:"chat_type,omitempty"`                        // "group" when the channel conversation is a shared room, "p2p" for a 1:1 with the bot. Empty for a web chat or an old server; the per-turn prompt then reports unknown rather than guessing 1:1
	ChatInThread                  bool                   `json:"chat_in_thread,omitempty"`                   // true when the latest @mention was a thread reply; selects which read command the prompt tells the agent to start with
	ChatMessage                   string                 `json:"chat_message,omitempty"`                     // user message content for chat tasks
	ChatSkillMessage              *string                `json:"chat_skill_message,omitempty"`               // verified member-authored input only; excludes system kickoff and agent messages
	ChatResumeMessage             *string                `json:"chat_resume_message,omitempty"`              // input excluding guidance already in PriorSessionID
	ChatMessageAttachments        []ChatAttachmentMeta   `json:"chat_message_attachments,omitempty"`         // attachments linked to the chat message; agent uses these to `multica attachment download <id>`
	ChatIntro                     bool                   `json:"chat_intro,omitempty"`                       // legacy compatibility for historical is_agent_intro sessions; new agent creation no longer creates these chats
	RegenerateQuickActionsFor     string                 `json:"regenerate_quick_actions_for,omitempty"`     // set only by servers predating server-side quick-actions generation (MUL-5573). Read as a REFUSAL marker, never executed: see the guard in runTask
	AutopilotRunID                string                 `json:"autopilot_run_id,omitempty"`                 // non-empty for autopilot run_only tasks
	AutopilotID                   string                 `json:"autopilot_id,omitempty"`                     // autopilot that spawned this run
	AutopilotTitle                string                 `json:"autopilot_title,omitempty"`                  // autopilot title used as task context
	AutopilotDescription          string                 `json:"autopilot_description,omitempty"`            // autopilot description used as task prompt
	AutopilotSource               string                 `json:"autopilot_source,omitempty"`                 // manual, schedule, webhook, or api
	AutopilotTriggerPayload       json.RawMessage        `json:"autopilot_trigger_payload,omitempty"`        // optional trigger payload for webhook/api runs
	DocID                         string                 `json:"doc_id,omitempty"`                           // non-empty for doc discussion tasks (MUL-9933)
	DocThreadID                   string                 `json:"doc_thread_id,omitempty"`                    // the discussion's first comment; replies go under it
	DocCommentID                  string                 `json:"doc_comment_id,omitempty"`                   // the comment that triggered the run
	DocTitle                      string                 `json:"doc_title,omitempty"`                        // the doc's title
	DocThreadQuote                string                 `json:"doc_thread_quote,omitempty"`                 // the doc text the discussion is about
	DocCommentContent             string                 `json:"doc_comment_content,omitempty"`              // the triggering comment; empty when it was deleted before the claim
	DocCommentAuthorName          string                 `json:"doc_comment_author_name,omitempty"`          // who wrote the triggering comment
	QuickCreatePrompt             string                 `json:"quick_create_prompt,omitempty"`              // user's natural-language input for quick-create tasks
	QuickCreatePriority           string                 `json:"quick_create_priority,omitempty"`            // explicit priority selected in quick-create
	QuickCreateDueDate            string                 `json:"quick_create_due_date,omitempty"`            // explicit calendar due date selected in quick-create
	QuickCreateAttachmentIDs      []string               `json:"quick_create_attachment_ids,omitempty"`      // attachments uploaded in the quick-create prompt and bound by issue create
	QuickCreateSourceContext      json.RawMessage        `json:"quick_create_source_context,omitempty"`      // immutable historical context, separate from the new instruction
	WakeupID                      string                 `json:"wakeup_id,omitempty"`
	WakeupSystemRule              string                 `json:"wakeup_system_rule,omitempty"` // a platform rule (e.g. child_done) started the run
	WakeupJoined                  string                 `json:"wakeup_joined,omitempty"`      // wakeups that joined this run instead of queuing their own
	HandoffNote                   string                 `json:"handoff_note,omitempty"`       // legacy assignment handoff instruction; rendered only in the per-turn prompt

	ChatSource *protocol.ChatSource `json:"chat_source,omitempty"`
	// ChatFeishuSource is the Feishu ids of the message a Feishu chat task
	// answers. Older servers omit it and the prompt then lists no ids.
	ChatFeishuSource *protocol.FeishuSource `json:"chat_feishu_source,omitempty"`

	SquadID               string `json:"squad_id,omitempty"`                // when the picker was a squad, the squad's UUID; Agent is still the resolved leader
	SquadName             string `json:"squad_name,omitempty"`              // display name for the picker squad, used in prompt text
	ParentIssueID         string `json:"parent_issue_id,omitempty"`         // for quick-create tasks opened from "Add sub issue" — UUID of the parent issue the new issue should be filed under
	ParentIssueIdentifier string `json:"parent_issue_identifier,omitempty"` // human-readable identifier (e.g. MUL-123) of the quick-create parent issue, used in prompt context
	// ParentIssue is the parent of the issue this run works on, for runs on a
	// sub-issue; unrelated to the quick-create ParentIssueID above. Absent on
	// old servers and for issues without a parent, and then no parent block is
	// rendered.
	ParentIssue *ParentIssueData `json:"parent_issue,omitempty"`
	// RequestingUserName + RequestingUserProfileDescription describe the human
	// the agent is working on behalf of. v1 sources them from the runtime
	// owner (the user who registered the daemon). Empty when the runtime has
	// no owner (cloud / system runtimes) or the user hasn't set a description.
	// Injected into the brief under `## Requesting User`; omitted entirely
	// when description is empty so the agent doesn't see a useless heading.
	RequestingUserName               string `json:"requesting_user_name,omitempty"`
	RequestingUserProfileDescription string `json:"requesting_user_profile_description,omitempty"`
	// Initiator* are the existing claim fields for the human whose authority
	// this run uses (originator_user_id). The direct comment trigger author is
	// carried separately in trigger_author_*. Empty when no originator exists.
	// The daemon renders ## On Behalf Of per turn; its effective credentials
	// remain scoped to the runtime owner. See MUL-2645, GH-8674.
	InitiatorType  string `json:"initiator_type,omitempty"`
	InitiatorID    string `json:"initiator_id,omitempty"`
	InitiatorName  string `json:"initiator_name,omitempty"`
	InitiatorEmail string `json:"initiator_email,omitempty"`
	// Agent Git identity fields (MUL-10855). Omitted by older servers.
	RuntimeMode          string `json:"runtime_mode,omitempty"`
	RuntimeOwnerID       string `json:"runtime_owner_id,omitempty"`
	AccountableUserID    string `json:"accountable_user_id,omitempty"`
	InitiatorGitHubLogin string `json:"initiator_github_login,omitempty"`
	InitiatorGitName     string `json:"initiator_git_name,omitempty"`
	InitiatorGitEmail    string `json:"initiator_git_email,omitempty"`
	AgentGitIdentityMode string `json:"agent_git_identity_mode,omitempty"`
	GitHubBotName        string `json:"github_bot_name,omitempty"`
	GitHubBotEmail       string `json:"github_bot_email,omitempty"`
	// AuthToken is the task-scoped credential the server mints at claim time.
	// The daemon injects it into the spawned agent as MULTICA_TOKEN so the
	// agent never sees the daemon's own (often workspace-owner) credential.
	// Empty or non-task-scoped values are fatal for writable agent tasks; the
	// daemon must not fall back to its own token. See MUL-3292.
	AuthToken string `json:"auth_token,omitempty"`
}

// ChatAttachmentMeta is the structured attachment metadata the daemon
// hands to the agent for chat tasks. We pass id + filename + content_type
// so the chat prompt can list them explicitly and instruct the agent to
// run `multica attachment download <id>` instead of guessing from a
// signed CDN URL (which expires).
type ChatAttachmentMeta struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type,omitempty"`
}

// TaskSupplementAttachment is one attachment on a steered comment or chat
// message. The mirror struct on the server side lives in
// internal/handler/task_supplement.go with the same JSON field names.
type TaskSupplementAttachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type,omitempty"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
}

// CoalescedCommentData mirrors the server-side struct (handler.CoalescedCommentData):
// the full detail of a comment folded into this run while it was still queued
// (MUL-4195). The prompt embeds each one directly so the agent addresses every
// folded comment without assuming they all live in the triggering thread.
type CoalescedCommentData struct {
	ID                  string `json:"id"`
	ThreadID            string `json:"thread_id,omitempty"`
	AuthorType          string `json:"author_type,omitempty"`
	AuthorName          string `json:"author_name,omitempty"`
	Content             string `json:"content"`
	CreatedAt           string `json:"created_at,omitempty"`
	EditedAt            string `json:"edited_at,omitempty"` // MUL-8218: set when this comment was edited after the resumed session's run started; empty on old servers / unedited comments
	Revision            int64  `json:"revision,omitempty"`  // MUL-8218: current revision, sent alongside EditedAt
	ReplyParentOverride bool   `json:"reply_parent_override,omitempty"`
	ReplyParentID       string `json:"reply_parent_id,omitempty"`
}

// ParentIssueData mirrors handler.ClaimParentIssue. Identifier is empty when
// the server could not resolve the workspace prefix.
type ParentIssueData struct {
	ID         string `json:"id"`
	Identifier string `json:"identifier,omitempty"`
	Title      string `json:"title"`
	Status     string `json:"status"`
}

// AgentData holds agent details returned by the claim endpoint.
type AgentData struct {
	ID                    string                     `json:"id"`
	Name                  string                     `json:"name"`
	Instructions          string                     `json:"instructions"`
	Skills                []SkillData                `json:"skills,omitempty"`
	SkillRefs             []SkillRefData             `json:"skill_refs,omitempty"`
	CustomEnv             map[string]string          `json:"custom_env,omitempty"`
	CustomArgs            []string                   `json:"custom_args,omitempty"`
	McpConfig             json.RawMessage            `json:"mcp_config,omitempty"`
	Model                 string                     `json:"model,omitempty"`
	ThinkingLevel         string                     `json:"thinking_level,omitempty"`
	ServiceTier           string                     `json:"service_tier,omitempty"`
	DisabledRuntimeSkills []DisabledRuntimeSkillData `json:"disabled_runtime_skills,omitempty"`
	// RuntimeConfig is the per-provider runtime_config JSON as stored on
	// the agent record, forwarded verbatim by the claim endpoint. The
	// daemon decodes provider-specific fields (e.g. openclaw mode +
	// gateway endpoint, see issue #3260); other backends ignore it.
	RuntimeConfig json.RawMessage `json:"runtime_config,omitempty"`
	// AppsOverlayMerged reports that the server merged the Connected Apps
	// overlay into McpConfig; McpConfigWithoutApps is McpConfig without it.
	AppsOverlayMerged    bool            `json:"apps_overlay_merged,omitempty"`
	McpConfigWithoutApps json.RawMessage `json:"mcp_config_without_apps,omitempty"`
}

// DisabledRuntimeSkillData is the task-wire identity of one runtime-local
// skill that must be hidden from this agent's provider process.
type DisabledRuntimeSkillData struct {
	RuntimeID string `json:"runtime_id"`
	Provider  string `json:"provider"`
	Root      string `json:"root"`
	Key       string `json:"key"`
	Name      string `json:"name,omitempty"`
	Plugin    string `json:"plugin,omitempty"`
}

// SkillData represents a structured skill for task execution.
type SkillData struct {
	ID          string          `json:"id"`
	Source      string          `json:"source,omitempty"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Hash        string          `json:"hash,omitempty"`
	SizeBytes   int64           `json:"size_bytes,omitempty"`
	Content     string          `json:"content"`
	Files       []SkillFileData `json:"files,omitempty"`
	// Ephemeral marks a skill mounted for this run only by a member's $skill
	// selection. It is installed like any other skill but never listed in the
	// runtime brief (MUL-5377); the per-turn prompt names it instead.
	Ephemeral bool `json:"ephemeral,omitempty"`
}

// SkillFileData represents a supporting file within a skill.
type SkillFileData struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	SHA256    string `json:"sha256,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
}

type SkillRefData struct {
	ID          string             `json:"id"`
	Source      string             `json:"source"`
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Hash        string             `json:"hash"`
	SizeBytes   int64              `json:"size_bytes"`
	FileCount   int                `json:"file_count"`
	Files       []SkillFileRefData `json:"files,omitempty"`
	// Ephemeral has the same meaning as SkillData.Ephemeral. It belongs to
	// this task's claim, never to the cached bundle, which other tasks share.
	Ephemeral bool `json:"ephemeral,omitempty"`
}

type SkillFileRefData struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// TaskUsageEntry represents token usage for a single model during a task execution.
type TaskUsageEntry struct {
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	// CostUSDTicks is the provider's own price for this usage, in 1e-10 USD.
	// Omitted when the agent reports no cost, which is the common case — the
	// server then leaves the column NULL and the client estimates from the
	// pricing table instead. See agent.TokenUsage.CostUSDTicks.
	CostUSDTicks int64 `json:"cost_usd_ticks,omitempty"`
	QuotaRefused bool  `json:"quota_refused,omitempty"`
}

// TaskResult is the outcome of executing a task.
type TaskResult struct {
	Status     string `json:"status"`
	Comment    string `json:"comment"`
	BranchName string `json:"branch_name,omitempty"`
	EnvType    string `json:"env_type,omitempty"`
	SessionID  string `json:"session_id,omitempty"` // Claude session ID for future resumption
	WorkDir    string `json:"work_dir,omitempty"`   // working directory used during execution
	// DurableWorkDir replaces WorkDir only after a disposable local worktree
	// was finalized and its removal was confirmed. Empty keeps WorkDir authoritative.
	DurableWorkDir     string `json:"durable_work_dir,omitempty"`
	EnvRoot            string `json:"-"` // env root dir for writing GC metadata (not sent to server)
	FailureReason      string `json:"-"` // classifier forwarded to FailTask on the blocked path; empty falls back to 'agent_error'
	NoToolCallsStarted bool   `json:"-"` // positive evidence from the original prompt
	// ProcessCleanupCheck is set when this daemon keeps checking the leftover
	// processes of a cleanup_unconfirmed run (process_cleanup_watch.go).
	ProcessCleanupCheck bool `json:"-"`
	// SessionRolloutMissing is set when the daemon withheld this task's Codex
	// session because its rollout was not in the store (MUL-5305). Forwarded to
	// the terminal report so the server clears the resume pointer and flags the
	// continuity gap for the next claim. Not part of the wire result itself.
	SessionRolloutMissing bool `json:"-"`
	// RetiredSessionID names a session this run was told to resume and then
	// abandoned as unresumable (GH #6066). Forwarded on every terminal path,
	// including the completed one: a fresh-session retry that SUCCEEDS is
	// precisely when the abandoned id would otherwise stay selectable.
	RetiredSessionID string           `json:"-"`
	Usage            []TaskUsageEntry `json:"usage,omitempty"` // per-model token usage
}

// PluginHookTool is one agent-trigger plugin hook, as the agent will see it.
//
// Mirrors service.PluginHookTool on the wire. Declared here rather than
// imported so the daemon does not depend on the server's service package —
// same reason Task itself is a daemon-side type.
type PluginHookTool struct {
	InstallationID string          `json:"installation_id"`
	HookKey        string          `json:"hook_key"`
	Name           string          `json:"name"`
	Description    string          `json:"description"`
	InputSchema    json.RawMessage `json:"input_schema,omitempty"`
}
