"use client";

import {
  forwardRef,
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
  type ReactNode,
} from "react";
import { useMutationState, useQueryClient } from "@tanstack/react-query";
import { useDefaultLayout } from "react-resizable-panels";
import { toast } from "sonner";
import {
  ChevronRight,
  Hash,
  Layers,
  ListTree,
  Loader2,
  MessagesSquare,
  MoreHorizontal,
  X,
} from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Popover, PopoverContent } from "@multica/ui/components/ui/popover";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import {
  ResizableHandle,
  ResizablePanel,
  ResizablePanelGroup,
} from "@multica/ui/components/ui/resizable";
import { Sheet, SheetContent, SheetTitle } from "@multica/ui/components/ui/sheet";
import { useIsMobile } from "@multica/ui/hooks/use-mobile";
import { cn } from "@multica/ui/lib/utils";
import { isImeComposing } from "@multica/core/utils";
import {
  chatTopicKeys,
  GENERAL_TOPIC,
  useCreateChatTopic,
  useMergeChatTopic,
  useUpdateChatTopic,
} from "@multica/core/chat/topics";
import { prefetchChatMessagesPage } from "@multica/core/chat/queries";
import type { ChatTopic } from "@multica/core/types";
import { useT } from "../../i18n";
import {
  AnimatedRightSidebar,
  getAnimatedRightSidebarInitialOpen,
  rightSidebarPanelMotionProps,
  useAnimatedRightSidebarState,
  useRightSidebarShortcut,
} from "../../layout/animated-right-sidebar";
import { ChatTopicNotes } from "./chat-topic-notes";
import { ChatTopicPickerPanel, topicLabel } from "./chat-topic-picker";
import { useChatTopics, type ChatTopicFilter } from "./use-chat-topics";
import { useFormatTimeAgo } from "./use-format-time-ago";

const RAIL_LAYOUT_ID = "chat-topics-rail";
/** The rail's default width in pixels, the same as the issue sidebar. */
const RAIL_DEFAULT_SIZE = 320;

// ─── Open / close ─────────────────────────────────────────────────────────

/**
 * Open state of the topics rail, shared by the header button (outside the
 * split) and the split itself. Desktop uses the issue page's animated,
 * resizable right panel and remembers its size and open state; compact
 * widths use a sheet. Opening moves focus into the rail; closing it from
 * inside returns focus to the header button. A new `selection` opens the
 * desktop panel without moving focus.
 */
export function useChatTopicsRail({ selection }: { selection: ChatTopicFilter }) {
  const isMobile = useIsMobile();
  const { defaultLayout, onLayoutChanged } = useDefaultLayout({ id: RAIL_LAYOUT_ID });
  const buttonRef = useRef<HTMLButtonElement | null>(null);
  const shortcutTargetRef = useRef<HTMLDivElement | null>(null);
  const [focusRequest, setFocusRequest] = useState(0);
  const desktop = useAnimatedRightSidebarState(
    !!selection || getAnimatedRightSidebarInitialOpen(false, defaultLayout),
  );
  const [mobileOpen, setMobileOpen] = useState(false);
  // expand() restores a panel's most recent size, which is its minimum when it
  // has never been open. The first open without a saved layout uses the default.
  const openedRef = useRef(
    desktop.open || (typeof defaultLayout?.sidebar === "number" && defaultLayout.sidebar > 0),
  );
  const open = isMobile ? mobileOpen : desktop.open;
  const { toggle: toggleDesktop, panelRef } = desktop;

  const setOpen = useCallback(
    (
      next: boolean,
      { returnFocus = false, focus = true }: { returnFocus?: boolean; focus?: boolean } = {},
    ) => {
      if (next && focus) setFocusRequest((n) => n + 1);
      if (isMobile) {
        setMobileOpen(next);
      } else {
        const panel = panelRef.current;
        // A collapsed panel is closed; act only when the state changes.
        const changes = panel !== null && panel.isCollapsed() === next;
        if (panel && changes) {
          toggleDesktop();
          if (next && !openedRef.current) panel.resize(RAIL_DEFAULT_SIZE);
          if (next) openedRef.current = true;
        }
      }
      if (!next && returnFocus) {
        window.requestAnimationFrame(() => buttonRef.current?.focus());
      }
    },
    [isMobile, panelRef, toggleDesktop],
  );
  const toggle = useCallback(() => setOpen(!open), [open, setOpen]);
  // On a cold topic link the selection resolves in the same commit that adds
  // the panel to the group, and the group answers for a panel only after it
  // has re-rendered with it. Wait a frame, or the panel's handle throws.
  useEffect(() => {
    if (!selection || isMobile) return;
    const frame = window.requestAnimationFrame(() => setOpen(true, { focus: false }));
    return () => window.cancelAnimationFrame(frame);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- open on a new selection, not on a layout change
  }, [selection, setOpen]);
  useRightSidebarShortcut(shortcutTargetRef, toggle);

  return {
    open,
    isMobile,
    mobileOpen,
    setMobileOpen,
    desktop,
    defaultLayout,
    onLayoutChanged,
    buttonRef,
    shortcutTargetRef,
    focusRequest,
    setOpen,
    toggle,
  };
}

