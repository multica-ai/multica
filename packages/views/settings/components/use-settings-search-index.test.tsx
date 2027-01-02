import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { configStore } from "@multica/core/config";
import { I18nProvider } from "@multica/core/i18n/react";
import { notificationPreferenceKeys } from "@multica/core/notification-preferences/queries";
import { privateProjectOverviewOptions } from "@multica/core/projects/queries";
import { slackInstallationsOptions } from "@multica/core/slack";
import { wecomInstallationsOptions } from "@multica/core/wecom";
import type { MemberRole } from "@multica/core/types";
import { DEFAULT_VOICE_SETTINGS, useVoiceSettingsStore } from "@multica/core/voice";
import enSettings from "../../locales/en/settings.json";
import zhSettings from "../../locales/zh-Hans/settings.json";
import { searchSettings } from "./settings-search";
import {
  useSettingsSearchIndex,
  type SettingsSearchPage,
} from "./use-settings-search-index";

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-a", name: "Acme" }),
}));

beforeEach(() => {
  configStore.getState().setAuthConfig({ allowSignup: true, vcsIntegrationAvailable: false });
  useVoiceSettingsStore.getState().update(DEFAULT_VOICE_SETTINGS);
  delete (window as unknown as { desktopAPI?: unknown }).desktopAPI;
});

function renderIndex(
  pages: readonly SettingsSearchPage[],
  opts: {
    role?: MemberRole | null;
    locale?: "en" | "zh-Hans";
    seed?: (qc: QueryClient) => void;
  } = {},
) {
  const qc = new QueryClient();
  opts.seed?.(qc);
  const locale = opts.locale ?? "en";
  const resources = {
    en: { settings: enSettings },
    "zh-Hans": { settings: zhSettings },
  };
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>
      <I18nProvider locale={locale} resources={resources}>
        {children}
      </I18nProvider>
    </QueryClientProvider>
  );
  const { result } = renderHook(
    () => useSettingsSearchIndex(pages, opts.role !== undefined ? { role: opts.role } : undefined),
    { wrapper },
  );
  return result.current;
}

function squadHandoffsAnchor(preferences?: Record<string, string>) {
  const entries = renderIndex([{ value: "notifications", label: "Notifications" }], {
    seed: (qc) => {
      if (preferences) {
        qc.setQueryData(notificationPreferenceKeys.all("ws-a"), {
          workspace_id: "ws-a",
          preferences,
          auto_archive_prompt: false,
        });
      }
    },
  });
  return entries.find((entry) => entry.title === "Include squad handoffs")?.anchor;
}

describe("squad handoffs in settings search", () => {
  it("lands on its own row while comments are on", () => {
    expect(squadHandoffsAnchor({})).toBe("squad_handoffs");
    expect(squadHandoffsAnchor()).toBe("squad_handoffs");
  });

  it("lands on Comments while the row is hidden", () => {
    expect(squadHandoffsAnchor({ comments: "muted" })).toBe("comments");
  });
});

