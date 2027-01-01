import type { Issue, IssueMetadata, IssueStatus, IssueStatusCategory, IssuePriority, IssueAssigneeType } from "./issue";
import type { IssuePropertyValues, PropertyFilterValue } from "./property";
import type { MemberRole } from "./workspace";
import type { Project, ProjectStatus } from "./project";

// Issue API
export interface CreateIssueRequest {
 blocked_by?: string[];
  title: string;
  description?: string;
  status?: IssueStatus;
  priority?: IssuePriority;
  assignee_type?: IssueAssigneeType;
  assignee_id?: string;
  parent_issue_id?: string;
  project_id?: string;
  /** Ordered stage (>= 1) grouping this sub-issue under its parent. */
  stage?: number;
  start_date?: string;
  due_date?: string;
  attachment_ids?: string[];
  /** Issue-scoped label IDs to attach in the same transaction as the create.
   *  Unknown or non-issue ids are rejected by the server with 400. */
  label_ids?: string[];
  /** ID-keyed custom-property values validated and persisted atomically with
   * the issue. */
  properties?: IssuePropertyValues;
  /** Create and assign the issue without starting an agent/squad run. */
  suppress_run?: boolean;
  /** Ask the server to derive a concise title from `description` when `title` is empty. */
  auto_title?: boolean;
  /** Create even when an active issue with the same title exists, instead of
   *  getting 409 active_duplicate_issue. */
  allow_duplicate?: boolean;
}

export interface CreateCommentSubIssueManualRequest {
  mode: "manual";
  capture_token: string;
  issue: CreateIssueRequest;
}

export interface CreateCommentSubIssueAgentRequest {
  mode: "agent";
  capture_token: string;
  quick_create: {
    agent_id?: string;
    squad_id?: string;
    prompt: string;
    priority?: IssuePriority;
    due_date?: string;
    project_id?: string | null;
    attachment_ids?: string[];
  };
}

export type CreateCommentSubIssueRequest =
  | CreateCommentSubIssueManualRequest
  | CreateCommentSubIssueAgentRequest;

export interface UpdateIssueRequest {
 blocked_by?: string[];
 remove_blocked_by?: string[];
  /** Legacy aggregate compare-and-swap token. New text editors use field
   * baselines so unrelated issue activity does not reject their edits. */
  expected_revision?: number;
  title?: string;
  /** Authoritative title the editor adopted before producing this update. */
  title_base?: string;
  description?: string;
  /** Authoritative description the editor had adopted before producing this
   * update. The server uses it to merge channel media that landed meanwhile. */
  description_base?: string;
  /** The `description_revision` the edit started from. The server merges the
   * edit with later changes, or answers with a conflict when it cannot. */
  description_base_revision?: number;
  status?: IssueStatus;
  priority?: IssuePriority;
  assignee_type?: IssueAssigneeType | null;
  assignee_id?: string | null;
  position?: number;
  start_date?: string | null;
  due_date?: string | null;
  parent_issue_id?: string | null;
  project_id?: string | null;
  /** Ordered stage (>= 1); null clears it (unstaged). */
  stage?: number | null;
  /** Attachment IDs to bind to this issue alongside the description update.
   *  Used by the description editor to register newly uploaded files so they
   *  surface in `issueAttachments` and keep their preview Eye on refresh. */
  attachment_ids?: string[];
  /** Skip starting the agent run this write would trigger ("暂时不启动",
   *  MUL-3375). The assignee/status change still applies. Control field —
   *  strip from optimistic cache patches; never written onto the Issue. */
  suppress_run?: boolean;
  /** When a status change hands the issue off to a workflow step's handler,
   *  also stop the active runs of the agent it was taken from (MUL-7420).
   *  Control field — strip from optimistic cache patches. */
  stop_previous_assignee_runs?: boolean;
  /** With a project move: enter the destination workflow's column the issue
   *  lands on, handing it off like a status change (MUL-7420). Without it a
   *  project move is administrative. Control field — strip from optimistic
   *  cache patches. */
  enter_workflow_step?: boolean;
  /** Marks this issue as a duplicate of another issue (MUL-7349). The server
   *  also sets status to cancelled; any later status change away from
   *  cancelled removes the mark. Write-only — read it back through
   *  `listIssueDuplicates`. Control field: strip from optimistic patches. */
  duplicate_of_issue_id?: string;
}