export type ChatTopicsRailController = ReturnType<typeof useChatTopicsRail>;

/**
 * The conversation beside the topics rail. A null rail (a new chat, or one
 * that offers no topics) leaves the conversation alone in the same tree, so
 * it stays mounted when the rail arrives with the chat's first message.
 */
export function ChatTopicsSplit({
  rail,
  railLabel,
  controller,
  children,
}: {
  rail: ReactNode;
  railLabel: string;
  controller: ChatTopicsRailController;
  children: ReactNode;
}) {
  const { isMobile, desktop } = controller;
  const showsPanel = !isMobile && rail !== null;
  return (
    <div ref={controller.shortcutTargetRef} className="flex min-h-0 flex-1 flex-col">
      <ResizablePanelGroup
        orientation="horizontal"
        className="min-h-0 flex-1"
        defaultLayout={showsPanel ? controller.defaultLayout : undefined}
        // Without its panel the layout says nothing about the rail's size.
        onLayoutChanged={showsPanel ? controller.onLayoutChanged : undefined}
      >
        <ResizablePanel id="content" minSize="50%">
          <div className="@container flex h-full min-h-0 flex-col">{children}</div>
        </ResizablePanel>
        {showsPanel && <ResizableHandle />}
        {showsPanel && (
          <ResizablePanel
            id="sidebar"
            {...rightSidebarPanelMotionProps}
            defaultSize={desktop.defaultOpen ? RAIL_DEFAULT_SIZE : 0}
            minSize={240}
            maxSize={420}
            collapsible
            groupResizeBehavior="preserve-pixel-size"
            panelRef={desktop.panelRef}
            onResize={desktop.handleResize}
          >
            <AnimatedRightSidebar
              open={desktop.open}
              contentRef={desktop.contentRef}
              contentClassName="flex min-h-full flex-col px-2 pt-3 pb-4"
            >
              {rail}
            </AnimatedRightSidebar>
          </ResizablePanel>
        )}
      </ResizablePanelGroup>
      {isMobile && rail !== null && (
        <Sheet open={controller.mobileOpen} onOpenChange={controller.setMobileOpen}>
          <SheetContent side="right" showCloseButton={false} className="w-[300px] overflow-y-auto px-2 py-4">
            <SheetTitle className="sr-only">{railLabel}</SheetTitle>
            {rail}
          </SheetContent>
        </Sheet>
      )}
    </div>
  );
}

/**
 * "Topics" in the session header, with the number of open topics. Reads the
 * list itself so a topic change re-renders only this button, not the page.
 */
export const ChatTopicsHeaderButton = forwardRef<
  HTMLButtonElement,
  { sessionId: string; open: boolean; onToggle: () => void }
