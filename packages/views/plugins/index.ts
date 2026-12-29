export { PluginPanelSection } from "./plugin-panel-section";
export { PluginSurfaceFrame } from "./plugin-surface-frame";
export { PluginPageRoute } from "./plugin-page-route";
export { PluginPageSidebarSection } from "./plugin-page-sidebar-section";
export {
  PluginPageSurface,
  collectPluginPageTargets,
  pluginPageTargetFor,
  usePluginPageTargets,
} from "./plugin-page-surface";
export { buildSurfaceFrameDocument } from "./surface-document";
export {
  PluginHookMenuItems,
  collectManualHookActions,
  pluginHookActionKey,
  usePluginHookActions,
  useRunPluginHook,
} from "./plugin-hook-actions";
export type { PluginHookAction } from "./plugin-hook-actions";
export {
  PluginModalMenuItems,
  PluginModalSurface,
  collectModalSurfaces,
  pluginModalKey,
  usePluginModalSurfaces,
} from "./plugin-modal-surface";
export type { PluginModalTarget } from "./plugin-modal-surface";
export { PluginHookActivity, PluginScheduleActivity, summarizeInvocations } from "./plugin-hook-activity";
export { PluginMCPApproval, mcpHooks, initialSelection } from "./plugin-mcp-approval";
