// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { SettingsSearchIndexEntry } from "../settings/components/use-settings-search-index";
import type { VisibleSettingsTab } from "../settings/components/use-settings-tabs";
import {
  MAX_SETTINGS_RESULTS,
  rankSettingsForPalette,
  settingRowValue,
} from "./use-settings-search";

const DummyIcon = () => null;

function makeTab(
  value: string,
  label: string,
  scopeKey: VisibleSettingsTab["scopeKey"] = "workspace",
): VisibleSettingsTab {
  const scopeNavLabel =
    scopeKey === "personal"
      ? "Personal"
      : scopeKey === "device"
        ? "This device"
        : "Workspace";
  return {
    value,
    label,
    icon: DummyIcon,
    scopeKey,
    scopeLabel: scopeKey === "workspace" ? "Acme" : scopeNavLabel,
    scopeNavLabel,
  };
}

const tabs = new Map<string, VisibleSettingsTab>([
  ["profile", makeTab("profile", "Profile", "personal")],
  ["preferences", makeTab("preferences", "Preferences", "personal")],
  ["shortcuts", makeTab("shortcuts", "Shortcuts", "personal")],
  ["code", makeTab("code", "Code", "workspace")],
  ["channels", makeTab("channels", "Messaging", "workspace")],
]);

const entries: SettingsSearchIndexEntry[] = [
  { tab: "profile", title: "Profile" },
  { tab: "preferences", title: "Preferences" },
  { tab: "shortcuts", title: "快捷键" },
  { tab: "code", title: "Code" },
  { tab: "profile", anchor: "git-identity", title: "Git identity" },
  {
    tab: "preferences",
    anchor: "issue-opening",
    title: "Opening issues",
    description: "Choose where issues open when clicked.",
  },
  {
    tab: "preferences",
    anchor: "issue-opening",
    title: "Opening issues",
    description: "Full page · Side preview",
  },
  { tab: "code", anchor: "code-hosting", title: "Code hosting" },
  { tab: "code", anchor: "github", title: "GitHub" },
  { tab: "code", anchor: "agent-git-identity", title: "Agent Git identity" },
  { tab: "code", anchor: "pr-linking", title: "Pull requests & issues", description: "Connect Git repositories." },
  { tab: "channels", integration: "slack", title: "Slack" },
  { tab: "hidden", title: "Plugins" },
];

describe("rankSettingsForPalette", () => {
  it("returns nothing for empty or blank queries", () => {
    expect(rankSettingsForPalette(entries, tabs, "")).toEqual([]);
    expect(rankSettingsForPalette(entries, tabs, "   ")).toEqual([]);
  });

  it("ranks exact > prefix > word-prefix > description and prefers page-level on ties", () => {
    const codeHits = rankSettingsForPalette(entries, tabs, "code");
    expect(codeHits.map((h) => h.item.entry.title)).toEqual([
      "Code",
      "Code hosting",
    ]);
    expect(codeHits[0]!.score).toBe(100);
    expect(codeHits[1]!.score).toBe(80);

    const gitHits = rankSettingsForPalette(entries, tabs, "git");
    expect(gitHits.map((h) => h.item.entry.title)).toEqual([
      "Git identity",
      "GitHub",
      "Agent Git identity",
      "Pull requests & issues",
    ]);
    expect(gitHits[0]!.item.snippet).toBeUndefined();
    expect(gitHits[3]!.item.snippet).toContain("Git");
  });

  it("deduplicates entries sharing a location and preserves description-only hits with snippet", () => {
    const byTitle = rankSettingsForPalette(entries, tabs, "opening");
    expect(byTitle).toHaveLength(1);
    expect(byTitle[0]!.item.entry.anchor).toBe("issue-opening");
    expect(byTitle[0]!.item.snippet).toBeUndefined();

    const byOption = rankSettingsForPalette(entries, tabs, "side preview");
    expect(byOption).toHaveLength(1);
    expect(byOption[0]!.item.entry.anchor).toBe("issue-opening");
    expect(byOption[0]!.item.snippet).toContain("Side preview");
  });

  it("matches Chinese titles by pinyin and skips loose fuzzy hits", () => {
    const pinyinHits = rankSettingsForPalette(entries, tabs, "kuaijiejian");
    expect(pinyinHits.map((h) => h.item.entry.tab)).toEqual(["shortcuts"]);

    // "gh" is a fuzzy subsequence of "GitHub" but not a substring or pinyin match.
    expect(rankSettingsForPalette(entries, tabs, "gh")).toEqual([]);
  });

  it("drops entries whose tab is not in tabByValue and enforces the result cap", () => {
    expect(rankSettingsForPalette(entries, tabs, "plugins")).toEqual([]);

    const manyEntries: SettingsSearchIndexEntry[] = Array.from({ length: 10 }, (_, i) => ({
      tab: "code",
      anchor: `opt-${i}`,
      title: `Git option ${i}`,
    }));
    const capped = rankSettingsForPalette(manyEntries, tabs, "git");
    expect(capped).toHaveLength(MAX_SETTINGS_RESULTS);
  });
});

describe("settingRowValue", () => {
  it("builds distinct cmdk values for page, anchor, and integration entries", () => {
    expect(settingRowValue({ tab: "code" })).toBe("setting:code");
    expect(settingRowValue({ tab: "code", anchor: "github" })).toBe("setting:code#github");
    expect(settingRowValue({ tab: "channels", integration: "slack" })).toBe(
      "setting:channels@slack",
    );
  });
});
