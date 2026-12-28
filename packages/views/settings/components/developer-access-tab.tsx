"use client";

import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { useT } from "../../i18n";
import { useNavigation } from "../../navigation";
import { MulticaMcpTab } from "./multica-mcp-tab";
import { SettingsTab, SettingsViewTabs } from "./settings-layout";
import {
  resolveDeveloperAccessView,
  visibleDeveloperAccessViews,
  type DeveloperAccessView,
} from "./settings-navigation";
import { TokensTab } from "./tokens-tab";

export type { DeveloperAccessView };

/**
 * Flat segmented view uniting personal external access credentials:
 * Multica MCP client setup, MCP activity logs (when confirmed as a non-guest
 * workspace member), and personal API tokens — with zero nested tab bars.
 */
export function DeveloperAccessTab() {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const { role } = useCurrentMember(workspace?.id ?? "");
  const navigation = useNavigation();
  const hasWorkspace = Boolean(workspace);
  const allowedViews = visibleDeveloperAccessViews(role, hasWorkspace);
  const view = resolveDeveloperAccessView(navigation.searchParams, {
    role,
    hasWorkspace,
  });

  const setView = (next: DeveloperAccessView) => {
    if (!allowedViews.includes(next)) return;
    const params = new URLSearchParams(navigation.searchParams);
    params.set("tab", "access");
    params.delete("section");
    if (next !== "logs") params.delete("comment");
    if (next === allowedViews[0]) params.delete("view");
    else params.set("view", next);
    navigation.replace(`${navigation.pathname}?${params.toString()}`);
  };

  const items: { value: DeveloperAccessView; label: string }[] = allowedViews.map(
    (value) => ({
      value,
      label:
        value === "mcp"
          ? t(($) => $.access.tabs.mcp)
          : value === "logs"
            ? t(($) => $.multica_mcp.views.logs)
            : t(($) => $.access.tabs.tokens),
    }),
  );

  return (
    <SettingsTab title={t(($) => $.page.tabs.access)}>
      <div className="space-y-6">
        {items.length > 1 ? (
          <SettingsViewTabs<DeveloperAccessView>
            label={t(($) => $.page.tabs.access)}
            value={view}
            onChange={setView}
            items={items}
          />
        ) : null}
        {view === "tokens" ? (
          <TokensTab embedded />
        ) : (
          <MulticaMcpTab embeddedView={view === "logs" ? "logs" : "connect"} />
        )}
      </div>
    </SettingsTab>
  );
}
