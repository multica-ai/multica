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
// capabilities (starting with the dual-pane Project workbench), evaluated on
// the server and returned on Workspace.feature_flags.
export const MULTICA_V1_FLAG = "multica_v1";
// The bulk API address (MUL-12261): whether this workspace uses `bulk_api_url`
// from /api/config. Workspace-scoped, returned on Workspace.feature_flags.
export const BULK_API_ROUTE_FLAG = "bulk_api_route";
