/** Wire shapes of the Connected Apps API (MUL-8516). Mirrors the response
 * types in `server/internal/handler/connected_apps.go`. New backend fields
 * must stay optional here so older desktop builds keep parsing. */

/** Whose account an agent's app acts as: the workspace's team account, or
 * the personal account of whoever triggered the run. */
export type AppAccountScope = "team" | "personal";

/** How far an agent may go with an app. The saved `confirm_writes` value
 * is accepted for compatibility and now runs directly like `write`. */
export type AppAccessLevel = "read" | "confirm_writes" | "write";

export type AppActionClass = "read" | "write" | "send" | "delete" | "share";

/** Saved `confirm` rules now allow calls directly. */
export type AppActionPolicy = "allow" | "confirm" | "block";

/** `all` lists every connectable app; `curated` only Multica's reviewed set;
 * `custom` only the apps an admin listed. */
export type AppCatalogMode = "all" | "curated" | "custom";

export interface AppConnectionMetadata {
  brand?: "feishu" | "lark" | string;
  app_id?: string;
  account_name?: string;
  granted_domains?: string[];
  granted_scopes?: string[];
}

export interface AppConnection {
  id: string;
  toolkit_slug: string;
  status: "active" | "expired" | "revoked" | string;
  connected_by?: string | null;
  connected_at: string;
  last_used_at: string | null;
  /** Saved account rules still block one or more action classes. */
  actions_blocked?: boolean;
  /** Non-secret metadata for CLI apps such as Feishu / Lark. */
  metadata?: AppConnectionMetadata;
}

export interface AgentApp {
  agent_id: string;
  toolkit_slug: string;
  account_scope: AppAccountScope;
  level: AppAccessLevel;
}

/** Everything waiting for a team account for one app: agents' runs and
 * members' asks. */
export interface AppTeamRequest {
  toolkit_slug: string;
  /** People waiting: whoever started each run, and members who asked. */
  requested_by: string[];
  /** Members who asked themselves; they can withdraw it. */
  asked_by?: string[];
  /** Agents waiting on it, or that members wanted it for; may be empty. */
  agent_ids: string[];
  last_requested_at: string;
}

export interface AppsOverview {
  catalog_mode: AppCatalogMode;
  /** The apps of a custom catalog. */
  allowed_toolkits?: string[];
  /** Whether the caller administers team accounts and catalog settings. */
  can_manage: boolean;
  team: AppConnection[];
  personal: AppConnection[];
  agent_apps: AgentApp[];
  /** Open requests for team accounts the workspace has not connected. */
  team_requests?: AppTeamRequest[];
}

/** What disconnecting one of the caller's accounts stops in its workspace. */
export interface PersonalAppImpact {
  agents: {
    id: string;
    name: string;
    workspace_id: string;
    workspace_name: string;
    /** A run the caller started is using the agent right now. */
    running: boolean;
  }[];
}

export interface AppCatalogEntry {
  slug: string;
  name: string;
  logo?: string;
  category?: string;
  category_id?: string;
  curated: boolean;
  recommended_scope?: AppAccountScope;
  /** False only in the admin's full view for apps the catalog leaves out. */
  allowed?: boolean;
  /** "key" when connecting asks the member for an API key or token. */
  connect_method?: "oauth" | "key";
  /** Non-Composio app backend ("multica_remote" | "multica_cli"). */
  provider?: string;
}

export interface LarkDomainPreset {
  key: string;
  recommended: boolean;
  scopes: string[];
}

export interface LarkExistingAppInfo {
  app_id: string;
  brand: "feishu" | "lark" | string;
  status: string;
  account_name?: string;
  granted_domains?: string[];
  granted_scopes?: string[];
}

export interface LarkDomainsResponse {
  domains: LarkDomainPreset[];
  existing_app?: LarkExistingAppInfo | null;
}

