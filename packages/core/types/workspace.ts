/**
 * A guest (MUL-9420) sees only the projects in its `project_ids`, cannot edit
 * issue properties or run agents, and takes no seat.
 */
export type MemberRole = "owner" | "admin" | "member" | "guest";

export interface WorkspaceRepo {
  url: string;
  description?: string;
  sparse_paths?: string[];
}

export interface Workspace {
  id: string;
  name: string;
  slug: string;
  description: string | null;
  context: string | null;
  settings: Record<string, unknown>;
  repos: WorkspaceRepo[];
  issue_prefix: string;
  avatar_url: string | null;
  created_at: string;
  updated_at: string;
  pinned_at?: string | null;
}

/**
 * One MCP server in the workspace's library.
 *
 * This is the WHOLE read shape: the stored configuration is write-only, so
 * urls, commands, headers, and env never leave the server for any role. UI
 * that needs to change an entry sends a replacement rather than editing what
 * it read back.
 *
 * `enabled` is only present on an AGENT's assignment list, where it is the
 * per-agent toggle; the workspace library listing has no binding to report.
 */
export interface WorkspaceMcpServer {
  id: string;
  workspace_id: string;
  name: string;
  transport: string;
  enabled?: boolean;
  /**
   * Live agents the entry is assigned to. Only the workspace library listing
   * carries it, and servers older than this field omit it.
   */
  agent_count?: number;
  created_at: string;
  updated_at: string;
}

export interface Member {
  id: string;
  workspace_id: string;
  user_id: string;
  role: MemberRole;
  created_at: string;
}

export interface User {
  id: string;
  name: string;
  email: string;
  avatar_url: string | null;
  onboarded_at: string | null;
  /**
   * JSONB payload from the server. Typed as `unknown` here so this module
   * stays independent of the questionnaire shape — the onboarding views
   * cast into `Partial<QuestionnaireAnswers>` when reading. Server always
   * returns an object (defaults to `{}`), never null.
   */
  onboarding_questionnaire: Record<string, unknown>;
  /** Preferred UI language. null means "follow client/system". */
  language: string | null;
  /**
   * Free-form self-description (role, stack, preferences). Injected into
   * the agent brief so coding agents have cheap, durable context about
   * who is requesting the work. Server always returns a string —
   * NOT NULL DEFAULT '' at the column level, empty when unset.
   */
  profile_description: string;
  /** Pinned IANA tz; null means "use browser-detected tz at render time". */
  timezone: string | null;
  /** Linked personal GitHub login used for PR attribution (MUL-10855). */
  github_login?: string | null;
  /** GitHub noreply commit email derived from linked GitHub user id + login. */
  github_noreply_email?: string | null;
  /** Explicit Git co-author display name override. */
  git_name?: string | null;
  /** Explicit Git co-author email override (never falls back to login email). */
  git_email?: string | null;
  /**
   * Newest release whose What's new highlights the user has dismissed.
   * null = never dismissed; undefined = the server predates read tracking,
   * so the client must not auto-open the card (it would reappear forever).
   */
  whats_new_seen_version?: string | null;
  /**
   * "Star us on GitHub" prompt bookkeeping. An undefined count means the
   * server predates it, so the client must never show the prompt.
   */
  star_prompt_shown_count?: number;
  star_prompt_last_shown_at?: string | null;
  star_prompt_starred_at?: string | null;
  /** Configures instance-wide settings such as single sign-on. */
  is_instance_admin?: boolean;
  created_at: string;
  updated_at: string;
}

export interface MemberWithUser {
  id: string;
  workspace_id: string;
  user_id: string;
  role: MemberRole;
  created_at: string;
  name: string;
  email: string;
  avatar_url: string | null;
  /** The projects a guest can access. Absent for every other role. */
  project_ids?: string[];
}

export interface Invitation {
  id: string;
  workspace_id: string;
  inviter_id: string;
  invitee_email: string;
  invitee_user_id: string | null;
  role: MemberRole;
  status: "pending" | "accepted" | "declined" | "expired";
  created_at: string;
  updated_at: string;
  expires_at: string;
  inviter_name?: string;
  inviter_email?: string;
  workspace_name?: string;
  /** The projects a guest invitation grants. */
  project_ids?: string[];
}

export interface ShareLink {
  id: string;
  workspace_id: string;
  code: string;
  created_by: string;
  role: MemberRole;
  expires_at: string | null;
  max_uses: number | null;
  use_count: number;
  is_active: boolean;
  created_at: string;
  creator_name?: string;
  creator_email?: string;
}

/** A workspace whose members the viewer can import into another workspace. */
export interface MemberImportSource {
  id: string;
  name: string;
  slug: string;
  /** Non-guest members of the source not yet in the target. */
  candidate_count: number;
}

/** Imported members keep their role, except that an owner becomes an admin. */
export type MemberImportRole = "admin" | "member";

export interface MemberImportCandidate {
  user_id: string;
  name: string;
  email: string;
  avatar_url: string | null;
  source_role: MemberRole;
  target_role: MemberImportRole;
}

export type MemberImportSkipReason =
  | "not_in_source"
  | "already_member"
  | "member_limit_reached"
  | "failed";

export interface ImportMembersResult {
  added: MemberWithUser[];
  skipped: { user_id: string; reason: MemberImportSkipReason }[];
}

/** Instance-wide single sign-on settings, as instance admins see them. */
export interface InstanceSSOSettings {
  enabled: boolean;
  display_name: string;
  issuer_url: string;
  client_id: string;
  /** The secret itself never leaves the server. */
  has_client_secret: boolean;
  scopes: string;
  oidc_only: boolean;
  /** The redirect URI to register at the identity provider. */
  callback_url: string;
  /** False until MULTICA_AUTH_SECRET_KEY is set; saving is refused then. */
  secret_key_configured: boolean;
}

export interface UpdateInstanceSSORequest {
  enabled: boolean;
  display_name: string;
  issuer_url: string;
  client_id: string;
  /** Empty keeps the stored secret. */
  client_secret: string;
  scopes: string;
  oidc_only: boolean;
}

export interface ShareLinkInfo {
  workspace_name: string;
  workspace_slug: string;
  creator_name?: string;
  role: MemberRole;
}