/** Label changes for a batch update; add and remove leave other labels alone, clear removes every label not being added. */
export interface BatchIssueLabelOps {
  add?: string[];
  remove?: string[];
  clear?: boolean;
}

/** Custom property changes for a batch update, keyed by property id. */
export interface BatchIssuePropertyOps {
  set?: IssuePropertyValues;
  unset?: string[];
}

export type BatchIssueOutcome =
  | "updated"
  | "unchanged"
  | "skipped"
  | "would_update"
  | "deleted"
  | "would_delete";

/** One issue's outcome in a batch write; skipped results carry a reason code. */
export interface BatchIssueResult {
  issue_id: string;
  identifier?: string;
  outcome: BatchIssueOutcome;
  code?: string;
  message?: string;
}

export interface BatchUpdateIssuesResponse {
  /** Issues that now hold the requested values (updated or already unchanged). */
  updated: number;
  /** Absent on servers that predate per-issue results. */
  results?: BatchIssueResult[];
  dry_run?: boolean;
  /** The response could not be read, so which issues changed is unknown. */
  unconfirmed?: boolean;
}

/** Both sides of an issue's duplicate relation (MUL-7349). */
export interface IssueDuplicates {
  /** The original this issue duplicates, when it is marked as a duplicate. */
  duplicate_of: Issue | null;
  /** Issues marked as duplicates of this one. */
  duplicates: Issue[];
}

/**
 * Server-owned drag intent. The client may use a provisional position for its
 * optimistic animation, but the canonical position is derived from these
 * workspace-scoped neighbors by `POST /api/issues/:id/move`.
 */
export interface MoveIssueRequest
  extends Pick<
    UpdateIssueRequest,
    | "status"
    | "assignee_type"
    | "assignee_id"
    | "parent_issue_id"
    | "project_id"
    | "stop_previous_assignee_runs"
  > {
  before_id: string | null;
  after_id: string | null;
}

/** Inputs to `POST /api/issues/preview-trigger`. A nil prospective field means
 *  "leave unchanged"; `isCreate` previews a not-yet-persisted issue. */
export interface IssueTriggerPreviewParams {
  issueIds?: string[];
  isCreate?: boolean;
  assigneeType?: IssueAssigneeType | null;
  assigneeId?: string | null;
  status?: IssueStatus;
}

/** One issue that WILL start a run under the prospective write. `agent_id` is
 *  the runnable agent (squad leader for squads). */
export interface IssueTriggerPreviewItem {
  issue_id: string;
  agent_id: string;
  source: string;
}

export interface IssueTriggerPreview {
  triggers: IssueTriggerPreviewItem[];
  total_count: number;
}

export interface ListIssuesParams {
 blocked?: boolean;
  limit?: number;
  offset?: number;
  workspace_id?: string;
  /** Flat-table quick search. Matches issue title words or an exact issue number. */
  q?: string;
  status?: IssueStatus;
  /** Multi-value table facet. OR within the field. */
  statuses?: IssueStatus[];
  /**
   * Filter by lifecycle category rather than by exact key, so one bucket holds
   * all concrete and custom statuses in that phase. Task views use exact
   * status keys for their columns instead.
   */
  status_category?: IssueStatusCategory;
  /** Multi-value form of `status_category`. OR within the field. */
  status_categories?: IssueStatusCategory[];
  priority?: IssuePriority;
  /** Multi-value table facet. OR within the field. */
  priorities?: IssuePriority[];
  assignee_id?: string;
  assignee_ids?: string[];
  /**
   * Narrow to issues assigned to the given actor kinds (member / agent /
   * squad) — powers the workspace Members/Agents tabs server-side.
   */
  assignee_types?: IssueAssigneeType[];
  creator_id?: string;
  created_by_user_id?: string;
  project_id?: string;
  /** Actor-aware table facets. OR within each field. */
  assignee_filters?: IssueActorRef[];
  include_no_assignee?: boolean;
  creator_filters?: IssueActorRef[];
  project_ids?: string[];
  include_no_project?: boolean;
  label_ids?: string[];
  /** Restrict the window to root issues instead of filtering loaded pages. */
  top_level_only?: boolean;
  /**
   * Hard restriction of the window to the given issue ids (the table's
   * agents-working facet sends the live running-issue set). An EMPTY array is
   * meaningful and yields an EMPTY window — omit the field entirely for "no
   * restriction".
   */
  ids?: string[];
  /**
   * Widen the assignee filter to issues where the user is the *indirect*
   * assignee — assignee is one of the user's owned agents, or a squad led by
   * an agent the user owns. Direct member assignment is intentionally excluded:
   * `involves_user_id` and `assignee_id=<user>` (tab "Assigned to me") produce
   * disjoint result sets by construction.
   */
  involves_user_id?: string;
  /** JSONB containment filter on `issue.metadata`. AND across keys. */
  metadata?: IssueMetadata;
  /** Custom-property filter: definition id → accepted values (option ids or
   *  "true"/"false" for checkbox; a plain string is exact equality, an
   *  operator object narrows it). OR within a definition, AND across. */
  properties?: Record<string, PropertyFilterValue[]>;
  /**
   * Restrict the result to issues with at least one of `start_date` /
   * `due_date` set. Used by the Project Gantt view so it doesn't have to
   * page through every issue on the project just to discard the unscheduled
   * majority on the client.
   */
  scheduled?: boolean;
  date_field?: "created_at" | "updated_at";
  date_start?: string;
  date_end?: string;
  sort_by?:
    | "position"
    | "status"
    | "priority"
    | "title"
    | "created_at"
    | "updated_at"
    | "last_activity"
    | "start_date"
    | "due_date"
    | `property:${string}`;
  sort_direction?: "asc" | "desc";
}