>(function ChatTopicsHeaderButton({ sessionId, open, onToggle }, ref) {
  const { t } = useT("chat");
  const openCount = useChatTopics(sessionId, true).open.length;
  return (
    <button
      ref={ref}
      type="button"
      data-slot="chat-topics-button"
      aria-expanded={open}
      onClick={onToggle}
      className={cn(
        "flex h-7 items-center gap-1 rounded-md px-1.5 text-caption text-muted-foreground outline-none transition-colors hover:bg-accent focus-visible:ring-1 focus-visible:ring-brand",
        open && "bg-accent text-foreground",
      )}
    >
      <ListTree aria-hidden className="size-3.5" />
      <span>{t(($) => $.topics.button)}</span>
      {openCount > 0 && (
        <span className="rounded-sm bg-muted px-1 tabular-nums text-foreground">{openCount}</span>
      )}
    </button>
  );
});

// ─── The rail ─────────────────────────────────────────────────────────────

type RailOption =
  | { kind: "all"; id: string }
  | { kind: "general"; id: string }
  | { kind: "topic"; id: string; topic: ChatTopic };

function optionValue(option: RailOption): ChatTopicFilter {
  if (option.kind === "all") return null;
  if (option.kind === "general") return GENERAL_TOPIC;
  return option.topic.id;
}

/**
 * The chat's topics: "All messages", "General", the open topics and a
 * collapsed "Closed" group, with a "New topic" input on top and the selected
 * topic's notes below. Each group is a listbox: arrow keys, Home and End move,
 * Enter selects, F2 renames the active topic, and Shift+F10 (or the menu key,
 * or a right click) opens the topic's actions: rename, close or reopen, and
 * merge into another open topic.
 */
