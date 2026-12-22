"use client";

import { useCurrentWorkspace } from "@multica/core/paths";
import { useT } from "../../i18n";
import { useNavigation } from "../../navigation";
import { MulticaMcpTab } from "./multica-mcp-tab";
import { SettingsTab, SettingsViewTabs } from "./settings-layout";
import { resolveSettingsLocation } from "./settings-navigation";
import { TokensTab } from "./tokens-tab";

export type DeveloperAccessView = "mcp" | "logs" | "tokens";

function resolveDeveloperAccessView(
  searchParams: URLSearchParams,
  hasWorkspace: boolean,
): DeveloperAccessView {
  const explicit = searchParams.get("view");
  if (explicit === "tokens") return "tokens";
  if (explicit === "logs" && hasWorkspace) return "logs";
  if (explicit === "mcp") return "mcp";
  const location = resolveSettingsLocation(searchParams);
  if (location.section === "tokens") return "tokens";
  return "mcp";
}

/**
 * Flat segmented view uniting personal external access credentials:
 * Multica MCP client setup, MCP activity logs (when inside a workspace), and
 * personal API tokens — with zero nested tab bars.
 */
export function DeveloperAccessTab() {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const navigation = useNavigation();
  const view = resolveDeveloperAccessView(navigation.searchParams, Boolean(workspace));

  const setView = (next: DeveloperAccessView) => {
    const params = new URLSearchParams(navigation.searchParams);
    params.set("tab", "access");
    params.delete("section");
    if (next !== "logs") params.delete("comment");
    if (next === "mcp") params.delete("view");
    else params.set("view", next);
    navigation.replace(`${navigation.pathname}?${params.toString()}`);
  };

  const items: { value: DeveloperAccessView; label: string }[] = [
    { value: "mcp", label: t(($) => $.access.tabs.mcp) },
    ...(workspace ? [{ value: "logs" as const, label: t(($) => $.multica_mcp.views.logs) }] : []),
    { value: "tokens", label: t(($) => $.access.tabs.tokens) },
  ];

  return (
    <SettingsTab title={t(($) => $.page.tabs.access)}>
      <div className="space-y-6">
        <SettingsViewTabs<DeveloperAccessView>
          label={t(($) => $.page.tabs.access)}
          value={view}
          onChange={setView}
          items={items}
        />
        {view === "tokens" ? (
          <TokensTab embedded />
        ) : (
          <MulticaMcpTab embeddedView={view === "logs" ? "logs" : "connect"} />
        )}
      </div>
    </SettingsTab>
  );
}
