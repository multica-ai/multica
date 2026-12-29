/**
 * URL helper for plugin `page` surfaces: `/{slug}/plugins/{pluginKey}/{surfaceKey}`.
 *
 * Kept in its own module so the workspace path builder and the reserved slug
 * list stay untouched for plugins that are still behind PLUGINS_V1_FLAG.
 */
export const PLUGIN_PAGE_ROUTE_SEGMENT = "plugins";

export function pluginPagePath(slug: string, pluginKey: string, surfaceKey: string): string {
  const encode = (value: string) => encodeURIComponent(value);
  return `/${encode(slug)}/${PLUGIN_PAGE_ROUTE_SEGMENT}/${encode(pluginKey)}/${encode(surfaceKey)}`;
}