export interface IssueActorRef {
  type: IssueAssigneeType;
  id: string;
}

/** Raw backend response shape for `GET /api/issues`. */
export interface ListIssuesResponse {
  issues: Issue[];
  total: number;
}

// Server-authoritative Table query contract. Membership, grouping and counts
// are evaluated against the complete result set; the browser only owns view
// state such as collapsed groups/parents.
export type IssueTableScope =
  | { kind: "workspace"; assignee_types?: IssueAssigneeType[] }
  | { kind: "project"; project_id: string; assignee_types?: IssueAssigneeType[] }
  | { kind: "assignee"; actor: IssueActorRef }
  | { kind: "creator"; actor: IssueActorRef }
  | { kind: "my"; relation: "assigned" | "created" | "involved" | "any" };

export type IssueTableRelation = "assigned" | "created" | "my_agents" | "subscribed" | "blocked";

export type IssueTableNegatableFilter =
  | "statuses"
  | "priorities"
  | "assignees"
  | "creators"
  | "project_ids"
  | "project_statuses"
  | "label_ids"
  | "relations"
  | "due_dates";

export type IssueTableDueDate = "overdue" | "today" | "this_week" | "next_7_days" | "none";

/** One node of `filters.advanced`: a group when it has `children`. */
export type IssueTableFilterNode = IssueTableFilterGroup | IssueTableFilterCondition;

export interface IssueTableFilterGroup {
  match: "all" | "any";
  children: IssueTableFilterNode[];
}

export interface IssueTableFilterCondition {
  /** A flat filter's field, or `property:<definitionId>`. */
  field: IssueTableNegatableFilter | `property:${string}`;
  negate?: boolean;
  /** Actors are `${type}:${id}`; assignees and project_ids accept "none".
   *  A property takes `filters.properties` members. */
  values: PropertyFilterValue[];
}

export interface IssueTableFilters {
  statuses?: IssueStatus[];
  priorities?: IssuePriority[];
  assignees?: IssueActorRef[];
  include_no_assignee?: boolean;
  creators?: IssueActorRef[];
  project_ids?: string[];
  include_no_project?: boolean;
  /** Lifecycle status of the parent project. A separate dimension from
   *  `project_ids` (AND across the two); an issue with no project never
   *  matches. */
  project_statuses?: ProjectStatus[];
  label_ids?: string[];
  /** How the requesting user relates to the issue, OR within the list:
   *  assigned to me, created by me, assigned to an agent I own. */
  relations?: IssueTableRelation[];
  /** Dimensions whose predicate is inverted ("is not"). Listing a dimension
   *  that has no values of its own changes nothing. */
  negate?: IssueTableNegatableFilter[];
  /** Relative due-date buckets, OR within the list. Needs `today`. */
  due_dates?: IssueTableDueDate[];
  /** The viewer's calendar day ("YYYY-MM-DD") the due-date buckets resolve
   *  against. */
  today?: string;
  /** A condition tree ANDed with the flat filters above. */
  advanced?: IssueTableFilterGroup;
  /** Same shape as `ListIssuesParams.properties`: bare strings are exact
   *  equality / "No value", operator objects narrow scalar matches. */
  properties?: Record<string, PropertyFilterValue[]>;
  date?: {
    field: "created_at" | "updated_at";
    start: string;
    end: string;
  };
  working_only?: boolean;
  /** No visible running or queued work, matching the Inbox Idle filter. */
  idle_only?: boolean;
  /** Match the running-task issue projection returned by
   *  `/api/working-agents`. An explicit empty list matches nothing. */
  working_issue_ids?: string[];
  /** Match the viewer's unread issues as the client holds them
   *  (`/api/issues/unread`). An explicit empty list matches nothing. */
  unread_issue_ids?: string[];
  include_sub_issues?: boolean;
}