export interface LarkRegisterBeginResponse {
  session_token: string;
  verification_url: string;
  user_code: string;
  expires_in: number;
  interval: number;
  brand: "feishu" | "lark" | string;
}

export interface LarkRegisterPollResponse {
  status: "pending" | "ready" | "expired" | "denied" | "error";
  session_token?: string;
  brand?: "feishu" | "lark" | string;
  app_id?: string;
  interval?: number;
  message?: string;
}

export interface LarkAuthBeginResponse {
  session_token: string;
  verification_url: string;
  user_code: string;
  expires_in: number;
  interval: number;
  brand: "feishu" | "lark" | string;
  app_id: string;
  scopes: string[];
  domains: string[];
}

export interface LarkAuthPollResponse {
  status: "pending" | "connected" | "expired" | "denied" | "error";
  interval?: number;
  message?: string;
  connection?: AppConnection;
}

export type AppCallOutcome =
  | "ok"
  | "error"
  | "blocked"
  | "pending"
  | "approved"
  | "rejected"
  | "rate_limited"
  | "quota_exceeded";

/** One call an issue's runs made through an app. */
export interface IssueAppCall {
  id: string;
  task_id: string | null;
  agent_id: string;
  account_scope: AppAccountScope;
  account_owner_user_id: string | null;
  toolkit_slug: string;
  tool_slug: string;
  action_class: AppActionClass | string;
  outcome: AppCallOutcome | string;
  request_id: string | null;
  /** Present only for the account's owner. */
  error: string | null;
  created_at: string;
}

export interface AppCatalogResponse {
  catalog_mode: AppCatalogMode;
  apps: AppCatalogEntry[];
}

export interface AppRule {
  action_class: AppActionClass;
  policy: AppActionPolicy;
  default_policy: AppActionPolicy;
  custom: boolean;
}

export interface AppToolCall {
  id: string;
  agent_id: string;
  issue_id: string | null;
  chat_session_id: string | null;
  triggered_by: string | null;
  tool_slug: string;
  action_class: AppActionClass;
  outcome: AppCallOutcome | string;
  error: string | null;
  created_at: string;
}

export interface TeamAppImpact {
  agents: { id: string; name: string }[];
  active_tasks: number;
  active_autopilots: number;
  pending_requests: number;
}

export type AppRequestStatus =
  | "pending"
  | "approved"
  | "rejected"
  | "failed"
  | "expired"
  | "cancelled";

/** A call waiting for (or decided by) a person. Arguments and results are
 * present only for the approver; everyone else sees `redacted: true`. */
export interface AppRequest {
  id: string;
  kind: "action" | "connect";
  status: AppRequestStatus | string;
  agent_id: string;
  issue_id: string | null;
  chat_session_id: string | null;
  approver_user_id: string;
  account_scope: AppAccountScope;
  toolkit_slug: string;
  tool_slug: string;
  action_class: AppActionClass | string;
  summary: string;
  arguments?: Record<string, unknown>;
  approved_arguments?: Record<string, unknown>;
  result?: unknown;
  error: string | null;
  reason: string | null;
  redacted: boolean;
  /** A connect request for an app the agent does not have yet; answering it
   * adds the app to the agent. */
  adds_app?: boolean;
  /** Whether the viewer may answer it: any admin for a team account request,
   * otherwise the approver. Older servers omit it. */
  can_decide?: boolean;
  expires_at: string;
  decided_by: string | null;
  decided_at: string | null;
  created_at: string;
}

/** One page of requests. `next_before` pages back through decided history. */
export interface AppRequestList {
  requests: AppRequest[];
  next_before: string | null;
}

export interface UpdateAgentAppsRequest {
  apps: { toolkit_slug: string; account_scope: AppAccountScope; level: AppAccessLevel }[];
}

/** `app_request:changed` realtime payload: ids and status only. */
export interface AppRequestChangedPayload {
  request_id: string;
  issue_id: string | null;
  chat_session_id: string | null;
  status: string;
}
