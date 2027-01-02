"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useConfigStore } from "@multica/core/config";
import { dingtalkInstallationsOptions } from "@multica/core/dingtalk";
import { larkInstallationsOptions } from "@multica/core/lark";
import { useCurrentWorkspace } from "@multica/core/paths";
import { privateProjectOverviewOptions } from "@multica/core/projects/queries";
import { notificationPreferenceOptions } from "@multica/core/notification-preferences/queries";
import { notificationPreferenceValue } from "@multica/core/notification-preferences/patch";
import { slackInstallationsOptions } from "@multica/core/slack";
import { telegramInstallationsOptions } from "@multica/core/telegram";
import type { MemberRole } from "@multica/core/types";
import { useVoiceSettingsStore } from "@multica/core/voice";
import { wecomInstallationsOptions } from "@multica/core/wecom";
import { weixinInstallationsOptions } from "@multica/core/weixin";
import { useT } from "../../i18n";
import enSettings from "../../locales/en/settings.json";
import { isDesktopShell } from "../../platform/local-directory";
import { localVoiceAPI } from "../../platform/local-voice";
import type { SettingsSearchEntry } from "./settings-search";
import {
  CHANNEL_INTEGRATIONS,
  canAccessWorkspaceMcp,
  showWecomInSettings,
  type ChannelIntegration,
} from "./settings-navigation";
import { browserNotificationSettingAvailable } from "./browser-notification-setting";

type SettingsTranslator = ReturnType<typeof useT<"settings">>["t"];

/**
 * Lightweight English resolver over the bundled `en/settings.json` catalog so
 * every settings entry carries canonical English keywords regardless of the
 * active UI language — zero hand-maintained keyword tables to drift.
 */
const enT: SettingsTranslator = ((
  selector: (catalog: typeof enSettings) => string,
  params?: Record<string, string | number>,
) => {
  const raw = selector(enSettings);
  if (typeof raw !== "string") return "";
  if (!params) return raw;
  return raw.replace(/\{\{(\w+)\}\}/g, (_, key: string) =>
    params[key] !== undefined ? String(params[key]) : "",
  );
}) as SettingsTranslator;

/**
 * Canonical English titles for page-level navigation entries (anchors carry
 * their own English titles via `buildRows(enT)` so parent pages never shadow
 * more specific in-page anchors like Slack, API tokens, or Git identity).
 */
const PAGE_ENGLISH_KEYWORDS: Readonly<Record<string, readonly string[]>> = {
  profile: [enSettings.page.tabs.profile],
  preferences: [enSettings.page.tabs.preferences],
  appearance: [enSettings.page.tabs.appearance],
  notifications: [enSettings.page.tabs.notifications],
  shortcuts: [enSettings.page.tabs.shortcuts, "keyboard shortcuts", "hotkeys"],
  access: [enSettings.page.tabs.access],
  workspace: [enSettings.page.tabs.general, "workspace"],
  members: [enSettings.page.tabs.members],
  security: ["Security", "secret scanning"],
  billing: [enSettings.page.tabs.billing],
  workflows: [enSettings.page.tabs.workflows],
  taxonomy: [enSettings.page.tabs.taxonomy],
  "quick-actions": [enSettings.page.tabs.quick_actions],
  code: [enSettings.page.tabs.code],
  channels: [enSettings.page.tabs.channels],
  mcp: [enSettings.page.tabs.mcp],
  plugins: [enSettings.page.tabs.plugins],
  general: [
    enSettings.desktop.general.title,
    "desktop general",
    "startup",
    "autostart",
  ],
  daemon: [enSettings.desktop.daemon.title],
  "voice-input": [enSettings.page.tabs.voice_input],
  storage: [enSettings.desktop.storage.title],
  updates: [enSettings.desktop.updates.title],
};

function mergeKeywords(
  localizedTitle: string,
  candidates: readonly (string | undefined)[],
): string[] | undefined {
  const lowerTitle = localizedTitle.toLocaleLowerCase();
  const out: string[] = [];
  const seen = new Set<string>([lowerTitle]);
  for (const item of candidates) {
    const trimmed = item?.trim();
    if (!trimmed) continue;
    const key = trimmed.toLocaleLowerCase();
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(trimmed);
  }
  return out.length > 0 ? out : undefined;
}