export function ChatTopicsRail({
  sessionId,
  filter,
  onFilterChange,
  onPick,
  onClose,
  focusRequest,
  readOnly = false,
}: {
  sessionId: string;
  filter: ChatTopicFilter;
  /** The view follows the rail: a new topic, a merge, a topic whose actions open. */
  onFilterChange: (filter: ChatTopicFilter) => void;
  /** The person picked a row (a click, Enter or Space) to read or continue it. */
  onPick: (filter: ChatTopicFilter) => void;
  onClose: () => void;
  /** Bumped when the rail opens; focus moves into the list. */
  focusRequest: number;
  readOnly?: boolean;
}) {
  const { t } = useT("chat");
  const { open, closed } = useChatTopics(sessionId, true);
  const createTopic = useCreateChatTopic();
  const updateTopic = useUpdateChatTopic();
  const mergeTopic = useMergeChatTopic();
  const qc = useQueryClient();
  // Warm a filter's first page as its row is pointed at or reached by the
  // keyboard, so selecting it usually renders from cache.
  const prefetch = (option: RailOption) => {
    void prefetchChatMessagesPage(qc, sessionId, optionValue(option));
  };
  const [draft, setDraft] = useState("");
  const [actionsOpen, setActionsOpen] = useState(false);
  const [mergeOpen, setMergeOpen] = useState(false);
  // "Merge into..." waits for the menu to finish closing, so the menu's
  // focus return to its button doesn't close the picker straight away.
  const mergeAfterMenuRef = useRef(false);
  // A topic whose actions menu opens as soon as it is the selected one.
  const [actionsRequest, setActionsRequest] = useState<string | null>(null);
  const actionsButtonRef = useRef<HTMLButtonElement | null>(null);
  const filterRef = useRef(filter);
  useEffect(() => {
    filterRef.current = filter;
  }, [filter]);
  const [closedExpanded, setClosedExpanded] = useState(false);
  const [renamingId, setRenamingId] = useState<string | null>(null);
  const mainListRef = useRef<HTMLDivElement | null>(null);
  const selectedTopic = [...open, ...closed].find((topic) => topic.id === filter) ?? null;
  // Instant feedback while the server allocates the topic's number.
  const pendingTitles = useMutationState({
    filters: { mutationKey: chatTopicKeys.create(), status: "pending" },
    select: (mutation) => mutation.state.variables as { sessionId: string; title: string } | undefined,
  }).flatMap((vars) => (vars?.sessionId === sessionId ? [vars.title] : []));
  // Merges are not optimistic: the source row shows it is busy until the
  // server has moved its messages.
  const mergingIds = new Set(
    useMutationState({
      filters: { mutationKey: chatTopicKeys.merge(), status: "pending" },
      select: (mutation) => mutation.state.variables as { sessionId: string; topicId: string } | undefined,
    }).flatMap((vars) => (vars?.sessionId === sessionId ? [vars.topicId] : [])),
  );
  const mergeTargets = selectedTopic ? open.filter((topic) => topic.id !== selectedTopic.id) : [];

  useEffect(() => {
    if (actionsRequest && selectedTopic?.id === actionsRequest) {
      setActionsRequest(null);
      setActionsOpen(true);
    }
  }, [actionsRequest, selectedTopic?.id]);

  useEffect(() => {
    if (focusRequest > 0) mainListRef.current?.focus({ preventScroll: true });
  }, [focusRequest]);

  // A closed topic picked from the URL or a chip opens its group.
  useEffect(() => {
    if (selectedTopic?.status === "closed") setClosedExpanded(true);
  }, [selectedTopic?.status]);

  const create = () => {
    const title = draft.trim();
    if (!title) return;
    setDraft("");
    createTopic.mutateAsync({ sessionId, title }).then(
      (topic) => onFilterChange(topic.id),
      () => {
        setDraft((current) => current || title);
        toast.error(t(($) => $.topics.create_failed));
      },
    );
  };

  const rename = (topic: ChatTopic, title: string) => {
    setRenamingId(null);
    const trimmed = title.trim();
    window.requestAnimationFrame(() => mainListRef.current?.focus({ preventScroll: true }));
    if (!trimmed || trimmed === topic.title) return;
    updateTopic
      .mutateAsync({ sessionId, topicId: topic.id, title: trimmed })
      .catch(() => toast.error(t(($) => $.topics.rename_failed)));
  };

  const openActions = (option: RailOption) => {
    if (readOnly || option.kind !== "topic") return;
    if (filter !== option.topic.id) onFilterChange(option.topic.id);
    setActionsRequest(option.topic.id);
  };

  const closeMerge = () => {
    setMergeOpen(false);
    window.requestAnimationFrame(() => actionsButtonRef.current?.focus());
  };

  const merge = (source: ChatTopic, intoTopicId: string) => {
    closeMerge();
    // Merging the selected topic selects the target in the same update, so
    // the conversation never shows an empty, unselected view while the server
    // moves the messages; a failed merge goes back to the source.
    const follow = filterRef.current === source.id;
    if (follow) {
      filterRef.current = intoTopicId;
      onFilterChange(intoTopicId);
    }
    mergeTopic.mutateAsync({ sessionId, topicId: source.id, intoTopicId }).then(
      (target) => {
        if (follow && filterRef.current === intoTopicId && target.id !== intoTopicId) {
          onFilterChange(target.id);
        }
      },
      () => {
        if (follow && filterRef.current === intoTopicId) {
          filterRef.current = source.id;
          onFilterChange(source.id);
        }
        toast.error(t(($) => $.topics.merge_failed));
      },
    );
  };

  const setStatus = (topic: ChatTopic, status: "open" | "closed") => {
    updateTopic
      .mutateAsync({ sessionId, topicId: topic.id, status })
      .catch(() => toast.error(t(($) => $.topics.status_failed)));
  };

  const mainOptions: RailOption[] = [
    { kind: "all", id: "all" },
    { kind: "general", id: "general" },
    ...open.map((topic) => ({ kind: "topic" as const, id: topic.id, topic })),
  ];
  const closedOptions: RailOption[] = closed.map((topic) => ({ kind: "topic" as const, id: topic.id, topic }));

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === "Escape" && !event.defaultPrevented) {
      event.preventDefault();
      onClose();
    }
  };

  return (
    <div data-slot="chat-topics-rail" className="flex min-h-0 flex-1 flex-col gap-2" onKeyDown={onKeyDown}>
      <div className="flex h-7 shrink-0 items-center justify-between px-1">
        <h2 className="text-caption font-medium text-muted-foreground">{t(($) => $.topics.rail_title)}</h2>
        <IconButton
          label={t(($) => $.topics.close_rail)}
          size="icon-xs"
          className="text-muted-foreground"
          onClick={onClose}
        >
          <X aria-hidden />
        </IconButton>
      </div>

      {!readOnly && (
        <input
          value={draft}
          maxLength={120}
          aria-label={t(($) => $.topics.new_topic)}
          placeholder={t(($) => $.topics.new_topic_placeholder)}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (isImeComposing(e)) return;
            if (e.key === "Enter") {
              e.preventDefault();
              create();
            }
          }}
          className="mx-1 shrink-0 rounded-md bg-background px-2 py-1 text-body outline-none ring-1 ring-border placeholder:text-muted-foreground focus-visible:ring-brand"
        />
      )}

      <RailListbox
        ref={mainListRef}
        label={t(($) => $.topics.list_label)}
        options={mainOptions}
        filter={filter}
        onSelect={(option) => onPick(optionValue(option))}
        onRename={readOnly ? undefined : (option) => setRenamingId(option.id)}
        onOpenActions={readOnly ? undefined : openActions}
        busyIds={mergingIds}
        onPrefetch={prefetch}
        renamingId={renamingId}
        onRenameCommit={rename}
        onRenameCancel={() => {
          setRenamingId(null);
          mainListRef.current?.focus({ preventScroll: true });
        }}
        pending={pendingTitles}
      />

      {closedOptions.length > 0 && (
        <div className="shrink-0">
          <button
            type="button"
            aria-expanded={closedExpanded}
            onClick={() => setClosedExpanded((value) => !value)}
            className="flex w-full items-center gap-1 rounded-md px-2 py-1 text-caption text-muted-foreground outline-none transition-colors hover:bg-accent focus-visible:ring-1 focus-visible:ring-brand"
          >
            <ChevronRight
              aria-hidden
              className={cn("size-3 shrink-0 transition-[rotate] duration-150 ease-ui-out motion-reduce:transition-none", closedExpanded && "rotate-90")}
            />
            {t(($) => $.topics.closed_group)}
            <span className="tabular-nums">{closedOptions.length}</span>
          </button>
          {closedExpanded && (
            <RailListbox
              label={t(($) => $.topics.closed_group)}
              options={closedOptions}
              filter={filter}
              onSelect={(option) => onPick(optionValue(option))}
              onRename={readOnly ? undefined : (option) => setRenamingId(option.id)}
              onOpenActions={readOnly ? undefined : openActions}
              busyIds={mergingIds}
              onPrefetch={prefetch}
              renamingId={renamingId}
              onRenameCommit={rename}
              onRenameCancel={() => setRenamingId(null)}
            />
          )}
        </div>
      )}

      {selectedTopic && (
        <section
          aria-label={`${selectedTopic.ref} ${selectedTopic.title}`}
          className="mt-1 flex shrink-0 flex-col gap-2 border-t border-surface-border px-1 pt-2"
        >
          <div className="flex min-w-0 items-center gap-1">
            <Hash aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="shrink-0 text-caption tabular-nums text-muted-foreground">{selectedTopic.ref}</span>
            <TruncatedTooltip content={selectedTopic.title} focusable>
              <span className="min-w-0 flex-1 truncate text-body font-medium">{selectedTopic.title}</span>
            </TruncatedTooltip>
            {!readOnly && (
              <DropdownMenu
                open={actionsOpen}
                onOpenChange={setActionsOpen}
                onOpenChangeComplete={(isOpen) => {
                  if (isOpen || !mergeAfterMenuRef.current) return;
                  mergeAfterMenuRef.current = false;
                  setMergeOpen(true);
                }}
              >
                <DropdownMenuTrigger
                  ref={actionsButtonRef}
                  render={
                    <IconButton
                      label={t(($) => $.topics.topic_actions)}
                      size="icon-xs"
                      className="ml-auto shrink-0 text-muted-foreground"
                    />
                  }
                >
                  <MoreHorizontal aria-hidden />
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-auto">
                  <DropdownMenuItem onClick={() => setRenamingId(selectedTopic.id)}>
                    {t(($) => $.topics.rename)}
                  </DropdownMenuItem>
                  {selectedTopic.status === "open" ? (
                    <DropdownMenuItem onClick={() => setStatus(selectedTopic, "closed")}>
                      {t(($) => $.topics.close_topic)}
                    </DropdownMenuItem>
                  ) : (
                    <DropdownMenuItem onClick={() => setStatus(selectedTopic, "open")}>
                      {t(($) => $.topics.reopen_topic)}
                    </DropdownMenuItem>
                  )}
                  {mergeTargets.length > 0 && (
                    <DropdownMenuItem
                      disabled={mergingIds.has(selectedTopic.id)}
                      onClick={() => {
                        mergeAfterMenuRef.current = true;
                      }}
                    >
                      {t(($) => $.topics.merge_into)}
                    </DropdownMenuItem>
                  )}
                </DropdownMenuContent>
              </DropdownMenu>
            )}
            {!readOnly && (
              <Popover open={mergeOpen} onOpenChange={(next) => (next ? setMergeOpen(true) : closeMerge())}>
                <PopoverContent anchor={actionsButtonRef} align="end" className="w-64 gap-0 p-0">
                  <ChatTopicPickerPanel
                    open={mergeOpen}
                    topics={mergeTargets}
                    selected=""
                    includeGeneral={false}
                    onSelect={(targetId) => merge(selectedTopic, targetId)}
                    header={
                      <div className="px-2 py-1.5 text-caption font-medium">
                        {t(($) => $.topics.merge_heading, { topic: topicLabel(selectedTopic) })}
                      </div>
                    }
                  />
                </PopoverContent>
              </Popover>
            )}
          </div>
          <ChatTopicNotes
            sessionId={sessionId}
            topicId={selectedTopic.id}
            restartedAt={selectedTopic.restarted_at}
            readOnly={readOnly}
          />
        </section>
      )}
    </div>
  );
}