export type IssueTableSortField =
  | "position"
  | "status"
  | "priority"
  | "title"
  | "created_at"
  | "updated_at"
  | "last_activity"
  | "start_date"
  | "due_date"
  | `property:${string}`;

export interface IssueTableQuerySpec {
  scope: IssueTableScope;
  filters: IssueTableFilters;
  search?: string;
  sort: {
    field: IssueTableSortField;
    direction: "asc" | "desc";
  };
}

export type IssueTableGroupSpec =
  | { kind: "none" }
  | { kind: "status" }
  /**
   * Group by the CATEGORY a status behaves as, not by the status key.
   *
   * Retained for installed clients. New Board/List/Swimlane surfaces group by
   * concrete status keys, not categories. The descriptor still reports
   * `value.kind === "status"` for response compatibility; the group KEY is
   * what distinguishes category buckets from concrete statuses. By default
   * buckets use the seven-value wire enum; category_format=lifecycle opts into
   * unstarted/started/done/closed.
   * (MUL-6243)
   */
  | { kind: "status_category"; category_format?: "lifecycle" }
  | { kind: "assignee" }
  | { kind: "project" }
  | { kind: "parent" }
  | {
      kind: "compound";
      primary: "assignee" | "project" | "parent";
      /** `status_category` folds custom statuses into their category's cell. */
      secondary: "status" | "status_category";
      /** Omit for legacy seven-value category buckets; only for status_category. */
      category_format?: "lifecycle";
      /** Optional visible secondary buckets. When present, the server pages
       * only primary groups that contain at least one matching card and
       * returns `total` for that complete visible result set. */
      secondary_values?: IssueStatus[] | IssueStatusCategory[];
    }
  | { kind: "property"; property_id: string; include_empty?: boolean };

/** Response-side actor reference. Kept open for forward compatibility: an
 * installed desktop client may receive a new actor kind from a newer server. */
export interface IssueTableActorRef {
  type: string;
  id: string;
}

export interface IssueTableParentRef {
  id: string;
  number: number;
  identifier: string;
  title: string;
  status: string;
}

export type IssueTableGroupValue =
  | { kind: "status"; status: string }
  | { kind: "assignee"; actor: IssueTableActorRef | null }
  | { kind: "project"; project_id: string | null }
  | {
      kind: "parent";
      parent_id: string | null;
      parent: IssueTableParentRef | null;
      value_state: "value" | "unavailable" | "unset";
    }
  | {
      kind: "property";
      property_id: string;
      value?: string | boolean | null;
      value_state: "value" | "unavailable" | "unset";
    };

export interface IssueTableGroupDescriptor {
  key: string;
  value: IssueTableGroupValue;
  count: number;
  /** Present for compound groups. These opaque keys can be passed straight
   * back to `/table/rows`; clients must not reconstruct them. */
  secondary_groups?: IssueTableGroupDescriptor[];
}

export interface IssueTablePageRequest {
  limit?: number;
  cursor?: string | null;
}

export interface IssueTableGroupsRequest {
  query: IssueTableQuerySpec;
  group: Exclude<IssueTableGroupSpec, { kind: "none" }>;
  page?: IssueTablePageRequest;
}

export interface IssueTableGroupsResponse {
  query_fingerprint: string;
  total: number;
  groups: IssueTableGroupDescriptor[];
  next_cursor: string | null;
}

export interface IssueTableRowsRequest {
  query: IssueTableQuerySpec;
  group: IssueTableGroupSpec;
  group_key: string | null;
  hierarchy: { enabled: boolean };
  parent_id: string | null;
  page?: IssueTablePageRequest;
}

export interface IssueTableRow {
  issue: Issue;
  direct_child_count: number;
}

