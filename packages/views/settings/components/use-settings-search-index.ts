"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useCurrentWorkspace } from "@multica/core/paths";
import { notificationPreferenceOptions } from "@multica/core/notification-preferences/queries";
import { notificationPreferenceValue } from "@multica/core/notification-preferences/patch";
import { useT } from "../../i18n";
import type { SettingsSearchEntry } from "./settings-search";
import { CHANNEL_INTEGRATIONS } from "./settings-navigation";
import { browserNotificationSettingAvailable } from "./browser-notification-setting";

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

/**
 * The searchable settings for the pages currently in the navigation. Anchors
 * here must match the `anchor` props on the corresponding `SettingsSection` /
 * `SettingsRow`; entries for hidden pages (feature flags, desktop-only) are
 * dropped so a result never lands on a page the user cannot open, and rows
 * that only render on some platforms are indexed under the same condition.
 */
export function useSettingsSearchIndex(
  pages: readonly SettingsSearchPage[],
): SettingsSearchIndexEntry[] {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  // Reads what the Notifications tab loaded; never fetches on its own.
  const { data: notificationPreferences } = useQuery({
    ...notificationPreferenceOptions(workspace?.id ?? ""),
    enabled: false,
  });
  const commentsOn =
    notificationPreferenceValue(notificationPreferences?.preferences ?? {}, "comments") !== "muted";
  return useMemo(() => {
    const visible = new Set(pages.map((page) => page.value));
    const rows: SettingsSearchIndexEntry[] = [
      // Personal
      { tab: "profile", anchor: "avatar", title: t(($) => $.account.avatar_label) },
      { tab: "profile", anchor: "name", title: t(($) => $.account.name_label) },
      {
        tab: "profile",
        anchor: "about",
        title: t(($) => $.account.profile_description_label),
        description: t(($) => $.account.profile_description_hint),
      },
      {
        tab: "profile",
        anchor: "git-identity",
        title: t(($) => $.account.git_identity.section_title),
        description: t(($) => $.account.git_identity.section_description),
      },
      {
        tab: "profile",
        anchor: "delete-account",
        title: t(($) => $.account.delete.title),
        description: t(($) => $.account.delete.description),
      },
      { tab: "preferences", anchor: "language", title: t(($) => $.preferences.language.title) },
      {
        tab: "preferences",
        anchor: "timezone",
        title: t(($) => $.preferences.timezone.title),
        description: t(($) => $.preferences.timezone.hint),
      },
      { tab: "appearance", anchor: "mode", title: t(($) => $.appearance.mode.title) },
      {
        tab: "appearance",
        anchor: "theme",
        title: t(($) => $.appearance.theme.title),
        description: t(($) => $.appearance.theme.description),
      },
      {
        tab: "appearance",
        anchor: "theme-import",
        title: t(($) => $.appearance.own.title),
        description: t(($) => $.appearance.own.description),
      },
      {
        tab: "appearance",
        anchor: "ui-text",
        title: t(($) => $.appearance.ui_text.title),
        description: t(($) => $.appearance.ui_text.description),
      },
      {
        tab: "appearance",
        anchor: "ui-cjk-font",
        title: `${t(($) => $.appearance.ui_text.title)} · ${t(($) => $.appearance.cjk_font.title)}`,
        description: t(($) => $.appearance.cjk_font.description),
      },
      {
        tab: "appearance",
        anchor: "font-size",
        title: t(($) => $.appearance.font_size.title),
        description: t(($) => $.appearance.font_size.description),
      },
      {
        tab: "appearance",
        anchor: "content-text",
        title: t(($) => $.appearance.content_text.title),
        description: t(($) => $.appearance.content_text.description),
      },
      {
        tab: "appearance",
        anchor: "content-cjk-font",
        title: `${t(($) => $.appearance.content_text.title)} · ${t(($) => $.appearance.cjk_font.title)}`,
        description: t(($) => $.appearance.cjk_font.description),
      },
      {
        tab: "appearance",
        anchor: "code-font",
        title: t(($) => $.appearance.code_font.title),
        description: t(($) => $.appearance.code_font.description),
      },
      {
        tab: "appearance",
        anchor: "content-size",
        title: `${t(($) => $.appearance.content_text.title)} · ${t(($) => $.appearance.content_size.title)}`,
        description: t(($) => $.appearance.content_size.description),
      },
      {
        tab: "appearance",
        anchor: "content-leading",
        title: t(($) => $.appearance.content_leading.title),
      },
      {
        tab: "appearance",
        anchor: "content-width",
        title: t(($) => $.appearance.content_width.title),
        description: t(($) => $.appearance.content_width.description),
      },
      {
        tab: "appearance",
        anchor: "density",
        title: t(($) => $.appearance.density.title),
        description: t(($) => $.appearance.density.description),
      },
      {
        tab: "appearance",
        anchor: "reduce-motion",
        title: t(($) => $.appearance.reduce_motion.title),
        description: t(($) => $.appearance.reduce_motion.description),
      },
      {
        tab: "appearance",
        anchor: "stable-status-colors",
        title: t(($) => $.appearance.stable_status_colors.title),
        description: t(($) => $.appearance.stable_status_colors.description),
      },
      {
        tab: "appearance",
        anchor: "high-contrast",
        title: t(($) => $.appearance.high_contrast.title),
        description: t(($) => $.appearance.high_contrast.description),
      },
      {
        tab: "preferences",
        anchor: "sticky-comment-bar",
        title: t(($) => $.preferences.sticky_comment_bar.title),
      },
      {
        tab: "preferences",
        anchor: "running-agent-reply",
        title: t(($) => $.preferences.running_agent_reply.title),
        description: t(($) => $.preferences.running_agent_reply.hint),
      },
      {
        tab: "preferences",
        anchor: "comment-images",
        title: t(($) => $.preferences.comment_images.title),
        description: t(($) => $.preferences.comment_images.hint),
      },
      {
        tab: "preferences",
        anchor: "auto-fold-agent-handoffs",
        title: t(($) => $.preferences.auto_fold_agent_handoffs.title),
        description: t(($) => $.preferences.auto_fold_agent_handoffs.hint),
      },
      {
        tab: "preferences",
        anchor: "auto-fold-comments",
        title: t(($) => $.preferences.auto_fold_comments.title),
        description: t(($) => $.preferences.auto_fold_comments.hint),
      },
      {
        tab: "preferences",
        anchor: "chat",
        title: t(($) => $.chat.floating_label),
        description: t(($) => $.chat.floating_hint),
      },
      {
        tab: "preferences",
        anchor: "issue-opening",
        title: t(($) => $.issue.opening.click),
        description: t(($) => $.issue.opening.hint),
      },
      // Same row, found by its section title or its options: someone looking
      // for "side preview" searches for the choice, not the row's label. Only
      // consulted when the entry above did not match (results dedupe by anchor).
      {
        tab: "preferences",
        anchor: "issue-opening",
        title: t(($) => $.issue.opening.title),
        description: `${t(($) => $.issue.opening.page)} · ${t(($) => $.issue.opening.peek)}`,
      },
      {
        tab: "preferences",
        anchor: "issue",
        title: t(($) => $.preferences.issue_fields_title),
        description: t(($) => $.issue.description),
      },
      ...NOTIFICATION_GROUPS.map((group) => ({
        tab: "notifications",
        anchor: group,
        title: t(($) => $.notifications.groups[group].label),
        description: t(($) => $.notifications.groups[group].description),
      })),
      // The row is hidden while comments are off; Comments is the closest spot.
      {
        tab: "notifications",
        anchor: commentsOn ? "squad_handoffs" : "comments",
        title: t(($) => $.notifications.groups.squad_handoffs.label),
        description: t(($) => $.notifications.groups.squad_handoffs.description),
      },
      {
        tab: "notifications",
        anchor: "others_issues",
        title: t(($) => $.notifications.others_issues.label),
        description: t(($) => $.notifications.others_issues.description),
      },
      {
        tab: "notifications",
        anchor: "auto_archive_completed",
        title: t(($) => $.notifications.leaving.auto_label),
        description: t(($) => $.notifications.leaving.auto_description),
      },
      {
        tab: "notifications",
        anchor: "archived",
        title: t(($) => $.notifications.leaving.archived_label),
        description: t(($) => $.notifications.leaving.archived_description),
      },
      {
        tab: "notifications",
        anchor: "chat_replies",
        title: t(($) => $.notifications.groups.chat_replies.label),
      },
      {
        tab: "notifications",
        anchor: "system",
        title: t(($) => $.notifications.system.label),
      },
      // Web-only row: absent on desktop and without the Notification API.
      ...(browserNotificationSettingAvailable()
        ? [
            {
              tab: "notifications",
              anchor: "browser",
              title: t(($) => $.notifications.browser.label),
            },
          ]
        : []),
      {
        tab: "tokens",
        title: t(($) => $.page.tabs.tokens),
        description: t(($) => $.tokens.purpose),
      },
      {
        tab: "shortcuts",
        title: t(($) => $.page.tabs.shortcuts),
        description: t(($) => $.shortcuts.description),
      },
      {
        tab: "voice-input",
        title: t(($) => $.page.tabs.voice_input),
        description: t(($) => $.voice_input.description),
      },
      {
        tab: "voice-input",
        anchor: "voice-enabled",
        title: t(($) => $.voice_input.enabled.title),
        description: t(($) => $.voice_input.enabled.hint),
      },
      {
        tab: "voice-input",
        anchor: "voice-model",
        title: t(($) => $.voice_input.model_title),
        description: t(($) => $.voice_input.model_hint),
      },
      {
        tab: "voice-input",
        anchor: "voice-shortcut",
        title: t(($) => $.voice_input.shortcut.title),
        description: t(($) => $.voice_input.shortcut.hint),
      },
      {
        tab: "voice-input",
        anchor: "voice-activation",
        title: t(($) => $.voice_input.activation.title),
      },
      {
        tab: "voice-input",
        anchor: "voice-language",
        title: t(($) => $.voice_input.language.title),
        description: t(($) => $.voice_input.language.hint),
      },
      {
        tab: "voice-input",
        anchor: "voice-fillers",
        title: t(($) => $.voice_input.fillers.title),
        description: t(($) => $.voice_input.fillers.hint),
      },
      {
        tab: "voice-input",
        anchor: "voice-vocabulary",
        title: t(($) => $.voice_input.vocabulary.title),
      },
      {
        tab: "voice-input",
        anchor: "voice-device",
        title: t(($) => $.voice_input.device.title),
      },
      {
        tab: "voice-input",
        anchor: "voice-test",
        title: t(($) => $.voice_input.test.title),
      },
      {
        tab: "voice-input",
        anchor: "voice-history",
        title: t(($) => $.voice_input.history.title),
        description: t(($) => $.voice_input.history.description),
      },
      // Workspace
      { tab: "workspace", anchor: "name", title: t(($) => $.workspace.name_label) },
      { tab: "workspace", anchor: "description", title: t(($) => $.workspace.description_label) },
      {
        tab: "workspace",
        anchor: "context",
        title: t(($) => $.workspace.context_label),
        description: t(($) => $.workspace.context_hint),
      },
      { tab: "workspace", anchor: "slug", title: t(($) => $.workspace.slug_label) },
      {
        tab: "workspace",
        anchor: "issue-prefix",
        title: t(($) => $.workspace.issue_prefix_label),
      },
      {
        tab: "workspace",
        anchor: "private-projects",
        title: t(($) => $.private_projects.title),
      },
      { tab: "workspace", anchor: "leave", title: t(($) => $.workspace.leave_title) },
      { tab: "workspace", anchor: "delete", title: t(($) => $.workspace.delete_title) },
      { tab: "members", anchor: "invitations", title: t(($) => $.members.pending_label) },
      { tab: "members", anchor: "links", title: t(($) => $.members.share_links_label) },
      {
        tab: "labels",
        title: t(($) => $.page.tabs.labels),
        description: t(($) => $.labels.description),
      },
      {
        tab: "properties",
        title: t(($) => $.page.tabs.properties),
        description: t(($) => $.properties.description),
      },
      {
        tab: "quick-actions",
        title: t(($) => $.page.tabs.quick_actions),
        description: t(($) => $.quick_actions.description),
      },
      { tab: "code", anchor: "code-hosting", title: t(($) => $.code.hosting_title) },
      { tab: "code", anchor: "github", title: t(($) => $.page.tabs.github) },
      { tab: "code", anchor: "vcs", title: t(($) => $.vcs.section_title) },
      {
        tab: "code",
        anchor: "agent-git-identity",
        title: t(($) => $.code.agent_git_identity.section_title),
        description: t(($) => $.code.agent_git_identity.section_description),
      },
      {
        tab: "code",
        anchor: "repositories",
        title: t(($) => $.repositories.section_title),
        description: t(($) => $.repositories.description),
      },
      { tab: "code", anchor: "pr-linking", title: t(($) => $.code.pr_linking_title) },
      {
        tab: "code",
        anchor: "pr-sidebar",
        title: t(($) => $.github.feature_pr_sidebar_label),
        description: t(($) => $.github.feature_pr_sidebar_description),
      },
      {
        tab: "code",
        anchor: "auto-link",
        title: t(($) => $.github.feature_auto_link_label),
        description: t(($) => $.github.feature_auto_link_description, {
          example: "MUL-123",
        }),
      },
      {
        tab: "code",
        anchor: "co-author",
        title: t(($) => $.github.feature_co_author_label),
      },
      {
        tab: "code",
        anchor: "pr-merge-status",
        title: t(($) => $.pr_merge_status.label),
        description: t(($) => $.pr_merge_status.description),
      },
      ...CHANNEL_INTEGRATIONS.map((channel) => ({
        tab: "channels",
        integration: channel,
        title: t(($) => $[channel].section_title),
        description: t(($) => $[channel].page_description),
      })),
      {
        tab: "mcp",
        title: t(($) => $.page.tabs.mcp),
        description: t(($) => $.mcp.description),
      },
      {
        tab: "multica-mcp",
        title: t(($) => $.page.tabs.multica_mcp),
        description: t(($) => $.multica_mcp.description),
      },
    ];
    // Rows without an anchor describe a whole page: fold their copy into the
    // page entry so each page is indexed once, with its description.
    const pageDescriptions = new Map(
      rows
        .filter((row) => !row.anchor && !row.integration)
        .map((row) => [row.tab, row.description]),
    );
    const pageEntries: SettingsSearchIndexEntry[] = pages.map((page) => ({
      tab: page.value,
      title: page.label,
      description: pageDescriptions.get(page.value),
    }));
    return [
      ...pageEntries,
      ...rows.filter((row) => row.anchor || row.integration),
    ].filter((entry) => visible.has(entry.tab));
  }, [pages, t, commentsOn]);
}
