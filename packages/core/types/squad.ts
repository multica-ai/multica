import type { IssueMetadata } from "./issue";
export type SquadMemberType = "agent" | "member";

export type SquadActivityOutcome = "action" | "no_action" | "failed";

/**
 * How work moves between squad members. "leader" (the default) routes every
 * member reply back through the leader; "direct" lets a member hand the issue
 * to the next member, with fixed guardrails sending it back to the leader.
 */
export type SquadHandoffMode = "leader" | "direct";

/** Fixed guardrails of the direct mode; mirrors the server constants. */
export const SQUAD_HANDOFF_ROUND_LIMIT = 3;
export const SQUAD_HANDOFF_DAILY_LIMIT = 20;

export interface SquadMemberPreview {
  member_type: SquadMemberType;
  member_id: string;
  role: string;
}

export interface Squad {
  id: string;
  workspace_id: string;
  name: string;
  description: string;
  instructions: string;
  avatar_url: string | null;
  leader_id: string;
  creator_id: string;
  created_at: string;
  updated_at: string;
  archived_at: string | null;
  archived_by: string | null;
  member_count?: number;
  member_preview?: SquadMemberPreview[];
  handoff_mode?: SquadHandoffMode;
  /** Custom key-value pairs for filtering and grouping. Absent on older servers. */
  metadata?: IssueMetadata;
}

export interface SquadMember {
  id: string;
  squad_id: string;
  member_type: SquadMemberType;
  member_id: string;
  role: string;
  created_at: string;
}

export interface SquadActivityLog {
  id: string;
  squad_id: string;
  issue_id: string;
  trigger_comment_id: string | null;
  leader_id: string;
  outcome: SquadActivityOutcome;
  details: unknown;
  created_at: string;
}

export interface CreateSquadRequest {
  name: string;
  description?: string;
  instructions?: string;
  handoff_mode?: SquadHandoffMode;
  leader_id: string;
  avatar_url?: string;
}

export interface UpdateSquadRequest {
  name?: string;
  description?: string;
  instructions?: string;
  leader_id?: string;
  avatar_url?: string;
  handoff_mode?: SquadHandoffMode;
}

export interface AddSquadMemberRequest {
  member_type: SquadMemberType;
  member_id: string;
  role?: string;
}

export interface RemoveSquadMemberRequest {
  member_type: SquadMemberType;
  member_id: string;
}

export interface UpdateSquadMemberRoleRequest {
  member_type: SquadMemberType;
  member_id: string;
  role: string;
}

export interface CreateSquadActivityLogRequest {
  squad_id: string;
  issue_id: string;
  trigger_comment_id?: string;
  outcome: SquadActivityOutcome;
  details?: unknown;
}

// SquadMemberStatus mirrors the five-way bucket the back-end derives in
// handler/squad.go::deriveSquadMemberStatus. Kept as a string union here
// (rather than re-derived from snapshot data) so the squad page can render
// the freshest server-side judgement without re-fetching the agent
// snapshot / runtime list. `archived` wins over every runtime/task signal.
export type SquadMemberStatusValue =
  | "working"
  | "idle"
  | "offline"
  | "unstable"
  | "archived";

export interface SquadActiveIssueBrief {
  issue_id: string;
  identifier: string;
  title: string;
  issue_status: string;
}

export interface SquadMemberStatus {
  member_type: SquadMemberType;
  member_id: string;
  // Human members are returned with status === null so the UI can render
  // them in the same list without showing a status pill (v1 has no
  // presence signal for humans).
  status: SquadMemberStatusValue | null;
  active_issues: SquadActiveIssueBrief[];
  last_active_at: string | null;
}

export interface SquadMemberStatusListResponse {
  members: SquadMemberStatus[];
}

/** The squad context one agent receives on an issue assigned to the squad. */
export interface SquadBrief {
  member_type: SquadMemberType;
  member_id: string;
  is_leader: boolean;
  brief: string;
}

export interface SquadBriefsResponse {
  handoff_mode: SquadHandoffMode;
  briefs: SquadBrief[];
}

export interface SquadExportSummary {
  id: string;
  name: string;
  description: string;
  handoff_mode: SquadHandoffMode;
}

export interface SquadExportMember {
  key: string;
  member_type: SquadMemberType;
  member_id: string;
  name: string;
  role: string;
  is_leader: boolean;
  is_archived: boolean;
  accessible: boolean;
  skill_ids: string[];
}

export interface SquadExportSkill {
  id: string;
  name: string;
  description: string;
  origin_type: string;
  source_url: string;
  agent_ids: string[];
}

export interface SquadExportPreview {
  squad: SquadExportSummary;
  members: SquadExportMember[];
  skills: SquadExportSkill[];
}

export interface ExportSquadRequest {
  include_member_keys?: string[];
  include_skill_ids?: string[];
}

export interface ExportSquadResult {
  blob: Blob;
  filename: string;
}
