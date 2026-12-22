"use client";

import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { labelListOptions } from "@multica/core/labels";
import { propertyUsageListOptions } from "@multica/core/properties";
import { useT } from "../../i18n";
import { LabelManager } from "../../labels/label-manager";
import { useNavigation } from "../../navigation";
import { PropertiesTab } from "./properties-tab";
import { SettingsTab, SettingsViewTabs } from "./settings-layout";
import { resolveSettingsLocation } from "./settings-navigation";

export type TaxonomyView = "issue" | "skill" | "properties";

function resolveTaxonomyView(searchParams: URLSearchParams): TaxonomyView {
  const explicit = searchParams.get("view");
  if (explicit === "issue" || explicit === "skill" || explicit === "properties") {
    return explicit;
  }
  const scope = searchParams.get("scope");
  if (scope === "skill") return "skill";
  const location = resolveSettingsLocation(searchParams);
  if (location.section === "properties") return "properties";
  if (location.section === "skill") return "skill";
  return "issue";
}

/**
 * Flat 3-segment workspace catalog combining Issue labels, Skill labels, and
 * Custom properties in one surface (no nested tabs).
 */
export function TaxonomyTab() {
  const { t } = useT("settings");
  const wsId = useWorkspaceId();
  const navigation = useNavigation();
  const view = resolveTaxonomyView(navigation.searchParams);

  const { data: issueLabels } = useQuery(labelListOptions(wsId, "issue"));
  const { data: skillLabels } = useQuery(labelListOptions(wsId, "skill"));
  const { data: properties } = useQuery(propertyUsageListOptions(wsId));
  const activePropertiesCount = properties?.filter((p) => !p.archived).length;

  const setView = (next: TaxonomyView) => {
    const params = new URLSearchParams(navigation.searchParams);
    params.set("tab", "taxonomy");
    params.delete("section");
    params.delete("scope");
    if (next === "issue") params.delete("view");
    else params.set("view", next);
    navigation.replace(`${navigation.pathname}?${params.toString()}`);
  };

  return (
    <SettingsTab title={t(($) => $.page.tabs.taxonomy)}>
      <div className="space-y-5">
        <SettingsViewTabs<TaxonomyView>
          label={t(($) => $.page.tabs.taxonomy)}
          value={view}
          onChange={setView}
          items={[
            {
              value: "issue",
              label: t(($) => $.taxonomy.tabs.issue_labels),
              count: issueLabels?.length,
            },
            {
              value: "skill",
              label: t(($) => $.taxonomy.tabs.skill_labels),
              count: skillLabels?.length,
            },
            {
              value: "properties",
              label: t(($) => $.taxonomy.tabs.properties),
              count: activePropertiesCount,
            },
          ]}
        />
        {view === "properties" ? (
          <PropertiesTab embedded />
        ) : (
          <LabelManager key={view} scope={view} />
        )}
      </div>
    </SettingsTab>
  );
}
