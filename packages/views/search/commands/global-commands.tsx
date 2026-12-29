"use client";

import { useMemo, useSyncExternalStore } from "react";
import { toast } from "sonner";
import {
  Archive,
  ArrowLeftRight,
  CheckCheck,
  FolderPlus,
  LayoutTemplate,
  MessageCircleQuestion,
  MessageSquare,
  Palette,
  SquarePen,
  Zap,
} from "@multica/ui/icons";
import { nextContentWidth, useAppearanceStore } from "@multica/core/appearance";
import { useChatStore } from "@multica/core/chat";
import type { CommandBarContext } from "@multica/core/command-bar";
import { useConfigStore } from "@multica/core/config";
import { useArchiveAllReadInbox, useMarkAllInboxRead } from "@multica/core/inbox/mutations";
import { openCreateIssueWithPreference } from "@multica/core/issues/stores";
import { useModalStore } from "@multica/core/modals";
import { useV1LayoutOverride } from "@multica/core/navigation";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { useShortcut } from "@multica/core/shortcuts";
import {
  canUseFloatingChatSurface,
  useCanUseFloatingChatSurface,
} from "../../chat/floating-chat-visibility";
import { useAppShell } from "../../layout/app-shell-context";
import { useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { usePalette } from "../palette-context";
import type { PaletteCommand } from "../types";
import { useFeedbackDisabled } from "../../common/public-links";

const MEMBER_ONLY_COMMAND_IDS = new Set(["new-issue", "chat-with-agent", "new-project", "new-autopilot"]);
const noopSubscribe = () => () => {};

function useOptionalFloatingChatEnabled(): boolean {
  return useSyncExternalStore(
    typeof useChatStore.subscribe === "function" ? useChatStore.subscribe : noopSubscribe,
    () => (typeof useChatStore.getState === "function" ? useChatStore.getState().floatingChatEnabled : true),
    () => true,
  );
}

/**
 * Commands that exist everywhere. `primary` ones form the empty state's New
 * group; the rest surface once the user types.
 */
export function useGlobalCommands(contexts: readonly CommandBarContext[]): PaletteCommand[] {
  const { t } = useT("search");
  const { t: tInbox } = useT("inbox");
  const { t: tSettings } = useT("settings");
  const palette = usePalette();
  const p = useWorkspacePaths();
  const navigation = useNavigation();
  const createIssueShortcut = useShortcut("createIssue");
  const toggleChatShortcut = useShortcut("toggleChat");
  const cyclePageWidthShortcut = useShortcut("cyclePageWidth");
  const markAllRead = useMarkAllInboxRead();
  const archiveAllRead = useArchiveAllReadInbox();
  const themeStoreEnabled = useConfigStore((s) => s.themeStoreEnabled);
  const workspace = useCurrentWorkspace();
  // A guest (MUL-9420) creates nothing and never chats with agents.
  const guest = useIsGuest(workspace?.id);
  const feedbackDisabled = useFeedbackDisabled();

  const projectContext = contexts.find((c) => c.kind === "project");
  const projectId = projectContext?.kind === "project" ? projectContext.project.id : null;
  const inboxContext = contexts.find((c) => c.kind === "inbox");
  const inbox = inboxContext?.kind === "inbox" ? inboxContext : null;
  const { pathname } = navigation;
  const chatPath = p.chat();
  // Read the workspace flag & local override directly too because Desktop
  // mounts SearchCommand outside AppShellProvider.
  const shell = useAppShell();
  const {
    userId,
    v1LayoutEnabled,
    canToggleLayout: workspaceCanToggleLayout,
    toggleLayout,
  } = useV1LayoutOverride(workspace);
  const v1Enabled = shell ? shell.v1Enabled : v1LayoutEnabled;
  const canToggleLayout = shell
    ? shell.workspaceV1 && Boolean(userId)
    : workspaceCanToggleLayout;
  const floatingChatEnabled = useOptionalFloatingChatEnabled();
  const canUseFloatingChat = useCanUseFloatingChatSurface(
    floatingChatEnabled && !v1Enabled,
    pathname,
    chatPath,
  );

  return useMemo<PaletteCommand[]>(() => {
    const commands: PaletteCommand[] = [
      {
        id: "new-issue",
        label: t(($) => $.commands.new_issue),
        icon: SquarePen,
        keywords: ["create issue", "new", "issue", "create", "add", "新建", "任务"],
        shortcut: createIssueShortcut,
        run: () => openCreateIssueWithPreference(projectId ? { project_id: projectId } : undefined),
        primary: true,
      },
      {
        id: "chat-with-agent",
        label: t(($) => $.commands.chat_with_agent),
        icon: MessageSquare,
        keywords: ["chat", "agent", "talk", "ask", "对话", "聊天", "智能体"],
        shortcut: canUseFloatingChat || v1Enabled ? toggleChatShortcut : undefined,
        run: () => {
          // ⌘J opens the floating chat where it is available; elsewhere (Multica 1.0,
          // the Chat page itself, wide touch surfaces without a launcher, or with
          // the overlay turned off) go straight to Chat.
          const chat = useChatStore.getState();
          if (
            !v1Enabled &&
            canUseFloatingChatSurface(chat.floatingChatEnabled, pathname, chatPath)
          ) {
            chat.setOpen(true);
          } else {
            navigation.push(chatPath);
          }
        },
        primary: true,
      },
      {
        id: "new-project",
        label: t(($) => $.commands.new_project),
        icon: FolderPlus,
        keywords: ["create project", "new", "project", "create", "add", "新建", "项目"],
        run: () => useModalStore.getState().open("create-project"),
      },
      {
        id: "new-autopilot",
        label: t(($) => $.commands.new_autopilot),
        icon: Zap,
        keywords: ["create autopilot", "new", "autopilot", "automation", "schedule", "create", "新建", "自动化"],
        run: () => palette.openHostDialog({ type: "new-autopilot" }),
      },
      {
        id: "inbox-mark-all-read",
        label: t(($) => $.inbox.mark_all_read),
        icon: CheckCheck,
        keywords: ["inbox", "read", "all", "收件箱", "已读"],
        run: () => {
          if (inbox) {
            inbox.markAllRead();
            return;
          }
          markAllRead.mutateAsync(undefined).catch((err: unknown) =>
            toast.error(
              err instanceof Error && err.message
                ? err.message
                : tInbox(($) => $.errors.mark_all_read_failed),
            ),
          );
        },
      },
      {
        id: "inbox-archive-all-read",
        label: t(($) => $.inbox.archive_all_read),
        icon: Archive,
        keywords: ["inbox", "archive", "read", "收件箱", "归档"],
        run: () => {
          if (inbox) {
            inbox.archiveAllRead();
            return;
          }
          archiveAllRead.mutateAsync(undefined).catch((err: unknown) =>
            toast.error(
              err instanceof Error && err.message
                ? err.message
                : tInbox(($) => $.errors.archive_all_read_failed),
            ),
          );
        },
      },
      {
        id: "theme",
        label: t(($) => $.commands.change_theme),
        icon: Palette,
        keywords: ["theme", "appearance", "dark", "light", "system", "mode", "color", "colour", "store", "主题", "深色", "浅色", "配色", "商店"],
        page: { type: "theme" },
      },
      ...(themeStoreEnabled
        ? [
            {
              id: "theme-store",
              label: t(($) => $.theme.browse_store),
              icon: Palette,
              keywords: ["theme store", "store", "themes", "appearance", "install", "主题商店", "商店", "主题", "安装"],
              run: () => useModalStore.getState().open("theme-store"),
            },
          ]
        : []),
      {
        id: "cycle-page-width",
        label: t(($) => $.commands.cycle_page_width),
        icon: ArrowLeftRight,
        keywords: ["width", "page width", "wide", "full width", "margin", "compact", "页面宽度", "宽屏", "铺满", "留白", "边距"],
        shortcut: cyclePageWidthShortcut,
        run: () => {
          const state = useAppearanceStore.getState();
          const next = nextContentWidth(state.contentWidth);
          state.set({ contentWidth: next });
          toast(
            tSettings(($) => $.appearance.content_width.switched_toast, {
              width: tSettings(($) => $.appearance.content_width[next]),
            }),
            { id: "content-width-toast" },
          );
        },
      },
      ...(canToggleLayout
        ? [
            {
              id: "toggle-v1-layout",
              label: v1Enabled
                ? t(($) => $.commands.switch_to_classic_layout)
                : t(($) => $.commands.switch_to_new_layout),
              icon: LayoutTemplate,
              keywords: [
                "layout",
                "classic",
                "old",
                "legacy",
                "new",
                "v1",
                "1.0",
                "sidebar",
                "布局",
                "旧版",
                "新版",
                "经典",
                "侧栏",
                "切换",
              ],
              run: toggleLayout,
            },
          ]
        : []),
      {
        id: "feedback",
        label: t(($) => $.commands.send_feedback),
        icon: MessageCircleQuestion,
        keywords: ["feedback", "bug", "report", "support", "反馈"],
        run: () => useModalStore.getState().open("feedback"),
      },
    ];
    const available = feedbackDisabled
      ? commands.filter((command) => command.id !== "feedback")
      : commands;
    return guest
      ? available.filter((command) => !MEMBER_ONLY_COMMAND_IDS.has(command.id))
      : available;
  }, [
    archiveAllRead,
    canToggleLayout,
    canUseFloatingChat,
    chatPath,
    createIssueShortcut,
    cyclePageWidthShortcut,
    feedbackDisabled,
    guest,
    inbox,
    markAllRead,
    navigation,
    palette,
    pathname,
    projectId,
    t,
    tInbox,
    tSettings,
    themeStoreEnabled,
    toggleChatShortcut,
    toggleLayout,
    v1Enabled,
  ]);
}
