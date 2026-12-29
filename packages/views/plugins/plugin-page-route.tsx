"use client";

import { useCurrentWorkspace } from "@multica/core/paths";
import { PluginPageSurface } from "./plugin-page-surface";

/**
 * Shared workspace main-content body for `/plugins/{key}/{surface}` on web and
 * desktop. Both platform route files pass their own decoded params; the
 * workspace layout owns `setCurrentWorkspace` on both platforms.
 */
export function PluginPageRoute({
  pluginKey,
  surfaceKey,
}: {
  pluginKey: string;
  surfaceKey: string;
}) {
  const wsId = useCurrentWorkspace()?.id ?? "";
  return (
    <div className="flex h-full min-h-0 flex-col">
      <PluginPageSurface wsId={wsId} pluginKey={pluginKey} surfaceKey={surfaceKey} />
    </div>
  );
}
