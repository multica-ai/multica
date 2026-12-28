"use client";

import { Plug } from "@multica/ui/icons";
import { pluginPagePath, useWorkspaceSlug } from "@multica/core/paths";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { AppLink, useNavigation } from "../navigation";
import { usePluginPageTargets } from "./plugin-page-surface";

/**
 * The 「插件」 sidebar group: one entry per enabled `page` surface of an
 * enabled installation, filtered to the current platform. Mounted by the
 * shared V1 sidebar so web and desktop navigate identically.
 */
export function PluginPageSidebarSection() {
  const { t } = useT("settings");
  const { pathname } = useNavigation();
  const slug = useWorkspaceSlug();
  const targets = usePluginPageTargets();

  if (!slug || targets.length === 0) return null;
  const label = t(($) => $.plugins.title);

  return (
    <section className="mt-4 shrink-0" aria-label={label}>
      <div className="mb-0.5 flex h-5 items-center px-2 text-micro font-medium text-faint-foreground">
        {label}
      </div>
      <ul className="space-y-px">
        {targets.map(({ installation, surface }) => {
          const href = pluginPagePath(slug, installation.plugin_key, surface.key);
          const active = pathname === href;
          return (
            <li key={`${installation.id}:${surface.key}`}>
              <AppLink
                href={href}
                data-mc="nav-item"
                aria-current={active ? "page" : undefined}
                className={cn(
                  "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                  active
                    ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                    : "text-sidebar-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
                )}
              >
                <span className="flex size-4 shrink-0 items-center justify-center">
                  <Plug
                    aria-hidden="true"
                    className={cn("size-[15px] shrink-0", active ? "text-foreground" : "text-muted-foreground")}
                  />
                </span>
                <span className="min-w-0 flex-1 truncate">{surface.name}</span>
              </AppLink>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