const RailListbox = forwardRef<
  HTMLDivElement,
  {
    label: string;
    options: RailOption[];
    filter: ChatTopicFilter;
    onSelect: (option: RailOption) => void;
    onRename?: (option: RailOption) => void;
    /** Opens a topic's actions (Shift+F10, the menu key or a right click). */
    onOpenActions?: (option: RailOption) => void;
    /** Topics with a merge in flight. */
    busyIds?: ReadonlySet<string>;
    /** Warms an option's messages: on hover, and as keyboard focus reaches it. */
    onPrefetch?: (option: RailOption) => void;
    renamingId: string | null;
    onRenameCommit: (topic: ChatTopic, title: string) => void;
    onRenameCancel: () => void;
    pending?: string[];
  }
>(function RailListbox(
  {
    label,
    options,
    filter,
    onSelect,
    onRename,
    onOpenActions,
    busyIds,
    onPrefetch,
    renamingId,
    onRenameCommit,
    onRenameCancel,
    pending = [],
  },
  ref,
) {
  const baseId = useId();
  const selectedIndex = options.findIndex((option) => optionValue(option) === filter);
  const [active, setActive] = useState(Math.max(selectedIndex, 0));
  const activeIndex = Math.min(active, options.length - 1);
  const optionId = (index: number) => `${baseId}-option-${index}`;

  // Keep the active row on the selection when the selection moves elsewhere.
  useEffect(() => {
    if (selectedIndex >= 0) setActive(selectedIndex);
  }, [selectedIndex]);

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.target !== event.currentTarget || isImeComposing(event)) return;
    const last = options.length - 1;
    if (event.key === "ContextMenu" || (event.key === "F10" && event.shiftKey)) {
      const option = options[activeIndex];
      if (option?.kind === "topic" && onOpenActions) {
        event.preventDefault();
        onOpenActions(option);
      }
      return;
    }
    let next = activeIndex;
    switch (event.key) {
      case "ArrowDown":
        next = Math.min(activeIndex + 1, last);
        break;
      case "ArrowUp":
        next = Math.max(activeIndex - 1, 0);
        break;
      case "Home":
        next = 0;
        break;
      case "End":
        next = last;
        break;
      case "Enter":
      case " ": {
        event.preventDefault();
        const option = options[activeIndex];
        if (option) onSelect(option);
        return;
      }
      case "F2": {
        const option = options[activeIndex];
        if (option?.kind === "topic" && onRename) {
          event.preventDefault();
          onRename(option);
        }
        return;
      }
      default:
        return;
    }
    event.preventDefault();
    setActive(next);
    const nextOption = options[next];
    if (nextOption) onPrefetch?.(nextOption);
    document.getElementById(optionId(next))?.scrollIntoView({ block: "nearest" });
  };

  return (
    <div
      ref={ref}
      role="listbox"
      tabIndex={0}
      aria-label={label}
      aria-activedescendant={options.length > 0 ? optionId(activeIndex) : undefined}
      onKeyDown={onKeyDown}
      onFocus={(event) => {
        const option = options[activeIndex];
        if (event.target === event.currentTarget && option) onPrefetch?.(option);
      }}
      className="group/listbox flex shrink-0 flex-col gap-px rounded-md outline-none focus-visible:ring-1 focus-visible:ring-brand"
    >
      {options.map((option, index) => (
        <RailRow
          key={option.id}
          id={optionId(index)}
          option={option}
          selected={optionValue(option) === filter}
          active={index === activeIndex}
          renaming={option.kind === "topic" && renamingId === option.id}
          busy={option.kind === "topic" && !!busyIds?.has(option.id)}
          onPointerEnter={onPrefetch ? () => onPrefetch(option) : undefined}
          onSelect={() => {
            setActive(index);
            onSelect(option);
          }}
          onContextMenu={
            option.kind === "topic" && onOpenActions
              ? (event) => {
                  event.preventDefault();
                  setActive(index);
                  onOpenActions(option);
                }
              : undefined
          }
          onRenameCommit={onRenameCommit}
          onRenameCancel={onRenameCancel}
        />
      ))}
      {pending.map((title, index) => (
        <div
          key={`pending-${index}`}
          role="option"
          aria-selected={false}
          aria-disabled
          className="flex min-w-0 items-center gap-1.5 rounded-md px-2 py-1 text-body text-muted-foreground"
        >
          <Loader2 aria-hidden className="size-3.5 shrink-0 animate-spin motion-reduce:animate-none" />
          <span className="min-w-0 truncate">{title}</span>
        </div>
      ))}
    </div>
  );
});

