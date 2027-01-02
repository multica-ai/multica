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
// capabilities (layout, inbox, automation, and tour), evaluated on the server
// and returned on Workspace.feature_flags.
export const MULTICA_V1_FLAG = "multica_v1";
// Omission preserves the legacy trial. An explicit false rolls back one surface.
export const NEW_LAYOUT_FLAG = "new_layout";
export const NEW_INBOX_FLAG = "new_inbox";
// Not a release flag any more (MUL-12655): every current server returns it as
// true on Workspace.feature_flags. Servers up to v0.19.1 return false unless
// their operator turned it on, and older ones leave it out.
export const NEW_PROJECT_FLAG = "new_project";
// Minimal runtime brief (MUL-12567): whether this deployment offers the
// per-agent switch that shortens the runtime brief of issue runs. A missing
// key reads as off. The server enforces the same flag when it hands a run to
// the daemon, so hiding the switch is not what keeps the setting off.
export const MINIMAL_RUNTIME_BRIEF_FLAG = "minimal_runtime_brief";

/**
 * Whether the server supports the new Projects in this workspace. Clients also
 * connect to self-hosted servers that have not been upgraded: up to v0.19.1
 * those answer 403 to project chat, check-in and Lead Agent requests unless
 * `new_project` or `multica_v1` is on, so without this check their project
 * pages would only show errors. Says nothing about the `multica_v1` layout.
 */
export function isProjectWorkbenchEnabled(
  workspace?: { feature_flags?: Record<string, boolean> | null } | null,
): boolean {
  const flags = workspace?.feature_flags;
  return flags?.[NEW_PROJECT_FLAG] === true || flags?.[MULTICA_V1_FLAG] === true;
}
