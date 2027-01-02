
import type { ChatMessage } from "./chat";

export type ProjectStatus = "planned" | "in_progress" | "paused" | "completed" | "cancelled";

export type ProjectPriority = "urgent" | "high" | "medium" | "low" | "none";

export type ProjectVisibility = "workspace" | "private";

export interface ProjectMember {
  project_id: string;
  user_id: string;
  name: string;
  email: string;
  avatar_url: string | null;
}

export interface ListProjectMembersResponse {
  members: ProjectMember[];
  total: number;
  /**
   * The member who manages a private project's access besides the workspace
   * owners and admins on its list: its lead when that is a person, otherwise
   * its creator, otherwise its longest-standing member. Null for a
   * workspace-visible project.
   */
  manager_id: string | null;
}

/**
 * A private project as a workspace owner sees it from settings: who is in it,
 * never what is in it. `is_member` says whether the owner is one of them.
 */
export interface PrivateProjectOverview {
  id: string;
  title: string;
  icon: string | null;
  lead_type: "member" | "agent" | null;
  lead_id: string | null;
  created_at: string;
  archived_at: string | null;
  is_member: boolean;
  members: Omit<ProjectMember, "project_id">[];
}

export interface ListPrivateProjectsResponse {
  projects: PrivateProjectOverview[];
  total: number;
}

/**
 * Issue-count progress of a project. Scope leaves out cancelled issues (the
 * closed category); started issues are counted but add nothing to percent.
 */
export interface ProjectProgress {
  unit: "issues";
  scope: number;
  completed: number;
  started: number;
  unstarted: number;
  cancelled: number;
  /** completed / scope, rounded down; 0 when scope is 0. */
  percent: number;
}

export interface CheckinQuietHours {
  enabled: boolean;
  start: string;
  end: string;
  timezone: string;
}

/** The local wall-clock time of a Daily check-in. */
export interface CheckinDailyTime {
  /** HH:MM, 24-hour. */
  time: string;
  timezone: string;
}

export interface ProjectCheckinStatus {
  /** The owner's own check-in instructions; empty while the default applies. */
  instructions?: string;
  /** What runs without them. Absent from servers that cannot change them. */
  default_instructions?: string;
  quiet?: boolean;
  quiet_boundary?: string;
  status: "idle" | "running" | "silent" | "reported" | "failed" | "timeout" | "offline" | "cancelled" | "unknown";
  manual: boolean;
  failure_reason?: string;
  at?: string;
  message_id?: string;
  brief?: string;
  next_at?: string;
  overdue: boolean;
}

/** One activity on an issue in the project, with the issue it happened on. */
export interface ProjectActivityEntry {
  id: string;
  issue_id: string;
  issue_identifier: string;
  issue_title: string;
  issue_status: string;
  actor_type: string;
  actor_id: string;
  action: string;
  details: Record<string, unknown>;
  created_at: string;
}

export interface ProjectActivityPage {
  entries: ProjectActivityEntry[];
  /** Reads the next older page; null on the last one. */
  next_cursor: string | null;
}

export interface Project {
  id: string;
  workspace_id: string;
  title: string;
  visibility?: ProjectVisibility;
  description: string | null;
  icon: string | null;
  status: ProjectStatus;
  priority: ProjectPriority;
  lead_type: "member" | "agent" | null;
  lead_id: string | null;
  // Older backends omit these; null means the creator is unknown.
  creator_type?: "member" | "agent" | null;
  creator_id?: string | null;
  // Calendar days ("YYYY-MM-DD"), no time-of-day or timezone — same contract as
  // issue.start_date / issue.due_date.
  start_date: string | null;
  due_date: string | null;
  created_at: string;
  updated_at: string;
  /**
   * The later of the project's own last edit and the latest activity on its
   * issues. Older servers omit it; read it through projectLastActivityAt.
   */
  last_activity_at?: string;
  issue_count: number;
  /** Done and cancelled issues together; prefer `progress` for completion. */
  done_count: number;
  /** Optional because older servers do not send it. */
  progress?: ProjectProgress;
  resource_count: number;
  /**
   * The workflow this project uses; null for the workspace Default workflow.
   * Optional because older servers do not send it. (MUL-7420)
   */
  workflow_id?: string | null;
  /**
   * Set while the project is archived: hidden from default lists and pickers
   * and closed to new issues, otherwise intact. Orthogonal to `status`.
   * Optional because older servers do not send it. (MUL-8861)
   */
  archived_at?: string | null;
  archived_by_type?: "member" | "agent" | null;
  archived_by_id?: string | null;
  /** Project Workbench V0 (MUL-11612): Lead Agent + canonical 1:1 chat + Overview OCC + proactive check-in. */
  lead_agent_id?: string | null;
  chat_session_id?: string | null;
  chat_session_owner_id?: string | null;
  description_revision?: number;
  checkin_quiet_hours?: CheckinQuietHours | null;
  checkin_enabled?: boolean;
  checkin_interval_seconds?: number;
  /** Unset for a Daily check-in that still counts 24 hours from the last one. */
  checkin_daily_time?: CheckinDailyTime | null;
  checkin_paused_reason?: string | null;
  checkin_last_checked_at?: string | null;
  checkin_last_outcome?: string | null;
  checkin_last_note?: string | null;
  checkin_next_at?: string | null;
}