function RailRow({
  id,
  option,
  selected,
  active,
  renaming,
  busy = false,
  onSelect,
  onPointerEnter,
  onContextMenu,
  onRenameCommit,
  onRenameCancel,
}: {
  id: string;
  option: RailOption;
  selected: boolean;
  active: boolean;
  renaming: boolean;
  busy?: boolean;
  onSelect: () => void;
  onPointerEnter?: () => void;
  onContextMenu?: (event: MouseEvent<HTMLDivElement>) => void;
  onRenameCommit: (topic: ChatTopic, title: string) => void;
  onRenameCancel: () => void;
}) {
  const { t } = useT("chat");
  const formatTimeAgo = useFormatTimeAgo();
  const rowClass = cn(
    "flex min-w-0 cursor-pointer items-center gap-1.5 rounded-md px-2 py-1 text-body transition-colors hover:bg-accent",
    selected && "bg-surface-selected text-foreground",
    active && "group-focus-visible/listbox:ring-1 group-focus-visible/listbox:ring-brand",
  );

  if (option.kind !== "topic") {
    const Icon = option.kind === "all" ? Layers : MessagesSquare;
    return (
      <div
        id={id}
        role="option"
        aria-selected={selected}
        onClick={onSelect}
        onPointerEnter={onPointerEnter}
        className={rowClass}
      >
        <Icon aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="min-w-0 truncate">
          {option.kind === "all" ? t(($) => $.topics.all_messages) : t(($) => $.topics.general)}
        </span>
      </div>
    );
  }

  const { topic } = option;
  const time = topic.last_activity_at ? formatTimeAgo(topic.last_activity_at) : "";
  return (
    <div
      id={id}
      role="option"
      aria-selected={selected}
      aria-busy={busy || undefined}
      onClick={renaming ? undefined : onSelect}
      onPointerEnter={onPointerEnter}
      onContextMenu={onContextMenu}
      className={cn(rowClass, topic.status === "closed" && !selected && "text-muted-foreground")}
    >
      {/* The space keeps "T1 Title" apart for screen readers; flex drops it visually. */}
      <span className="shrink-0 text-caption tabular-nums text-muted-foreground">{topic.ref}</span>{" "}
      {renaming ? (
        <RenameInput topic={topic} onCommit={onRenameCommit} onCancel={onRenameCancel} />
      ) : (
        <TruncatedTooltip content={topic.title}>
          <span className="min-w-0 flex-1 truncate">{topic.title}</span>
        </TruncatedTooltip>
      )}
      {!renaming && topic.open_question_count > 0 && (
        <span
          className="shrink-0 rounded-sm bg-warning/15 px-1 text-caption tabular-nums text-foreground"
          aria-label={t(($) => $.topics.open_questions, { count: topic.open_question_count })}
        >
          {topic.open_question_count}
        </span>
      )}
      {busy ? (
        <Loader2
          role="img"
          aria-label={t(($) => $.topics.merging)}
          className="size-3.5 shrink-0 animate-spin text-muted-foreground motion-reduce:animate-none"
        />
      ) : (
        !renaming &&
        time && <span className="shrink-0 text-caption text-muted-foreground">{time}</span>
      )}
    </div>
  );
}

