export { AppRail } from "./app-rail";
export { RAIL_ICON_BUTTON_CLASS } from "./rail-styles";
export { AppBottomBar } from "./bottom-bar";
export { AppShellProvider, useAppShell } from "./app-shell-context";
export { CompactNavSheet } from "./compact-nav-sheet";
export { ShellRouteDataPrefetch } from "./route-data-prefetch";
export { NavPreviewSwitcher } from "./nav-preview-switcher";
export { PreviewRail } from "./preview-rail";
export { FUSED_CARD_CLASS } from "./rail-styles";
export { SpacePanel } from "./space-panel";
export { KeptRowsRelease } from "./panels/work-panel";
export { V1DocsTreeColumn, useV1DocsTreeVisible } from "./v1-docs-tree-column";
export { V1CompactNavSheet, V1Sidebar } from "./v1-sidebar";
export {
  CollectionCreateButton,
  CollectionDisplayButton,
  CollectionFilterButton,
  CollectionPageHeader,
  CollectionPageState,
  CollectionResetButton,
  CollectionScopeItems,
  CollectionSearch,
  type CollectionScopeOption,
} from "./collection-page";
export {
  OBJECT_PAGE_BODY,
  ObjectIconMark,
  ObjectIdentity,
  ObjectPage,
  ObjectPanelSection,
  ObjectProperty,
  ObjectSection,
  ObjectSectionAction,
  ObjectSectionCard,
} from "./object-page";
export { ROUTE_ICON_COMPONENTS, routeIconForPath } from "./route-icon-components";
export {
  useTabPresentation,
  ResourceLeadingVisual,
} from "./tab-presentation";
export type { TabPresentationResult } from "./tab-presentation";
export { DashboardGuard } from "./dashboard-guard";
export { AppShellCard, DashboardLayout } from "./dashboard-layout";
export { useDashboardGuard } from "./use-dashboard-guard";
export { AppShellCanvasSkeleton, AppShellSkeleton } from "./workspace-loader";
export { WorkspacePresencePrefetch } from "./workspace-presence-prefetch";
export { GlobalShortcuts } from "./global-shortcuts";
export { PreferenceSaveFailureToast } from "./preference-save-failure-toast";
export { NewIssueButton, SearchButton, openCreateIssueForPath } from "./global-actions";
export { NavigationProgress } from "./navigation-progress";