export interface IssueTableRowsResponse {
  query_fingerprint: string;
  group_key: string | null;
  parent_id: string | null;
  total: number;
  rows: IssueTableRow[];
  branch_total: number;
  next_cursor: string | null;
}

export type IssueTableFacetSpec =
  | { kind: "status" }
  | { kind: "priority" }
  | { kind: "assignee" }
  | { kind: "creator" }
  | { kind: "project" }
  | { kind: "label" }
  | { kind: "property"; property_id: string }
  /** Agents running issue work inside this surface. `key` is the agent id,
   *  `count` its running-task count. Evaluated against the surface's own scope
   *  and filters, so the header chip counts the same rows the list shows. */
  | { kind: "working_agents" };

export interface IssueTableFacetsRequest {
  query: IssueTableQuerySpec;
  facets: IssueTableFacetSpec[];
  /** Existing callers default to true. Count-only UIs can skip the extra scan. */
  include_total?: boolean;
}

export interface IssueTableFacetValue {
  key: string;
  count: number;
}

export interface IssueTableFacet {
  kind: IssueTableFacetSpec["kind"];
  property_id?: string;
  values: IssueTableFacetValue[];
}

export interface IssueTableFacetsResponse {
  query_fingerprint: string;
  total: number;
  facets: IssueTableFacet[];
}

/** One agent running issue work inside a single issue surface. Projected from
 *  the `working_agents` facet, so the count is already narrowed by that
 *  surface's scope and every active filter. Name/avatar are resolved from the
 *  workspace agent directory, not carried here. */
export interface WorkingAgentSummary {
  id: string;
  running_task_count: number;
}

/** Per-category bucket in the issue list cache. The list's fetch sets `total` to the bucket's row count. */
export interface IssueStatusBucket {
  issues: Issue[];
  total: number;
}

/**
 * Frontend cache shape for the issue list. Data is bucketed by status
 * category. Assembled from one `api.listIssues` response by the query
 * functions in `issues/queries.ts`.
 */
export interface ListIssuesCache {
  /** Bucketed by status CATEGORY — see PAGINATED_CATEGORIES. (MUL-6243) */
  byStatus: Partial<Record<IssueStatusCategory, IssueStatusBucket>>;
}

export interface SearchIssueResult extends Issue {
  match_source: "title" | "description" | "comment";
  matched_snippet?: string;
  matched_description_snippet?: string;
  matched_comment_snippet?: string;
}

export interface SearchIssuesResponse {
  issues: SearchIssueResult[];
  /**
   * The comment search ran out of time, so these are title and description
   * matches only. Sent only to a request that set `allow_partial`.
   */
  comments_incomplete?: boolean;
}

export interface SearchProjectResult extends Project {
  match_source: "title" | "description";
  matched_snippet?: string;
}

export interface SearchProjectsResponse {
  projects: SearchProjectResult[];
}

// Local search index sync (MUL-7754): GET /api/search-index/manifest,
// GET /api/search-index/snapshot, POST /api/search-index/changes.

/** Issue as the local search index stores it: a search row without match fields. */
export interface SearchIndexIssue extends Issue {
  /** Sub-second `updated_at`, which server search breaks ranking ties with. */
  search_updated_at: string;
}

/** Project as the local index stores it. Issue and resource counts are not synced. */
export interface SearchIndexProject extends Project {
  search_updated_at: string;
}

export interface SearchIndexComment {
  id: string;
  issue_id: string;
  content: string;
  /** Sub-second RFC 3339 timestamp. */
  created_at: string;
}

export interface SearchIndexManifest {
  /** Opaque catch-up cursor for the snapshot the new copy starts from. */
  cursor: string;
  issue_count: number;
  comment_count: number;
  project_count: number;
  /** UTF-8 bytes of every title, description, and live comment. */
  text_bytes: number;
}

export interface SearchIndexSnapshotPage {
  issues: SearchIndexIssue[];
  comments: SearchIndexComment[];
  /** Every project, on the first page only. */
  projects: SearchIndexProject[];
  next_after_number: number;
  done: boolean;
}

export interface SearchIndexChanges {
  issues: SearchIndexIssue[];
  comments: SearchIndexComment[];
  projects: SearchIndexProject[];
  deleted: {
    issues: string[];
    comments: string[];
    projects: string[];
  };
  cursor: string;
  has_more: boolean;
}