function RenameInput({
  topic,
  onCommit,
  onCancel,
}: {
  topic: ChatTopic;
  onCommit: (topic: ChatTopic, title: string) => void;
  onCancel: () => void;
}) {
  const { t } = useT("chat");
  const [value, setValue] = useState(topic.title);
  const inputRef = useRef<HTMLInputElement>(null);
  const doneRef = useRef(false);
  useEffect(() => {
    inputRef.current?.focus();
    inputRef.current?.select();
  }, []);
  return (
    <input
      ref={inputRef}
      value={value}
      maxLength={120}
      aria-label={t(($) => $.topics.rename)}
      onChange={(e) => setValue(e.target.value)}
      onClick={(e) => e.stopPropagation()}
      onKeyDown={(e) => {
        e.stopPropagation();
        if (isImeComposing(e)) return;
        if (e.key === "Enter") {
          e.preventDefault();
          doneRef.current = true;
          onCommit(topic, value);
        } else if (e.key === "Escape") {
          e.preventDefault();
          doneRef.current = true;
          onCancel();
        }
      }}
      onBlur={() => {
        if (!doneRef.current) onCommit(topic, value);
      }}
      className="min-w-0 flex-1 rounded-sm bg-background px-1 text-body outline-none ring-1 ring-border focus-visible:ring-brand"
    />
  );
}
