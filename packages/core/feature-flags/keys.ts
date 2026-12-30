export const COMPOSIO_MCP_APPS_FLAG = "composio_mcp_apps";
export const PLUGINS_V1_FLAG = "plugins_v1";
export const BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG =
  "billing_workspace_subscriptions";
// Guests (MUL-9420): free, seatless members limited to shared projects. Not a
// flag of its own: the server reports whether this deployment offers adding
// guests (always on self-host; on Cloud once billing launches), and the plan
// then decides through the "guests" paid feature.
export const WORKSPACE_GUESTS_FLAG = "workspace_guests";
// The 365-day range on the workspace dashboard (MUL-9490). Servers that
// support it publish it on by default; a missing key reads as off, so the
// range is never offered to a server that predates it.
export const DASHBOARD_HISTORY_365D_FLAG = "dashboard_history_365d";
// Skill visibility (MUL-6205): whether this deployment offers limiting who
// can view a skill. A missing key reads as off; an existing member list stays
// reducible either way, and the plan then decides through the
// "skill_access_members" paid feature.
export const SKILL_MEMBER_ACCESS_FLAG = "skill_member_access";
// Multica 1.0 (MUL-11612): workspace-scoped rollout flag shared across 1.0
// capabilities (layout, inbox, automation, tour, and Project workbench),
// evaluated on the server and returned on Workspace.feature_flags.
export const MULTICA_V1_FLAG = "multica_v1";
// Standalone Projects workbench rollout (MUL-12443): workspace-scoped flag
// enabling only the new Projects workbench while preserving classic layout,
// inbox, automation, onboarding, and ordinary chat. Evaluated on the server
// and returned on Workspace.feature_flags independently of `multica_v1`.
export const NEW_PROJECT_FLAG = "new_project";
// Minimal runtime brief (MUL-12567): whether this deployment offers the
// per-agent switch that shortens the runtime brief of issue runs. A missing
// key reads as off. The server enforces the same flag when it hands a run to
// the daemon, so hiding the switch is not what keeps the setting off.
export const MINIMAL_RUNTIME_BRIEF_FLAG = "minimal_runtime_brief";

/**
 * Shared client check for whether the new Projects workbench capability is
 * enabled for a workspace (`new_project` standalone OR `multica_v1` full
 * rollout). Never folds into `multica_v1` layout checks.
 */
export function isProjectWorkbenchEnabled(
  workspace?: { feature_flags?: Record<string, boolean> | null } | null,
): boolean {
  const flags = workspace?.feature_flags;
  return flags?.[NEW_PROJECT_FLAG] === true || flags?.[MULTICA_V1_FLAG] === true;
}