export interface CompactProjectChatResponse {
  compacted: boolean;
  already_compact: boolean;
  summary_updated: boolean;
  notice_message?: ChatMessage | null;
}

export interface ArchiveProjectResponse extends Project {
  /** Autopilots the archive paused because they file into this project. */
  paused_autopilot_ids: string[];
}

export interface CreateProjectRequest {
  title: string;
  visibility?: ProjectVisibility;
  member_ids?: string[];
  description?: string;
  icon?: string;
  status?: ProjectStatus;
  priority?: ProjectPriority;
  lead_type?: "member" | "agent";
  lead_id?: string;
  start_date?: string;
  due_date?: string;
  /** Workflow to use from the start; omitted uses the Default workflow. */
  workflow_id?: string | null;
  /** Lead Agent for the Project dual-pane workbench (MUL-11612). */
  lead_agent_id?: string | null;
  /** Ask the server to trigger a single proactive opening turn by the Lead Agent (UI flows only). */
  trigger_lead_kickoff?: boolean;
  checkin_quiet_hours?: CheckinQuietHours;
  checkin_enabled?: boolean;
  checkin_interval_seconds?: number;
  // Resources to attach in the same transaction as the project. Server returns
  // 4xx (and rolls back) if any one is invalid or duplicate.
  resources?: CreateProjectResourceRequest[];
}

export interface UpdateProjectRequest {
  title?: string;
  visibility?: ProjectVisibility;
  member_ids?: string[];
  description?: string | null;
  icon?: string | null;
  status?: ProjectStatus;
  priority?: ProjectPriority;
  lead_type?: "member" | "agent" | null;
  lead_id?: string | null;
  // Omit the key to leave the date untouched; send null (or "") to clear it.
  start_date?: string | null;
  due_date?: string | null;
  lead_agent_id?: string | null;
  expected_description_revision?: number;
  trigger_lead_kickoff?: boolean;
  checkin_quiet_hours?: CheckinQuietHours | null;
  checkin_enabled?: boolean;
  checkin_interval_seconds?: number;
  checkin_daily_time?: CheckinDailyTime;
  /** null restores the default instructions. */
  checkin_instructions?: string | null;
}

export interface EditProjectDescriptionRequest {
  edits: Array<{ old_text: string; new_text: string }>;
  expected_description_revision?: number;
}

export interface ListProjectsResponse {
  projects: Project[];
  total: number;
}

// ProjectResource is a typed pointer from a project to an external resource.
// The resource_ref shape depends on resource_type. New types add a case in
// validateAndNormalizeResourceRef on the server and a renderer in the UI.
//
// Known types (UI must default-case unknown server-side additions):
//   - github_repo: cloud-side git checkout, ref = { url, ref?, default_branch_hint?, sparse_paths?, worktree_shared? }
//   - local_directory: agent execution on a specific daemon,
//     ref = { local_path, daemon_id, label?, execution_mode? }
export type ProjectResourceType = "github_repo" | "local_directory";

export interface GithubRepoResourceRef {
  url: string;
  ref?: string;
  default_branch_hint?: string;
  sparse_paths?: string[];
  worktree_shared?: {
    paths: string[];
    ttl?: string;
    copy_budget?: { max_bytes?: number; max_entries?: number };
  };
}

/**
 * How tasks sharing one local directory are executed.
 *
 * - `in_place`: the agent works directly in the user's directory and tasks run
 *   one at a time — a second task waits in `waiting_local_directory`. Edits
 *   land in the user's working copy.
 * - `worktree`: each task gets its own git worktree of that repo inside the
 *   runtime's workspace, so tasks run concurrently and deliver their work as a
 *   branch instead of touching the working copy. Every task of one conversation
 *   shares that branch — `agent/<agent>/<issue>` — so a follow-up continues the
 *   previous turn's work; a task with no conversation behind it gets
 *   `agent/<agent>/<task>`. Continuation is decided by an ownership record in
 *   the repo, not by the branch name, so a same-named branch the user made is
 *   never adopted.
 *
 * Absent means `in_place`: resources created before the mode existed keep their
 * original behavior, so this is optional rather than defaulted on the server.
 */
export type LocalDirectoryExecutionMode = "in_place" | "worktree";

export interface LocalDirectoryResourceRef {
  local_path: string;
  daemon_id: string;
  label?: string;
  execution_mode?: LocalDirectoryExecutionMode;
}

export type ProjectResourceRef =
  | GithubRepoResourceRef
  | LocalDirectoryResourceRef
  | Record<string, unknown>;

export interface ProjectResource {
  id: string;
  project_id: string;
  workspace_id: string;
  resource_type: ProjectResourceType;
  resource_ref: ProjectResourceRef;
  label: string | null;
  position: number;
  created_at: string;
  created_by: string | null;
}

export interface CreateProjectResourceRequest {
  resource_type: ProjectResourceType;
  resource_ref: ProjectResourceRef;
  label?: string;
  position?: number;
}

// resource_type is immutable server-side; partial-update payload mirrors that.
// Sending only the field(s) you want to change is fine — the server merges
// the request body with the existing row, including resource_ref shortcuts.
export interface UpdateProjectResourceRequest {
  resource_ref?: ProjectResourceRef;
  label?: string | null;
  position?: number;
}

export interface ListProjectResourcesResponse {
  resources: ProjectResource[];
  total: number;
}
