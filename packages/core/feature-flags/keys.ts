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
// Projects workbench support. Not a rollout: every server that has the
// workbench publishes this as true on Workspace.feature_flags, whatever
// `multica_v1` says. A missing or false key means a server that predates it
// (or still gates it), or a guest, who gets no workspace flags. Both keep the
// classic project page.
export const NEW_PROJECT_FLAG = "new_project";

/**
 * Whether to show the Projects workbench for a workspace. `multica_v1` also
 * counts, for servers that turned the workbench on through it before
 * `new_project` existed. Never folds into `multica_v1` layout checks.
 */
export function isProjectWorkbenchEnabled(
  workspace?: { feature_flags?: Record<string, boolean> | null } | null,
): boolean {
  const flags = workspace?.feature_flags;
  return flags?.[NEW_PROJECT_FLAG] === true || flags?.[MULTICA_V1_FLAG] === true;
}