const NOTIFICATION_GROUPS = [
  "assignments",
  "status_changes",
  "comments",
  "mentions",
  "reactions",
  "updates",
  "new_issues",
  "agent_activity",
] as const;

export interface SettingsSearchPage {
  value: string;
  label: string;
}

export type SettingsSearchIndexEntry = SettingsSearchEntry;

export interface SettingsSearchIndexOptions {
  /** Current workspace role when already resolved by the caller. */
  role?: MemberRole | null;
}

/**
 * The searchable settings for the pages currently in the navigation. Anchors
 * here must match the `anchor` props on the corresponding `SettingsSection` /
 * `SettingsRow`; entries for hidden pages (feature flags, desktop-only),
 * disabled deployment integrations (self-hosted Git), or role-gated rows
 * (owner-only delete/private-projects, manager-only share links) are dropped
 * so a result never lands on a missing control, while visible read-only items
 * remain searchable.
 */
export function useSettingsSearchIndex(
  pages: readonly SettingsSearchPage[],
  options?: SettingsSearchIndexOptions,
): SettingsSearchIndexEntry[] {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const vcsAvailable = useConfigStore((s) => s.vcsIntegrationAvailable);
  const voiceInputEnabled = useVoiceSettingsStore((s) => s.enabled);
  const voiceHistoryAvailable = localVoiceAPI()?.history !== undefined;
  const role: MemberRole | null = options?.role ?? null;
  const isOwner = role === "owner";
  const canManageWorkspace = role === "owner" || role === "admin";
  const workspaceMcpAllowed = canAccessWorkspaceMcp(role, Boolean(workspace));

  // Reads what the Notifications, Private projects, and Channels tabs loaded; never fetches on its own.
  const { data: notificationPreferences } = useQuery({
    ...notificationPreferenceOptions(wsId),
    enabled: false,
  });
  const privateProjectsCached = useQuery({
    ...privateProjectOverviewOptions(wsId),
    enabled: false,
  }).data;
  const showPrivateProjects =
    isOwner && (privateProjectsCached === undefined || privateProjectsCached.length > 0);
  const larkCached = useQuery({ ...larkInstallationsOptions(wsId), enabled: false }).data;
  const slackCached = useQuery({ ...slackInstallationsOptions(wsId), enabled: false }).data;
  const dingtalkCached = useQuery({ ...dingtalkInstallationsOptions(wsId), enabled: false }).data;
  const wecomCached = useQuery({ ...wecomInstallationsOptions(wsId), enabled: false }).data;
  const telegramCached = useQuery({ ...telegramInstallationsOptions(wsId), enabled: false }).data;
  const weixinCached = useQuery({ ...weixinInstallationsOptions(wsId), enabled: false }).data;
  const channelConfigured = {
    lark: larkCached?.configured,
    slack: slackCached?.configured,
    dingtalk: dingtalkCached?.configured,
    telegram: telegramCached?.configured,
    weixin: weixinCached?.configured,
  };
  const visibleChannelsKey = CHANNEL_INTEGRATIONS.filter((channel) => {
    if (channel === "wecom") return showWecomInSettings(wecomCached);
    return canManageWorkspace || channelConfigured[channel] !== false;
  }).join(",");

  const commentsOn =
    notificationPreferenceValue(notificationPreferences?.preferences ?? {}, "comments") !== "muted";
  return useMemo(() => {
    const visible = new Set(pages.map((page) => page.value));
    const visibleChannels = visibleChannelsKey
      ? (visibleChannelsKey.split(",") as ChannelIntegration[])
      : [];
    const buildRows = (tr: SettingsTranslator): SettingsSearchIndexEntry[] => [
      // Personal
      { tab: "profile", anchor: "avatar", title: tr(($) => $.account.avatar_label) },
      { tab: "profile", anchor: "name", title: tr(($) => $.account.name_label) },
      {
        tab: "profile",
        anchor: "about",
        title: tr(($) => $.account.profile_description_label),
        description: tr(($) => $.account.profile_description_hint),
      },
      {
        tab: "profile",
        anchor: "git-identity",
        title: tr(($) => $.account.git_identity.section_title),
        description: tr(($) => $.account.git_identity.section_description),
      },
      {
        tab: "profile",
        anchor: "linked-chat-accounts",
        title: tr(($) => $.account.linked_chats.title),
        description: tr(($) => $.account.linked_chats.description),
      },
      {
        tab: "profile",
        anchor: "delete-account",
        title: tr(($) => $.account.delete.title),
        description: tr(($) => $.account.delete.description),
      },
      { tab: "preferences", anchor: "language", title: tr(($) => $.preferences.language.title) },
      {
        tab: "preferences",
        anchor: "timezone",
        title: tr(($) => $.preferences.timezone.title),
        description: tr(($) => $.preferences.timezone.hint),
      },
      ...(!isDesktopShell()
        ? [
            {
              tab: "preferences",
              anchor: "auto-open-in-desktop",
              title: tr(($) => $.preferences.auto_open_in_desktop.title),
              description: tr(($) => $.preferences.auto_open_in_desktop.hint),
            },
          ]
        : []),
      { tab: "appearance", anchor: "mode", title: tr(($) => $.appearance.mode.title) },
      {
        tab: "appearance",
        anchor: "theme",
        title: tr(($) => $.appearance.theme.title),
        description: tr(($) => $.appearance.theme.description),
      },
      {
        tab: "appearance",
        anchor: "theme-import",
        title: tr(($) => $.appearance.own.title),
        description: tr(($) => $.appearance.own.description),
      },
      {
        tab: "appearance",
        anchor: "ui-text",
        title: tr(($) => $.appearance.ui_text.title),
        description: tr(($) => $.appearance.ui_text.description),
      },
      {
        tab: "appearance",
        anchor: "ui-cjk-font",
        title: `${tr(($) => $.appearance.ui_text.title)} · ${tr(($) => $.appearance.cjk_font.title)}`,
        description: tr(($) => $.appearance.cjk_font.description),
      },
      {
        tab: "appearance",
        anchor: "font-size",
        title: tr(($) => $.appearance.font_size.title),
        description: tr(($) => $.appearance.font_size.description),
      },
      {
        tab: "appearance",
        anchor: "content-text",
        title: tr(($) => $.appearance.content_text.title),
        description: tr(($) => $.appearance.content_text.description),
      },
      {
        tab: "appearance",
        anchor: "content-cjk-font",
        title: `${tr(($) => $.appearance.content_text.title)} · ${tr(($) => $.appearance.cjk_font.title)}`,
        description: tr(($) => $.appearance.cjk_font.description),
      },
      {
        tab: "appearance",
        anchor: "code-font",
        title: tr(($) => $.appearance.code_font.title),
        description: tr(($) => $.appearance.code_font.description),
      },
      {
        tab: "appearance",
        anchor: "content-size",
        title: `${tr(($) => $.appearance.content_text.title)} · ${tr(($) => $.appearance.content_size.title)}`,
        description: tr(($) => $.appearance.content_size.description),
      },
      {
        tab: "appearance",
        anchor: "content-leading",
        title: tr(($) => $.appearance.content_leading.title),
      },
      {
        tab: "appearance",
        anchor: "content-width",
        title: tr(($) => $.appearance.content_width.title),
        description: tr(($) => $.appearance.content_width.description),
      },
      {
        tab: "appearance",
        anchor: "density",
        title: tr(($) => $.appearance.density.title),
        description: tr(($) => $.appearance.density.description),
      },
      {
        tab: "appearance",
        anchor: "reduce-motion",
        title: tr(($) => $.appearance.reduce_motion.title),
        description: tr(($) => $.appearance.reduce_motion.description),
      },
      {
        tab: "appearance",
        anchor: "high-contrast",
        title: tr(($) => $.appearance.high_contrast.title),
        description: tr(($) => $.appearance.high_contrast.description),
      },
      {
        tab: "preferences",
        anchor: "sticky-comment-bar",
        title: tr(($) => $.preferences.sticky_comment_bar.title),
      },
      {
        tab: "preferences",
        anchor: "running-agent-reply",
        title: tr(($) => $.preferences.running_agent_reply.title),
        description: tr(($) => $.preferences.running_agent_reply.hint),
      },
      {
        tab: "preferences",
        anchor: "comment-images",
        title: tr(($) => $.preferences.comment_images.title),
        description: tr(($) => $.preferences.comment_images.hint),
      },
      {
        tab: "preferences",
        anchor: "auto-fold-agent-handoffs",
        title: tr(($) => $.preferences.auto_fold_agent_handoffs.title),
        description: tr(($) => $.preferences.auto_fold_agent_handoffs.hint),
      },
      {
        tab: "preferences",
        anchor: "auto-fold-comments",
        title: tr(($) => $.preferences.auto_fold_comments.title),
        description: tr(($) => $.preferences.auto_fold_comments.hint),
      },
      {
        tab: "preferences",
        anchor: "chat",
        title: tr(($) => $.chat.floating_label),
        description: tr(($) => $.chat.floating_hint),
      },
      {
        tab: "preferences",
        anchor: "issue-opening",
        title: tr(($) => $.issue.opening.click),
        description: tr(($) => $.issue.opening.hint),
      },
      {
        tab: "preferences",
        anchor: "issue-opening",
        title: tr(($) => $.issue.opening.title),
        description: `${tr(($) => $.issue.opening.page)} · ${tr(($) => $.issue.opening.peek)}`,
      },
      ...(isDesktopShell()
        ? [
            {
              tab: "preferences",
              anchor: "new-tab",
              title: tr(($) => $.issue.new_tab.label),
              description: [tr(($) => $.issue.new_tab.create), tr(($) => $.issue.new_tab.issues)].join(" · "),
            },
          ]
        : []),
      {
        tab: "preferences",
        anchor: "issue",
        title: tr(($) => $.preferences.issue_fields_title),
        description: tr(($) => $.issue.description),
      },
      ...NOTIFICATION_GROUPS.map((group) => ({
        tab: "notifications",
        anchor: group,
        title: tr(($) => $.notifications.groups[group].label),
        description: tr(($) => $.notifications.groups[group].description),
      })),
      {
        tab: "notifications",
        anchor: commentsOn ? "squad_handoffs" : "comments",
        title: tr(($) => $.notifications.groups.squad_handoffs.label),
        description: tr(($) => $.notifications.groups.squad_handoffs.description),
      },
      {
        tab: "notifications",
        anchor: "others_issues",
        title: tr(($) => $.notifications.others_issues.label),
        description: tr(($) => $.notifications.others_issues.description),
      },
      {
        tab: "notifications",
        anchor: "auto_archive_completed",
        title: tr(($) => $.notifications.leaving.auto_label),
        description: tr(($) => $.notifications.leaving.auto_description),
      },
      {
        tab: "notifications",
        anchor: "archived",
        title: tr(($) => $.notifications.leaving.archived_label),
        description: tr(($) => $.notifications.leaving.archived_description),
      },
      {
        tab: "notifications",
        anchor: "chat_replies",
        title: tr(($) => $.notifications.groups.chat_replies.label),
      },
      {
        tab: "notifications",
        anchor: "system",
        title: tr(($) => $.notifications.system.label),
      },
      ...(browserNotificationSettingAvailable()
        ? [
            {
              tab: "notifications",
              anchor: "browser",
              title: tr(($) => $.notifications.browser.label),
            },
          ]
        : []),
      {
        tab: "shortcuts",
        title: tr(($) => $.page.tabs.shortcuts),
        description: tr(($) => $.shortcuts.description),
      },
      ...(workspaceMcpAllowed
        ? [
            {
              tab: "access",
              anchor: "mcp",
              title: tr(($) => $.access.tabs.mcp),
              description: tr(($) => $.multica_mcp.description),
              keywords: [
                enSettings.access.tabs.mcp,
                enSettings.page.tabs.multica_mcp,
              ],
            },
            {
              tab: "access",
              anchor: "logs",
              title: tr(($) => $.multica_mcp.views.logs),
              keywords: [enSettings.multica_mcp.views.logs],
            },
          ]
        : []),
      {
        tab: "access",
        anchor: "tokens",
        title: tr(($) => $.access.tabs.tokens),
        description: tr(($) => $.tokens.purpose),
        keywords: [enSettings.access.tabs.tokens, "personal access tokens"],
      },
      // Workspace
      { tab: "workspace", anchor: "name", title: tr(($) => $.workspace.name_label) },
      { tab: "workspace", anchor: "description", title: tr(($) => $.workspace.description_label) },
      {
        tab: "workspace",
        anchor: "context",
        title: tr(($) => $.workspace.context_label),
        description: tr(($) => $.workspace.context_hint),
      },
      { tab: "workspace", anchor: "slug", title: tr(($) => $.workspace.slug_label) },
      {
        tab: "workspace",
        anchor: "issue-prefix",
        title: tr(($) => $.workspace.issue_prefix_label),
      },
      ...(showPrivateProjects
        ? [
            {
              tab: "workspace",
              anchor: "private-projects",
              title: tr(($) => $.private_projects.title),
            },
          ]
        : []),
      { tab: "workspace", anchor: "leave", title: tr(($) => $.workspace.leave_title) },
      ...(isOwner
        ? [{ tab: "workspace", anchor: "delete", title: tr(($) => $.workspace.delete_title) }]
        : []),
      { tab: "members", anchor: "invitations", title: tr(($) => $.members.pending_label) },
      ...(canManageWorkspace
        ? [{ tab: "members", anchor: "links", title: tr(($) => $.members.share_links_label), keywords: ["Share links"] }]
        : []),
      {
        tab: "taxonomy",
        anchor: "issue",
        title: tr(($) => $.taxonomy.tabs.issue_labels),
        description: tr(($) => $.labels.description),
        keywords: [
          enSettings.taxonomy.tabs.issue_labels,
          enSettings.page.tabs.labels,
        ],
      },
      {
        tab: "taxonomy",
        anchor: "skill",
        title: tr(($) => $.taxonomy.tabs.skill_labels),
        keywords: [enSettings.taxonomy.tabs.skill_labels],
      },
      {
        tab: "taxonomy",
        anchor: "properties",
        title: tr(($) => $.taxonomy.tabs.properties),
        description: tr(($) => $.properties.description),
        keywords: [
          enSettings.taxonomy.tabs.properties,
          enSettings.page.tabs.properties,
        ],
      },
      {
        tab: "quick-actions",
        title: tr(($) => $.page.tabs.quick_actions),
        description: tr(($) => $.quick_actions.description),
      },
      { tab: "code", anchor: "code-hosting", title: tr(($) => $.code.hosting_title) },
      { tab: "code", anchor: "github", title: tr(($) => $.page.tabs.github) },
      ...(vcsAvailable
        ? [{ tab: "code", anchor: "vcs", title: tr(($) => $.vcs.section_title) }]
        : []),
      {
        tab: "code",
        anchor: "agent-git-identity",
        title: tr(($) => $.code.agent_git_identity.section_title),
        description: tr(($) => $.code.agent_git_identity.section_description),
      },
      {
        tab: "code",
        anchor: "repositories",
        title: tr(($) => $.repositories.section_title),
        description: tr(($) => $.repositories.description),
      },
      { tab: "code", anchor: "pr-linking", title: tr(($) => $.code.pr_linking_title) },
      {
        tab: "code",
        anchor: "pr-sidebar",
        title: tr(($) => $.github.feature_pr_sidebar_label),
        description: tr(($) => $.github.feature_pr_sidebar_description),
      },
      {
        tab: "code",
        anchor: "auto-link",
        title: tr(($) => $.github.feature_auto_link_label),
        description: tr(($) => $.github.feature_auto_link_description, {
          example: "MUL-123",
        }),
      },
      {
        tab: "code",
        anchor: "co-author",
        title: tr(($) => $.github.feature_co_author_label),
      },
      {
        tab: "code",
        anchor: "pr-merge-status",
        title: tr(($) => $.pr_merge_status.label),
        description: tr(($) => $.pr_merge_status.description),
      },
      ...visibleChannels.map((channel) => ({
        tab: "channels",
        anchor: channel,
        title: tr(($) => $[channel].section_title),
        description: tr(($) => $[channel].page_description),
      })),
      {
        tab: "mcp",
        title: tr(($) => $.page.tabs.mcp),
        description: tr(($) => $.mcp.description),
      },
      // Device (desktop only; dropped on web when not in `pages`)
      {
        tab: "general",
        anchor: "launch-at-login",
        title: tr(($) => $.desktop.general.launch_at_login_title),
        description: tr(($) => $.desktop.general.launch_at_login_description),
        keywords: ["autostart", "startup", "launch at login"],
      },
      {
        tab: "general",
        anchor: "launch-silently",
        title: tr(($) => $.desktop.general.launch_silently_title),
        description: tr(($) => $.desktop.general.launch_silently_description),
        keywords: ["silent launch", "start hidden", "minimize to tray"],
      },
      {
        tab: "voice-input",
        title: tr(($) => $.page.tabs.voice_input),
        description: tr(($) => $.voice_input.description),
      },
      {
        tab: "voice-input",
        anchor: "voice-enabled",
        title: tr(($) => $.voice_input.enabled.title),
        description: tr(($) => $.voice_input.enabled.hint),
      },
      ...(voiceInputEnabled
        ? [
            {
              tab: "voice-input",
              anchor: "voice-model",
              title: tr(($) => $.voice_input.model_title),
              description: tr(($) => $.voice_input.model_hint),
            },
            {
              tab: "voice-input",
              anchor: "voice-shortcut",
              title: tr(($) => $.voice_input.shortcut.title),
              description: tr(($) => $.voice_input.shortcut.hint),
            },
            {
              tab: "voice-input",
              anchor: "voice-activation",
              title: tr(($) => $.voice_input.activation.title),
            },
            {
              tab: "voice-input",
              anchor: "voice-language",
              title: tr(($) => $.voice_input.language.title),
              description: tr(($) => $.voice_input.language.hint),
            },
            {
              tab: "voice-input",
              anchor: "voice-fillers",
              title: tr(($) => $.voice_input.fillers.title),
              description: tr(($) => $.voice_input.fillers.hint),
            },
            {
              tab: "voice-input",
              anchor: "voice-vocabulary",
              title: tr(($) => $.voice_input.vocabulary.title),
            },
            {
              tab: "voice-input",
              anchor: "voice-device",
              title: tr(($) => $.voice_input.device.title),
            },
            {
              tab: "voice-input",
              anchor: "voice-test",
              title: tr(($) => $.voice_input.test.title),
            },
          ]
        : []),
      ...(voiceHistoryAvailable
        ? [
            {
              tab: "voice-input",
              anchor: "voice-history",
              title: tr(($) => $.voice_input.history.title),
              description: tr(($) => $.voice_input.history.description),
            },
          ]
        : []),
      {
        tab: "storage",
        title: tr(($) => $.desktop.storage.title),
        description: tr(($) => $.desktop.storage.description),
      },
    ];

    const localizedRows = buildRows(t);
    const englishRows = buildRows(enT);
    const rows: SettingsSearchIndexEntry[] = localizedRows.map((row, idx) => {
      const enRow = englishRows[idx];
      const keywords = mergeKeywords(row.title, [
        ...(row.keywords ?? []),
        enRow?.title,
      ]);
      return keywords ? { ...row, keywords } : row;
    });

    const pageDescriptions = new Map(
      rows
        .filter((row) => !row.anchor && !row.integration)
        .map((row) => [row.tab, row.description]),
    );
    const pageEntries: SettingsSearchIndexEntry[] = pages.map((page) => {
      const keywords = mergeKeywords(page.label, PAGE_ENGLISH_KEYWORDS[page.value] ?? []);
      return {
        tab: page.value,
        title: page.label,
        description: pageDescriptions.get(page.value),
        ...(keywords ? { keywords } : {}),
      };
    });
    return [
      ...pageEntries,
      ...rows.filter((row) => row.anchor || row.integration),
    ].filter((entry) => visible.has(entry.tab));
  }, [
    canManageWorkspace,
    commentsOn,
    isOwner,
    pages,
    showPrivateProjects,
    t,
    vcsAvailable,
    visibleChannelsKey,
    voiceHistoryAvailable,
    voiceInputEnabled,
    workspaceMcpAllowed,
  ]);
}