describe("deployment config, role, and channel anchors in settings search", () => {
  const workspacePages: SettingsSearchPage[] = [
    { value: "workspace", label: "General" },
    { value: "members", label: "Members" },
    { value: "code", label: "Code" },
    { value: "channels", label: "Messaging" },
  ];

  it("indexes Self-hosted Git only when vcsIntegrationAvailable is enabled", () => {
    const disabled = renderIndex(workspacePages, { role: "owner" });
    expect(disabled.some((e) => e.anchor === "vcs")).toBe(false);

    configStore.getState().setAuthConfig({ allowSignup: true, vcsIntegrationAvailable: true });
    const enabled = renderIndex(workspacePages, { role: "owner" });
    expect(enabled.some((e) => e.anchor === "vcs")).toBe(true);
  });

  it("filters owner/admin-only rows by role while keeping visible read-only items", () => {
    const memberEntries = renderIndex(workspacePages, { role: "member" });
    expect(memberEntries.some((e) => e.anchor === "delete")).toBe(false);
    expect(memberEntries.some((e) => e.anchor === "private-projects")).toBe(false);
    expect(memberEntries.some((e) => e.anchor === "links")).toBe(false);
    expect(memberEntries.some((e) => e.anchor === "invitations")).toBe(true);
    expect(memberEntries.some((e) => e.anchor === "leave")).toBe(true);
    expect(memberEntries.some((e) => e.anchor === "github")).toBe(true);

    const adminEntries = renderIndex(workspacePages, { role: "admin" });
    expect(adminEntries.some((e) => e.anchor === "links")).toBe(true);
    expect(adminEntries.some((e) => e.anchor === "delete")).toBe(false);
    expect(adminEntries.some((e) => e.anchor === "private-projects")).toBe(false);

    const ownerEntries = renderIndex(workspacePages, { role: "owner" });
    expect(ownerEntries.some((e) => e.anchor === "links")).toBe(true);
    expect(ownerEntries.some((e) => e.anchor === "delete")).toBe(true);
    expect(ownerEntries.some((e) => e.anchor === "private-projects")).toBe(true);
  });

  it.each(["owner", "member"] as const)("indexes WeCom only once enabled or connected for a %s", (role) => {
    const hasWecom = (configured?: boolean, status?: string) =>
      renderIndex(workspacePages, {
        role,
        seed: (qc) => {
          if (configured === undefined) return;
          qc.setQueryData(wecomInstallationsOptions("ws-a").queryKey, {
            configured,
            installations: status ? [{
              id: "installation-1",
              workspace_id: "ws-a",
              agent_id: "agent-1",
              bot_id: "bot-1",
              installer_user_id: "user-1",
              status,
            }] : [],
          });
        },
      }).some((e) => e.tab === "channels" && e.anchor === "wecom");
    expect(hasWecom()).toBe(false);
    expect(hasWecom(false)).toBe(false);
    expect(hasWecom(false, "revoked")).toBe(false);
    expect(hasWecom(false, "active")).toBe(true);
    expect(hasWecom(true)).toBe(true);
  });

  it("indexes channels with section anchors and drops cached unconfigured channels for plain members", () => {
    const ownerEntries = renderIndex(workspacePages, {
      role: "owner",
      seed: (qc) => {
        qc.setQueryData(slackInstallationsOptions("ws-a").queryKey, {
          configured: false,
          install_supported: false,
          installations: [],
        });
      },
    });
    const slackForOwner = ownerEntries.find((e) => e.tab === "channels" && e.anchor === "slack");
    expect(slackForOwner).toBeDefined();
    expect(slackForOwner?.integration).toBeUndefined();

    const memberEntries = renderIndex(workspacePages, {
      role: "member",
      seed: (qc) => {
        qc.setQueryData(slackInstallationsOptions("ws-a").queryKey, {
          configured: false,
          install_supported: false,
          installations: [],
        });
      },
    });
    expect(memberEntries.some((e) => e.tab === "channels" && e.anchor === "slack")).toBe(false);
    expect(memberEntries.some((e) => e.tab === "channels" && e.anchor === "lark")).toBe(true);
  });

  it("gates the 8 voice-input sub-items on voice enabled while keeping tab, toggle, and available history", () => {
    (window as unknown as { desktopAPI: Record<string, unknown> }).desktopAPI = {
      voice: {
        listModels: vi.fn(),
        onModelsChanged: vi.fn(),
        transcribe: vi.fn(),
        history: { list: vi.fn() },
      },
    };
    const voicePages: SettingsSearchPage[] = [{ value: "voice-input", label: "Voice input" }];
    const subAnchors = [
      "voice-model",
      "voice-shortcut",
      "voice-activation",
      "voice-language",
      "voice-fillers",
      "voice-vocabulary",
      "voice-device",
      "voice-test",
    ];

    const whenOff = renderIndex(voicePages, { role: "member" });
    expect(whenOff.map((e) => e.anchor ?? "")).toEqual(["", "voice-enabled", "voice-history"]);

    useVoiceSettingsStore.getState().update({ enabled: true });
    const whenOn = renderIndex(voicePages, { role: "member" });
    for (const anchor of ["voice-enabled", ...subAnchors, "voice-history"]) {
      expect(whenOn.some((e) => e.anchor === anchor)).toBe(true);
    }
  });

  it("hides workspace MCP and logs from search for guests and unresolved roles", () => {
    const pages: SettingsSearchPage[] = [{ value: "access", label: "Developer access" }];

    for (const role of ["guest", null] as const) {
      const entries = renderIndex(pages, { role });
      expect(entries.some((e) => e.tab === "access" && e.anchor === "mcp")).toBe(false);
      expect(entries.some((e) => e.tab === "access" && e.anchor === "logs")).toBe(false);
      expect(entries.some((e) => e.tab === "access" && e.anchor === "tokens")).toBe(true);
    }

    const memberEntries = renderIndex(pages, { role: "member" });
    expect(memberEntries.some((e) => e.tab === "access" && e.anchor === "mcp")).toBe(true);
    expect(memberEntries.some((e) => e.tab === "access" && e.anchor === "logs")).toBe(true);
    expect(memberEntries.some((e) => e.tab === "access" && e.anchor === "tokens")).toBe(true);
  });

  it("finds and ranks exact segmented sub-views by English keywords in zh-Hans locale", () => {
    const zhPages: SettingsSearchPage[] = [
      { value: "access", label: zhSettings.page.tabs.access },
      { value: "taxonomy", label: zhSettings.page.tabs.taxonomy },
    ];
    const entries = renderIndex(zhPages, { role: "member", locale: "zh-Hans" });

    expect(searchSettings(entries, "Issue labels")[0]).toMatchObject({
      tab: "taxonomy",
      anchor: "issue",
    });
    expect(searchSettings(entries, "Skill labels")[0]).toMatchObject({
      tab: "taxonomy",
      anchor: "skill",
    });
    expect(searchSettings(entries, "properties")[0]).toMatchObject({
      tab: "taxonomy",
      anchor: "properties",
    });
    expect(searchSettings(entries, "External clients")[0]).toMatchObject({
      tab: "access",
      anchor: "mcp",
    });
    expect(searchSettings(entries, "Logs")[0]).toMatchObject({
      tab: "access",
      anchor: "logs",
    });
    expect(searchSettings(entries, "token")[0]).toMatchObject({
      tab: "access",
      anchor: "tokens",
    });
  });

  it("drops private-projects from search when the cached overview is empty", () => {
    const entries = renderIndex(workspacePages, {
      role: "owner",
      seed: (qc) => {
        qc.setQueryData(privateProjectOverviewOptions("ws-a").queryKey, {
          projects: [],
          total: 0,
        });
      },
    });
    expect(entries.some((e) => e.anchor === "private-projects")).toBe(false);
  });

  it("indexes desktop general autostart settings only when the general tab is visible", () => {
    const webEntries = renderIndex(workspacePages, { role: "member" });
    expect(webEntries.some((e) => e.tab === "general")).toBe(false);

    const desktopPages: SettingsSearchPage[] = [
      { value: "general", label: zhSettings.desktop.general.title },
    ];
    const zhEntries = renderIndex(desktopPages, {
      role: "member",
      locale: "zh-Hans",
    });
    expect(searchSettings(zhEntries, "开机")[0]).toMatchObject({
      tab: "general",
      anchor: "launch-at-login",
    });
    expect(searchSettings(zhEntries, "silent launch")[0]).toMatchObject({
      tab: "general",
      anchor: "launch-silently",
    });
    expect(searchSettings(zhEntries, "autostart").some((e) => e.tab === "general")).toBe(
      true,
    );
  });
});
