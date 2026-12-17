"use client";

import { use, useEffect, useRef, useState, type ReactNode } from "react";
import { Archive, ArchiveRestore, ChevronDown, Gauge, Monitor, MoreHorizontal, Pencil, Settings2, Trash2 } from "@multica/ui/icons";
import { SidebarToggleIcon } from "@multica/ui/components/ui/sidebar";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { IconButton } from "@multica/ui/components/common/icon-button";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@multica/ui/components/ui/dropdown-menu";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { useWorkspacePaths } from "@multica/core/paths";
import {
  useUpdateChatSession,
  useDeleteChatSession,
  useSetChatSessionArchived,
} from "@multica/core/chat/mutations";
import { useChatStore } from "@multica/core/chat";
import type { Agent, ChatSession } from "@multica/core/types";
import { isImeComposing } from "@multica/core/utils";
import { ActorAvatar } from "../../common/actor-avatar";
import { useAppShell } from "../../layout/app-shell-context";
import { BreadcrumbHeader } from "../../layout/breadcrumb-header";
import { V1AgentSidebarMenuItem } from "../../layout/v1-agent-sidebar-toggle";
import { useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { ActionShortcutKeycaps } from "../../common/shortcut-keycaps";
import { useSaveOnLeave } from "../../common/use-save-on-leave";
import { ChatPreviewDockContext } from "../../editor/preview-dock";
import { useRightSidebarShortcut } from "../../layout/animated-right-sidebar";
import { ChatAutomationButton } from "./chat-automation-button";
import { ChatWakeupHeaderButton, useChatWakeups } from "./chat-wakeups";
import { ChatTopicContextDialog } from "./chat-topic-context-dialog";
import { useChatTopicsEnabled } from "./use-chat-topics";

/**
 * Per-session header for the conversation pane, read as a breadcrumb: the
 * agent the chat belongs to (a link to its page), then the chat's own title,
 * which renames in place. The ⋯ menu holds the session actions.
 */
export function ChatSessionHeader({
  session,
  agent,
  agentLoading,
  onArchive,
  leading,
  topicsControl,
}: {
  session: ChatSession;
  agent: Agent | null;
  agentLoading?: boolean;
  // Archiving the open conversation must move the pane off it (advance to the
  // next chat on desktop, back to the list on mobile), so the parent owns it —
  // see ChatPage.handleArchive. Falls back to a plain status flip if unwired.
  onArchive?: (session: ChatSession) => void;
  /**
   * Far-left control: the nav toggle while the list is collapsed, or the way
   * back to the list at compact widths. Nothing renders there without one.
   */
  leading?: ReactNode;
  /** The topics rail toggle, when this chat offers topics. */
  topicsControl?: ReactNode;
}) {
  const { t } = useT("chat");
  const { t: tCommon } = useT("common");
  const wsPaths = useWorkspacePaths();
  const { push, openInDesktop } = useNavigation();
  const updateSession = useUpdateChatSession();
  const deleteSession = useDeleteChatSession();
  const setArchived = useSetChatSessionArchived();
  const setActiveSession = useChatStore((s) => s.setActiveSession);
  const wakeups = useChatWakeups(session.id);
  const v1Enabled = useAppShell()?.v1Enabled ?? false;
  // The same rule as the topics rail: the flag is on and the server
  // offers topics for this chat.
  const topicsEnabled = useChatTopicsEnabled(session);

  const isArchived = session.status === "archived";

  const [editing, setEditing] = useState(false);
  const [titleMenuOpen, setTitleMenuOpen] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [topicContextOpen, setTopicContextOpen] = useState(false);
  const menuTriggerRef = useRef<HTMLButtonElement>(null);
  const [draft, setDraft] = useState(session.title ?? "");
  const inputRef = useRef<HTMLInputElement>(null);
  const isComposingRef = useRef(false);
  // A browser can blur the input before it emits compositionend. Remember
  // that intent so the final composed value is committed, not the draft.
  const commitAfterCompositionRef = useRef(false);
  const blurCommitTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  useSaveOnLeave(() => inputRef.current?.blur());

  const title = session.title?.trim() || t(($) => $.window.untitled);

  useEffect(() => {
    clearPendingBlurCommit();
    isComposingRef.current = false;
    commitAfterCompositionRef.current = false;
    setEditing(false);
    setTitleMenuOpen(false);
    setConfirmDelete(false);
    setTopicContextOpen(false);
    setDraft(session.title ?? "");
    // eslint-disable-next-line react-hooks/exhaustive-deps -- reset transient header UI only when switching sessions
  }, [session.id]);

  useEffect(() => {
    if (editing) {
      inputRef.current?.focus();
      inputRef.current?.select();
    }
  }, [editing]);

  useEffect(
    () => () => {
      if (blurCommitTimeoutRef.current !== null) {
        clearTimeout(blurCommitTimeoutRef.current);
      }
    },
    [],
  );

  const clearPendingBlurCommit = () => {
    if (blurCommitTimeoutRef.current === null) return;
    clearTimeout(blurCommitTimeoutRef.current);
    blurCommitTimeoutRef.current = null;
  };

  const startRename = () => {
    clearPendingBlurCommit();
    isComposingRef.current = false;
    commitAfterCompositionRef.current = false;
    setTitleMenuOpen(false);
    setDraft(session.title ?? "");
    setEditing(true);
  };

  const commitRename = (raw = draft) => {
    clearPendingBlurCommit();
    isComposingRef.current = false;
    commitAfterCompositionRef.current = false;
    setEditing(false);
    const trimmed = raw.trim();
    if (!trimmed || trimmed === session.title) return;
    updateSession.mutate({ sessionId: session.id, title: trimmed });
  };

  const doDelete = () => {
    setConfirmDelete(false);
    setActiveSession(null);
    deleteSession.mutate(session.id);
  };

  const doArchive = () =>
    onArchive
      ? onArchive(session)
      : setArchived.mutate({ sessionId: session.id, archived: true });
  const doUnarchive = () => setArchived.mutate({ sessionId: session.id, archived: false });

  const sessionMenuItems = (
    <>
      <DropdownMenuItem onClick={startRename}>
        <Pencil className="h-4 w-4" />
        {t(($) => $.header.rename)}
      </DropdownMenuItem>
      {agent && (
        <DropdownMenuItem
          onClick={() => push(`${wsPaths.agentDetail(agent.id)}?view=general`)}
        >
          <Settings2 className="h-4 w-4" />
          {t(($) => $.header.agent_settings)}
        </DropdownMenuItem>
      )}
      {topicsEnabled && (
        <DropdownMenuItem onClick={() => setTopicContextOpen(true)}>
          <Gauge className="h-4 w-4" />
          {t(($) => $.topics.context.menu)}
        </DropdownMenuItem>
      )}
      {agent && !session.is_project_main && (
        <V1AgentSidebarMenuItem
          entry={{ kind: "agent", agent }}
          iconClassName="h-4 w-4"
        />
      )}
      {openInDesktop && (
        <DropdownMenuItem
          onClick={() => openInDesktop(wsPaths.chatSession(session.id))}
        >
          <Monitor className="h-4 w-4" />
          {tCommon(($) => $.navigation.open_in_desktop)}
        </DropdownMenuItem>
      )}
      <DropdownMenuSeparator />
      {isArchived ? (
        <>
          <DropdownMenuItem onClick={doUnarchive}>
            <ArchiveRestore className="h-4 w-4" />
            {t(($) => $.header.unarchive)}
          </DropdownMenuItem>
          {/* Hard delete is offered only once a chat is archived. */}
          <DropdownMenuItem variant="destructive" onClick={() => setConfirmDelete(true)}>
            <Trash2 className="h-4 w-4" />
            {t(($) => $.header.delete)}
          </DropdownMenuItem>
        </>
      ) : (
        <DropdownMenuItem onClick={doArchive}>
          <Archive className="h-4 w-4" />
          {t(($) => $.header.archive)}
        </DropdownMenuItem>
      )}
    </>
  );

  const leaf = editing ? (
    <input
      ref={inputRef}
      value={draft}
      maxLength={200}
      aria-label={t(($) => $.header.rename)}
      onChange={(e) => setDraft(e.target.value)}
      onCompositionStart={() => {
        isComposingRef.current = true;
      }}
      onCompositionEnd={(e) => {
        isComposingRef.current = false;
        if (!commitAfterCompositionRef.current) return;
        commitRename(e.currentTarget.value);
      }}
      onBlur={(e) => {
        if (isComposingRef.current) {
          commitAfterCompositionRef.current = true;
          const input = e.currentTarget;
          // Let a compositionend queued by the same focus change win.
          // If it never arrives, commit on the next task instead of
          // leaving an unfocused editor open indefinitely.
          clearPendingBlurCommit();
          blurCommitTimeoutRef.current = setTimeout(() => {
            if (!commitAfterCompositionRef.current) return;
            // Without compositionend, the current DOM value is not
            // known to be final. Close without persisting a partial
            // composition instead of recreating the original bug.
            if (isComposingRef.current) {
              clearPendingBlurCommit();
              isComposingRef.current = false;
              commitAfterCompositionRef.current = false;
              setEditing(false);
              return;
            }
            commitRename(input.value);
          }, 0);
          return;
        }
        commitRename(e.currentTarget.value);
      }}
      onKeyDown={(e) => {
        if (isImeComposing(e)) return;
        if (e.key === "Enter") {
          e.preventDefault();
          commitRename();
        } else if (e.key === "Escape") {
          e.preventDefault();
          clearPendingBlurCommit();
          isComposingRef.current = false;
          commitAfterCompositionRef.current = false;
          setEditing(false);
        }
      }}
      className="min-w-0 max-w-96 flex-1 rounded-sm bg-background px-1 py-0.5 text-body font-medium outline-none ring-1 ring-border focus-visible:ring-brand"
    />
  ) : (
    <DropdownMenu modal={false} open={titleMenuOpen} onOpenChange={setTitleMenuOpen}>
      <TooltipHint label={t(($) => $.header.title_menu_hint)}>
        <DropdownMenuTrigger
          render={
            <button
              type="button"
              onDoubleClick={(e) => {
                e.preventDefault();
                e.stopPropagation();
                startRename();
              }}
              className="inline-flex min-w-0 max-w-full items-center gap-1 rounded-sm px-1 py-0.5 text-left text-body font-medium text-foreground outline-none transition-colors hover:bg-surface-hover focus-visible:bg-surface-hover"
            />
          }
        >
          <span className="min-w-0 truncate">{title}</span>
          <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        </DropdownMenuTrigger>
      </TooltipHint>
      <DropdownMenuContent align="start" className="w-auto">
        {sessionMenuItems}
      </DropdownMenuContent>
    </DropdownMenu>
  );

  return (
    <>
      <BreadcrumbHeader
        leading={leading ?? false}
        segments={
          agent
            ? [
                {
                  href: wsPaths.agentDetail(agent.id),
                  label: (
                    <>
                      <ActorAvatar
                        actorType="agent"
                        actorId={agent.id}
                        size="sm"
                        profileLink={false}
                        showStatusDot
                      />
                      <span className="truncate">{agent.name}</span>
                    </>
                  ),
                  className: "flex min-w-0 max-w-48 shrink items-center gap-1.5",
                },
              ]
            : []
        }
        leaf={agentLoading && !agent ? <Skeleton className="h-5 w-40" /> : leaf}
        actions={
          <div className="flex items-center gap-0.5">
          {topicsControl}
          {v1Enabled ? (
            <ChatAutomationButton sessionId={session.id} wakeups={wakeups} agentId={session.agent_id} />
          ) : (
            <ChatWakeupHeaderButton sessionId={session.id} wakeups={wakeups} />
          )}
          <DropdownMenu>
            <DropdownMenuTrigger
              ref={menuTriggerRef}
              render={
                <IconButton
                  label={tCommon(($) => $.more_actions)}
                  tooltipSide="bottom"
                  className="text-muted-foreground"
                />
              }
            >
              <MoreHorizontal className="h-4 w-4" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-auto">
              {sessionMenuItems}
            </DropdownMenuContent>
          </DropdownMenu>
          <ChatSidebarToggle />
          </div>
        }
      />

      {topicsEnabled && (
        <ChatTopicContextDialog
          open={topicContextOpen}
          onOpenChange={setTopicContextOpen}
          session={session}
          finalFocus={menuTriggerRef}
        />
      )}

      <AlertDialog open={confirmDelete} onOpenChange={setConfirmDelete}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.session_history.delete_dialog.title)}</AlertDialogTitle>
            <AlertDialogDescription>{title}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t(($) => $.session_history.delete_dialog.cancel)}</AlertDialogCancel>
            <AlertDialogAction
              onClick={doDelete}
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
            >
              {t(($) => $.session_history.delete_dialog.confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}

function ChatSidebarToggle() {
  const dock = use(ChatPreviewDockContext);
  return dock && (dock.active || dock.hasDetails) ? (
    <SidebarButton collapsed={dock.collapsed} onToggle={dock.toggle} />
  ) : null;
}

function SidebarButton({ collapsed, onToggle }: { collapsed: boolean; onToggle: () => void }) {
  const { t } = useT("issues");
  const ref = useRef<HTMLButtonElement>(null);
  useRightSidebarShortcut(ref, onToggle);
  return (
    <IconButton
      ref={ref}
      label={t(($) => $.detail.sidebar_tooltip)}
      shortcut={<ActionShortcutKeycaps action="toggleRightSidebar" />}
      tooltipSide="bottom"
      variant="ghost"
      className={collapsed ? "text-muted-foreground" : "text-foreground"}
      aria-expanded={!collapsed}
      data-sidebar-open={!collapsed ? "true" : "false"}
      onClick={onToggle}
    >
      <SidebarToggleIcon side="right" open={!collapsed} />
    </IconButton>
  );
}