export interface UpdateMeRequest {
  name?: string;
  avatar_url?: string;
  language?: string;
  /** Free-form self-description (max 2000 chars). Pass "" to clear. */
  profile_description?: string;
  /** IANA tz to pin; "" clears back to browser-tz; undefined leaves untouched. */
  timezone?: string;
  /** Optional Git co-author display name; "" clears to null; undefined leaves untouched. */
  git_name?: string;
  /** Optional Git co-author email; "" clears to null; undefined leaves untouched. */
  git_email?: string;
}

export interface CreateMemberRequest {
  email: string;
  role?: MemberRole;
  /** Required for a guest: the projects it can access. */
  project_ids?: string[];
}

export type ProvisionableMemberRole = "member" | "admin";

export interface ProvisionMemberEntry {
  email: string;
  name?: string;
  role: ProvisionableMemberRole;
}

export interface ProvisionMembersRequest {
  entries: ProvisionMemberEntry[];
}

export type ProvisionMemberStatus =
  | "created"
  | "added"
  | "already_member"
  | "duplicate"
  | "invalid"
  | "failed";

export interface ProvisionMemberResult {
  email: string;
  role?: MemberRole;
  status: ProvisionMemberStatus;
  user_id?: string;
  member_id?: string;
  error?: string;
}

export interface ProvisionMembersResponse {
  summary: {
    total: number;
    created: number;
    added: number;
    already_member: number;
    duplicate: number;
    invalid: number;
    failed: number;
  };
  results: ProvisionMemberResult[];
}

export interface UpdateMemberRequest {
  role: MemberRole;
  /** Required when the member becomes a guest. */
  project_ids?: string[];
}

// Personal Access Tokens
export type PersonalAccessTokenScope = "full" | "mcp:read" | "mcp:write";

export interface PersonalAccessToken {
  id: string;
  name: string;
  token_prefix: string;
  scopes?: PersonalAccessTokenScope[];
  workspace_id?: string | null;
  workspace_slug?: string | null;
  workspace_name?: string | null;
  expires_at: string | null;
  last_used_at: string | null;
  created_at: string;
}

export interface CreatePersonalAccessTokenRequest {
  name: string;
  expires_in_days?: number;
  scopes?: PersonalAccessTokenScope[];
  workspace_id?: string | null;
}

export interface CreatePersonalAccessTokenResponse extends PersonalAccessToken {
  token: string;
}

// Public MCP OAuth 2.1
export interface McpOAuthClientInfo {
  client_id: string;
  client_name: string;
  client_uri: string;
  redirect_uri: string;
  redirect_host: string;
  locked_workspace_slug: string;
  requested_scopes: PersonalAccessTokenScope[];
}

export interface AuthorizeMcpOAuthRequest {
  client_id: string;
  redirect_uri: string;
  code_challenge: string;
  code_challenge_method: string;
  state?: string;
  workspace_id: string;
  access: "rw" | "ro";
  resource?: string;
}

export interface AuthorizeMcpOAuthResponse {
  redirect_to: string;
}

export interface McpOAuthGrant {
  id: string;
  client_id: string;
  client_name: string;
  workspace_id: string;
  workspace_name: string;
  workspace_slug: string;
  scopes: PersonalAccessTokenScope[];
  last_used_at: string | null;
  created_at: string;
}

export type McpCallActionKind = "read" | "write";
export type McpCallStatus = "ok" | "error" | "denied";

export interface McpCallLog {
  id: string;
  workspace_id?: string | null;
  user_id: string;
  user_name?: string;
  auth_type: "pat" | "oauth" | string;
  token_id?: string | null;
  grant_id?: string | null;
  token_name: string;
  token_prefix: string;
  client_name: string;
  tool_name: string;
  action_kind: McpCallActionKind;
  status: McpCallStatus;
  error_message?: string;
  duration_ms: number;
  target_type?: string;
  target_id?: string;
  issue_id?: string | null;
  issue_identifier?: string;
  summary?: string;
  idempotency_key?: string;
  created_at: string;
}

export interface ListMcpCallLogsParams {
  scope?: "me" | "workspace";
  action?: "all" | "read" | "write";
  status?: "all" | "ok" | "failed" | "error" | "denied";
  client?: string;
  comment_id?: string;
  before?: string;
  include_clients?: boolean;
  limit?: number;
}

export interface ListMcpCallLogsResponse {
  logs: McpCallLog[];
  clients: string[];
  has_more: boolean;
  next_cursor?: string;
  can_view_workspace?: boolean;
}

// Pagination
export interface PaginationParams {
  limit?: number;
  offset?: number;
}
