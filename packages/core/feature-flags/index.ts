/**
 * Public surface for @multica/core/feature-flags.
 *
 * Keep this list minimal — every new export becomes a contract we have to
 * preserve across the monorepo. Add to it only when a real caller appears.
 */

export {
  BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG,
  COMPOSIO_MCP_APPS_FLAG,
  DASHBOARD_HISTORY_365D_FLAG,
  MINIMAL_RUNTIME_BRIEF_FLAG,
  MULTICA_V1_FLAG,
  NEW_INBOX_FLAG,
  NEW_LAYOUT_FLAG,
  NEW_PROJECT_FLAG,
  PLUGINS_V1_FLAG,
  SKILL_MEMBER_ACCESS_FLAG,
  WORKSPACE_GUESTS_FLAG,
  isProjectWorkbenchEnabled,
} from "./keys";
