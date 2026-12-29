"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useFeatureEnabled } from "@multica/core/config";
import { PLUGINS_V1_FLAG } from "@multica/core/feature-flags";
import { useCurrentWorkspace } from "@multica/core/paths";
import { pluginInstallationsOptions } from "@multica/core/plugins";
import type { PluginInstallation, PluginSurface } from "@multica/core/types";
import { useT } from "../i18n";
import { isDesktopShell } from "../platform/local-directory";
import { PluginSurfaceFrame } from "./plugin-surface-frame";

export interface PluginPageTarget {
  installation: PluginInstallation;
  surface: PluginSurface;
}

/** Empty `platforms` means "anywhere"; a declared list is a filter. */
function supportsPlatform(surface: PluginSurface, platform: "web" | "desktop"): boolean {
  const platforms = surface.platforms ?? [];
  return platforms.length === 0 || platforms.includes(platform);
}

/** Collects enabled `page` surfaces from enabled installations, in install order. */
export function collectPluginPageTargets(
  installations: readonly PluginInstallation[],
  platform: "web" | "desktop",
): PluginPageTarget[] {
  const targets: PluginPageTarget[] = [];
  for (const installation of installations) {
    // Explicit === true: a backend that omits the field must read as off.
    if (installation.enabled !== true) continue;
    for (const surface of installation.surfaces ?? []) {
      if (surface.type === "page" && supportsPlatform(surface, platform)) {
        targets.push({ installation, surface });
      }
    }
  }
  return targets;
}

/** Resolves one enabled `page` surface by its plugin key and surface key. */
export function pluginPageTargetFor(
  installations: readonly PluginInstallation[],
  pluginKey: string,
  surfaceKey: string,
  platform: "web" | "desktop",
): PluginPageTarget | null {
  return collectPluginPageTargets(installations, platform).find(
    (target) => target.installation.plugin_key === pluginKey && target.surface.key === surfaceKey,
  ) ?? null;
}

/**
 * Shared hook behind both the sidebar's plugin group and the full-page route.
 * The client filter is presentation; the launch API still refuses disabled
 * installations and surfaces.
 */
export function usePluginPageTargets(): PluginPageTarget[] {
  const pluginsEnabled = useFeatureEnabled(PLUGINS_V1_FLAG, false);
  const wsId = useCurrentWorkspace()?.id ?? "";
  const platform = isDesktopShell() ? "desktop" : "web";
  const { data } = useQuery({
    ...pluginInstallationsOptions(wsId),
    enabled: pluginsEnabled && wsId.length > 0,
  });
  return useMemo(
    () => (pluginsEnabled ? collectPluginPageTargets(data?.plugins ?? [], platform) : []),
    [data, pluginsEnabled, platform],
  );
}

interface PluginPageSurfaceProps {
  wsId: string;
  pluginKey: string;
  surfaceKey: string;
}

/**
 * Workspace main content for one `page` surface.
 *
 * The iframe is the same trusted wrapper + opaque nested guest as every other
 * plugin surface (see PluginSurfaceFrame / buildSurfaceFrameDocument); only its
 * sizing differs so a page fills the content area instead of a panel box.
 */
export function PluginPageSurface({ wsId, pluginKey, surfaceKey }: PluginPageSurfaceProps) {
  const { t } = useT("issues");
  const pluginsEnabled = useFeatureEnabled(PLUGINS_V1_FLAG, false);
  const platform = isDesktopShell() ? "desktop" : "web";
  const { data } = useQuery({
    ...pluginInstallationsOptions(wsId),
    enabled: pluginsEnabled && wsId.length > 0,
  });
  const target = useMemo(
    () => pluginsEnabled
      ? pluginPageTargetFor(data?.plugins ?? [], pluginKey, surfaceKey, platform)
      : null,
    [data, pluginsEnabled, pluginKey, surfaceKey, platform],
  );

  if (!target) {
    return (
      <div className="flex h-full min-h-0 items-center justify-center p-4 text-caption text-muted-foreground">
        {t(($) => $.plugins.surface_unavailable, { name: `${pluginKey}/${surfaceKey}` })}
      </div>
    );
  }

  return (
    <div className="h-full min-h-0 w-full">
      <PluginSurfaceFrame
        wsId={wsId}
        installation={target.installation}
        surface={target.surface}
        // PluginSurfaceFrame sizes its iframe from ui.resize; a page surface
        // always fills the workspace content area instead, so the inline
        // height is overridden while keeping the exact same bridge and CSP.
        className="h-full rounded-none border-0 [&>iframe]:!h-full"
      />
    </div>
  );
}
