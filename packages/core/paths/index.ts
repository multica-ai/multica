export {
  paths,
  isGlobalPath,
  isMyAgentsSearch,
  issueRouteRef,
  AGENT_FOCUS_CONVERSATION_STARTERS,
} from "./paths";
export type { IssueRouteRef, WorkspacePaths } from "./paths";
export { RESERVED_SLUGS, isReservedSlug } from "./reserved-slugs";
export {
  WORKSPACE_PAGES,
  DEFAULT_ROUTE_ICON_NAME,
  resolveRouteIconName,
  pageForSegment,
} from "./route-icons";
export type {
  RouteIconName,
  NavLabelKey,
  WorkspacePageKey,
  WorkspacePage,
} from "./route-icons";
export { RAIL_SPACES, spaceForPath } from "./spaces";
export type { AppSpaceId, RailSpaceId } from "./spaces";
export {
  parseTabSubject,
  tabSubjectKey,
} from "./tab-subject";
export type { TabSubject, TabActorType } from "./tab-subject";
export {
  resolveTabPresentation,
  DEFAULT_TAB_VISUAL,
} from "./tab-presentation";
export type {
  TabVisual,
  TabTitleSpec,
  TabPresentation,
  TabEntityData,
  TabLabelKey,
} from "./tab-presentation";
export { resolvePostAuthDestination, useHasOnboarded } from "./resolve";
export {
  WorkspaceSlugProvider,
  useWorkspaceSlug,
  useRequiredWorkspaceSlug,
  useCurrentWorkspace,
  useWorkspaceFeatureEnabled,
  useWorkspacePaths,
} from "./hooks";

export { isKnownWorkspacePath, workspaceSlugForPath } from "./workspace-slugs";
export { PLUGIN_PAGE_ROUTE_SEGMENT, pluginPagePath } from "./plugin-page";
