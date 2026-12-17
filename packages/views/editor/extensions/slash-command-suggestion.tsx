"use client";

import {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
  type RefObject,
} from "react";
import type { Editor } from "@tiptap/core";
import type { SuggestionOptions } from "@tiptap/suggestion";
import type { Node as ProseMirrorNode } from "@tiptap/pm/model";
import { PluginKey } from "@tiptap/pm/state";
import { closeHistory } from "@tiptap/pm/history";
import { isImeComposing } from "@multica/core/utils";
import { isSlashTriggerBoundaryAfter } from "@multica/core/markdown";
import type { AgentSkillSummary } from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { matchesPinyin } from "./pinyin-match";
import {
  createSuggestionPopupRender,
} from "./suggestion-popup";
import {
  isPickerAcceptKey,
  pickerNavigationDirection,
} from "../../common/picker-keys";
import { isTriggerArmedAt } from "./suggestion-trigger-arming";
import {
  BLOCK_MENU_ITEMS,
  filterBlockMenuItems,
  type BlockMenuItem,
} from "./block-insert-suggestion";
import { insertBlock, type InsertBlockKind, type UploadHandler } from "./block-commands";

const MAX_ITEMS = 20;

/** Known built-in command ids — the keys under editor `slash_command.commands`. */
export type BuiltinCommandKey =
  | "note"
  | "status"
  | "wakeup"
  | "compact"
  | "clear"
  | "new"
  | "plan"
  | "issue"
  | "help";

/** Issue comment keyboard-flow actions triggered directly via `/` without inserting text. */
export type IssueCommandActionKey = "status" | "wakeup";

export interface SlashCommandItem {
  id: string;
  label: string;
  /** Raw description (skill picker / quick actions). Built-in commands use descriptionKey. */
  description?: string;
  /**
   * For built-in commands: the i18n key under editor `slash_command.commands`.
   * When set, the menu renders the translated copy instead of `description`,
   * so the visible string stays localized (the typed `/label` does not).
   */
  descriptionKey?: BuiltinCommandKey;
  /** Optional localized/pinyin search aliases for built-in commands. */
  keywords?: readonly string[];
  /**
   * For Chat control commands: when true, selecting from an otherwise-empty
   * composer executes immediately instead of inserting `/label ` and waiting
   * for a second Enter.
   */
  immediate?: boolean;
  /** Present on block-insert items in the unified Chat `/` menu. */
  block?: BlockMenuItem;
}

interface SlashCommandListProps {
  items: SlashCommandItem[];
  query: string;
  command: (item: SlashCommandItem) => void;
  /**
   * When true, render nothing instead of an empty-state box when there are no
   * matching items. Used by the built-in command menu in issue/doc comments,
   * where `/` is common in prose (paths, dates) and a popup on every slash
   * would be noise. The chat skill picker leaves this false so it can still
   * explain "no skills configured".
   */
  hideOnEmpty?: boolean;
  /** Optional block-insert items appended under a "Blocks" group (issue & doc comments). */
  blocks?: BlockMenuItem[];
}

export interface SlashCommandListRef {
  onKeyDown: (props: { event: KeyboardEvent }) => boolean;
}

export const SlashCommandList = forwardRef<
  SlashCommandListRef,
  SlashCommandListProps
>(function SlashCommandList({ items: baseItems, query, command, hideOnEmpty = false, blocks }, ref) {
  const { t } = useT("editor");
  const blockLabelOf = useCallback(
    (kind: InsertBlockKind) => t(($) => $.block_menu.blocks[kind]),
    [t],
  );
  const items = useMemo(() => {
    if (!blocks || blocks.length === 0) return baseItems;
    const blockItems: SlashCommandItem[] = filterBlockMenuItems(blocks, query, blockLabelOf).map(
      (block) => ({
        id: `${BLOCK_ITEM_PREFIX}${block.kind}`,
        label: blockLabelOf(block.kind),
        block,
      }),
    );
    return baseItems.concat(blockItems);
  }, [baseItems, blocks, query, blockLabelOf]);
  const [selectedIndex, setSelectedIndex] = useState(0);
  const itemRefs = useRef<(HTMLButtonElement | null)[]>([]);

  useEffect(() => {
    setSelectedIndex(0);
  }, [items]);

  useEffect(() => {
    itemRefs.current[selectedIndex]?.scrollIntoView({ block: "nearest" });
  }, [selectedIndex]);

  const selectItem = useCallback(
    (index: number) => {
      const item = items[index];
      if (!item) return;
      command(item);
    },
    [items, command],
  );

  useImperativeHandle(ref, () => ({
    onKeyDown: ({ event }) => {
      if (isImeComposing(event)) return false;
      // Arrow keys plus the Ctrl+N/J/P/K aliases the command bar accepts —
      // see pickerNavigationDirection.
      const direction = pickerNavigationDirection(event);
      if (direction !== null) {
        if (items.length === 0) return false;
        const delta = direction === "next" ? 1 : items.length - 1;
        setSelectedIndex((i) => (i + delta) % items.length);
        return true;
      }
      // Enter is the canonical accept; plain Tab is an additive alias (see
      // isPickerAcceptKey). Shift/modifier+Tab fall through to focus nav.
      if (isPickerAcceptKey(event)) {
        if (items.length === 0) return false;
        selectItem(selectedIndex);
        return true;
      }
      return false;
    },
  }));

  if (items.length === 0) {
    if (hideOnEmpty) return null;
    return (
      <div className="rounded-md border bg-popover p-2 text-caption text-muted-foreground shadow-menu">
        {t(($) =>
          query.trim()
            ? $.slash_command.no_results
            : $.slash_command.no_skills_configured,
        )}
      </div>
    );
  }

  // Built-in commands carry an i18n key so the visible description stays
  // localized; hosts may override description per surface (e.g. `/status` in
  // doc discussions means "Resolve") and quick actions / skills carry raw text.
  const describe = (item: SlashCommandItem): string | undefined =>
    item.description ??
    (item.descriptionKey
      ? t(($) => $.slash_command.commands[item.descriptionKey!])
      : undefined);

    return (
      // Height budget clamps to min(design max, viewport-aware
      // `--suggestion-available-height` from suggestion-popup.tsx's size
      // middleware), falling back to the design max when rendered standalone.
      // Single height authority — mirrors MentionList.
      <div
        data-mc="editor-menu"
        data-kind="slash"
        className="rounded-md border bg-popover py-1 shadow-menu w-72 max-h-[min(300px,var(--suggestion-available-height,300px))] overflow-y-auto"
      >
        {items.map((item, index) => {
          const description = describe(item);
          const isSelected = selectedIndex === index;
          const prevItem = index > 0 ? items[index - 1] : undefined;
          const itemGroup = chatSlashGroupOf(item);
          const prevGroup = prevItem ? chatSlashGroupOf(prevItem) : undefined;
          const showGroupHeader =
            hideOnEmpty &&
            (index === 0 || itemGroup !== prevGroup);
          const groupLabel =
            itemGroup === "quick_action"
              ? t(($) => $.slash_command.group_quick_actions)
              : itemGroup === "block"
                ? t(($) => $.slash_command.group_blocks)
                : t(($) => $.slash_command.group_commands);
          return (
            <div key={item.id}>
              {showGroupHeader && (
                <div
                  className={cn(
                    "px-3 py-1 text-micro font-medium text-muted-foreground",
                    index > 0 && "mt-1 border-t border-border/60 pt-1.5",
                  )}
                >
                  {groupLabel}
                </div>
              )}
              {item.block ? (
                <button
                  ref={(el) => {
                    itemRefs.current[index] = el;
                  }}
                  type="button"
                  data-selected={isSelected || undefined}
                  className={cn(
                    "flex w-full items-center gap-2 px-3 py-1 text-left text-caption transition-colors",
                    isSelected ? "bg-accent" : "hover:bg-accent/50",
                  )}
                  onMouseDown={(e) => e.preventDefault()}
                  onMouseEnter={() => setSelectedIndex(index)}
                  onClick={() => selectItem(index)}
                >
                  <span className="flex size-5 shrink-0 items-center justify-center rounded-sm border bg-background text-muted-foreground">
                    <item.block.icon className="size-3" />
                  </span>
                  <span className="min-w-0 flex-1 truncate">{item.label}</span>
                  {item.block.shortcut && (
                    <kbd className="shrink-0 font-mono text-micro text-muted-foreground">
                      {item.block.shortcut}
                    </kbd>
                  )}
                </button>
              ) : (
                <button
                  ref={(el) => {
                    itemRefs.current[index] = el;
                  }}
                  type="button"
                  data-selected={isSelected || undefined}
                  className={`flex w-full flex-col gap-0.5 px-3 py-1.5 text-left text-caption transition-colors ${
                    isSelected ? "bg-accent" : "hover:bg-accent/50"
                  }`}
                  onMouseDown={(e) => e.preventDefault()}
                  onMouseEnter={() => setSelectedIndex(index)}
                  onClick={() => selectItem(index)}
                >
                  <span className="font-medium">/{item.label}</span>
                  {description && (
                    <span className="truncate text-muted-foreground">
                      {description}
                    </span>
                  )}
                </button>
              )}
            </div>
          );
        })}
      </div>
    );
});

const NO_MATCH = 4;

/** Returns the match tier: exact name, prefix, substring, then description. */
function skillMatchRank(
  skill: { name: string; description?: string },
  q: string,
): number {
  const name = skill.name.toLowerCase();
  if (name === q) return 0;
  if (name.startsWith(q)) return 1;
  if (name.includes(q)) return 2;
  if ((skill.description ?? "").toLowerCase().includes(q)) return 3;
  return NO_MATCH;
}

/** Ranks matches by relevance while preserving configured order within each tier. */
function rankSkillMatches<T extends { name: string; description?: string }>(
  skills: T[],
  q: string,
): T[] {
  if (!q) return skills;
  return skills
    .map((skill) => ({ skill, rank: skillMatchRank(skill, q) }))
    .filter((entry) => entry.rank !== NO_MATCH)
    .sort((a, b) => a.rank - b.rank)
    .map((entry) => entry.skill);
}

function buildItems(skills: AgentSkillSummary[], query: string): SlashCommandItem[] {
  return rankSkillMatches(skills, query.toLowerCase())
    .slice(0, MAX_ITEMS)
    .map((s) => ({ id: s.id, label: s.name, description: s.description ?? "" }));
}

function insertSlashSkill(
  editor: Editor,
  range: { from: number; to: number },
  id: string,
  label: string,
) {
  const nodeAfter = editor.view.state.selection.$to.nodeAfter;
  const overrideSpace = nodeAfter?.text?.startsWith(" ");
  if (overrideSpace) {
    range.to += 1;
  }

  editor
    .chain()
    .focus()
    .insertContentAt(range, [
      {
        type: "slashCommand",
        attrs: {
          id,
          label,
          mentionSuggestionChar: "/",
        },
      },
      { type: "text", text: " " },
    ])
    .run();

  window.getSelection()?.collapseToEnd();
}

/**
 * The chat `/` picker. `getSkills` returns the enabled skills of the agent the
 * composer talks to; the chat controller resolves that agent, so this menu
 * never guesses it from the workspace's last selection.
 */
export function createSlashCommandSuggestion(getSkills: () => AgentSkillSummary[]): Omit<
  SuggestionOptions<SlashCommandItem>,
  "editor"
> {
  const pluginKey = new PluginKey("slashCommandSuggestion");

  return {
    char: "/",
    pluginKey,
    // Only open over a `/` the user actually typed, so a pasted path
    // (`/usr/local/bin`) never opens the skill picker (MUL-5429).
    shouldShow: ({ editor, range }) => isTriggerArmedAt(editor, range.from),
    items: ({ query }) => buildItems(getSkills(), query),
    command: ({ editor, range, props }) => {
      insertSlashSkill(editor, range, props.id, props.label);
    },
    render: createSuggestionPopupRender<SlashCommandItem, SlashCommandItem, SlashCommandListRef, SlashCommandListProps>({
      pluginKey,
      component: SlashCommandList,
      getProps: (props) => ({
        items: props.items,
        query: props.query,
        command: props.command,
      }),
      onKeyDown: (ref, props) => ref?.onKeyDown(props) ?? false,
    }),
  };
}

// Built-in command menu (issue comments)

/**
 * Built-in slash commands offered in the issue comment composer.
 * - `/note` inserts a plain-text prefix that marks a human-only note.
 * - `/status` opens the anchored issue status picker without leaving the keyboard.
 * - `/wakeup` opens the issue wakeup scheduler.
 */
export const BUILTIN_COMMANDS: SlashCommandItem[] = [
  { id: "note", label: "note", descriptionKey: "note", keywords: ["note", "private", "备注", "bz"] },
  { id: "status", label: "status", descriptionKey: "status", keywords: ["status", "state", "resolve", "状态", "解决", "zt"] },
  { id: "wakeup", label: "wakeup", descriptionKey: "wakeup", keywords: ["wakeup", "wake", "schedule", "timer", "唤醒", "定时", "hx"] },
];

/**
 * Built-in control commands offered at the top of the Chat `/` menu, matching
 * external IM channels (`/compact`, `/clear`, `/new`, `/plan`, `/issue`, `/help`).
 */
export const CHAT_CONTROL_COMMANDS: SlashCommandItem[] = [
  {
    id: "chat-cmd:compact",
    label: "compact",
    descriptionKey: "compact",
    keywords: ["compact", "summarize", "summary", "compress", "压缩", "总结", "ys"],
    immediate: true,
  },
  {
    id: "chat-cmd:clear",
    label: "clear",
    descriptionKey: "clear",
    keywords: ["clear", "reset", "fresh", "清空", "重置", "qk"],
    immediate: true,
  },
  {
    id: "chat-cmd:new",
    label: "new",
    descriptionKey: "new",
    keywords: ["new", "chat", "session", "新对话", "新建", "xdh"],
    immediate: true,
  },
  {
    id: "chat-cmd:plan",
    label: "plan",
    descriptionKey: "plan",
    keywords: ["plan", "design", "spec", "规划", "方案", "gh"],
    immediate: false,
  },
  {
    id: "chat-cmd:issue",
    label: "issue",
    descriptionKey: "issue",
    keywords: ["issue", "task", "ticket", "任务", "建单", "rw"],
    immediate: false,
  },
  {
    id: "chat-cmd:help",
    label: "help",
    descriptionKey: "help",
    keywords: ["help", "commands", "帮助", "指令", "bz"],
    immediate: true,
  },
];

const SKILL_ITEM_PREFIX = "skill:";
const CHAT_COMMAND_ITEM_PREFIX = "chat-cmd:";
const BLOCK_ITEM_PREFIX = "block:";

/** Marks a menu entry as a configured quick action rather than a built-in. */
export const QUICK_ACTION_ITEM_PREFIX = "quick-action:";

export function isQuickActionItem(item: SlashCommandItem): boolean {
  return item.id.startsWith(QUICK_ACTION_ITEM_PREFIX);
}

export function quickActionIdFromItem(item: SlashCommandItem): string {
  return item.id.slice(QUICK_ACTION_ITEM_PREFIX.length);
}

function isIssueCommandActionKey(id: string): id is IssueCommandActionKey {
  return id === "status" || id === "wakeup";
}

function matchesBuiltinCommand(command: SlashCommandItem, q: string): boolean {
  if (!q) return true;
  if (command.label.toLowerCase().startsWith(q)) return true;
  return (command.keywords ?? []).some(
    (keyword) => keyword.toLowerCase().startsWith(q) || matchesPinyin(keyword, q),
  );
}

function isSlashBoundary(doc: ProseMirrorNode, from: number): boolean {
  if (from < 0 || from > doc.content.size) return false;
  const $pos = doc.resolve(from);
  if ($pos.parent.type.spec.code) return false;
  const hasCode = (marks: readonly { type: { name: string; spec: { code?: boolean } } }[]) =>
    marks.some((m) => m.type.spec.code || m.type.name === "code");
  if (
    ($pos.nodeAfter && hasCode($pos.nodeAfter.marks)) ||
    (from + 1 <= doc.content.size && hasCode(doc.resolve(from + 1).marks())) ||
    hasCode($pos.marks())
  ) {
    return false;
  }
  const textBefore = $pos.parent.textBetween(0, $pos.parentOffset, "\uFFFC", "\uFFFC");
  return isSlashTriggerBoundaryAfter(textBefore);
}

// Option A: `/` in comments is strictly for verbs — workspace Quick Actions
// and built-in commands (`/note`, plus `/status` and `/wakeup` when supported
// by the host). Skills moved cleanly to `$` so `/` never collides with skills.
export function buildBuiltinCommandItems(
  query: string,
  quickActions: { id: string; name: string; description?: string }[] = [],
  _skills: AgentSkillSummary[] = [],
  supportedActions: readonly IssueCommandActionKey[] = [],
  getActionDescription?: (action: IssueCommandActionKey) => string | undefined,
): SlashCommandItem[] {
  const q = query.trim().toLowerCase();
  const allowedActions = new Set<string>(supportedActions);
  const actionItems: SlashCommandItem[] = quickActions
    .filter(
      (action) =>
        !q ||
        action.name.toLowerCase().includes(q) ||
        matchesPinyin(action.name, q) ||
        (action.description ?? "").toLowerCase().includes(q),
    )
    .map((action) => ({
      id: `${QUICK_ACTION_ITEM_PREFIX}${action.id}`,
      label: action.name,
      description: action.description || undefined,
    }));
  const builtinItems = BUILTIN_COMMANDS.filter((command) => {
    if (isIssueCommandActionKey(command.id) && !allowedActions.has(command.id)) {
      return false;
    }
    return matchesBuiltinCommand(command, q);
  }).map((command) => {
    if (isIssueCommandActionKey(command.id) && getActionDescription) {
      const override = getActionDescription(command.id);
      if (override) return { ...command, description: override };
    }
    return command;
  });
  const cap = Math.max(0, MAX_ITEMS - builtinItems.length);
  return actionItems.slice(0, cap).concat(builtinItems);
}

export interface BuiltinCommandSuggestionOptions {
  /**
   * Configured quick actions offered alongside the built-ins. Read lazily on
   * every keystroke and catalog notification without remounting the editor.
   */
  getQuickActions?: () => { id: string; name: string; description?: string }[];
  /** Reads enabled skills for the draft's current target agents when the query is nonempty. */
  getSkills?: (editor: Editor) => AgentSkillSummary[];
  subscribeQuickActions?: (refresh: () => void) => () => void;
  /**
   * Builds draft text synchronously from the cached catalog. Returning ""
   * leaves the composer untouched when an action or its target is unavailable.
   */
  getQuickActionContent?: (quickActionId: string) => string;
  /** Host-supported issue/discussion slash actions (e.g. `["status", "wakeup"]`). */
  getSupportedActions?: () => readonly IssueCommandActionKey[];
  /** Optional per-surface description override for host-supported actions (e.g. Resolve in doc discussions). */
  getActionDescription?: (action: IssueCommandActionKey) => string | undefined;
  /** Invoked when the user picks a host-handled action like `/status` or `/wakeup`. */
  onCommandAction?: (action: IssueCommandActionKey) => void;
  /** Invoked in Chat `/` mode when picking an immediate control command (`/clear`, `/new`, `/compact`, `/help`) on an empty draft. */
  onImmediateCommand?: (command: string) => void;
}

export function createBuiltinCommandSuggestion(
  options: BuiltinCommandSuggestionOptions = {},
  onUploadFileRef?: RefObject<UploadHandler | undefined>,
): Omit<SuggestionOptions<SlashCommandItem>, "editor"> {
  const pluginKey = new PluginKey("builtinCommandSuggestion");
  const availableBlocks = () =>
    BLOCK_MENU_ITEMS.filter((b) => !b.needsUpload || !!onUploadFileRef?.current);

  return {
    char: "/",
    pluginKey,
    allowedPrefixes: null,
    // Only open over a `/` the user actually typed at a valid command boundary.
    shouldShow: ({ editor, range, transaction }) => {
      const doc = transaction?.doc ?? editor.state.doc;
      return isTriggerArmedAt(editor, range.from) && isSlashBoundary(doc, range.from);
    },
    items: ({ query }) => {
      const base = buildBuiltinCommandItems(
        query,
        options.getQuickActions?.() ?? [],
        [],
        options.getSupportedActions?.() ?? [],
        options.getActionDescription,
      );
      if (base.length > 0) return base;
      // Keep the popup open when the query matches a block-insert item (e.g. `/code`, `/table`).
      const matchingBlocks = filterBlockMenuItems(availableBlocks(), query, (kind) => kind);
      return matchingBlocks.map((block) => ({
        id: `${BLOCK_ITEM_PREFIX}${block.kind}`,
        label: block.kind,
        block,
      }));
    },
    command: ({ editor, range, props }) => {
      if (props.block) {
        insertBlock(editor, range, props.block.kind, { upload: onUploadFileRef?.current });
        return;
      }

      if (isQuickActionItem(props)) {
        const content = options.getQuickActionContent?.(quickActionIdFromItem(props));
        if (!content) return;
        editor
          .chain()
          .focus()
          .command(({ tr }) => {
            // Undoing a synchronous pick must preserve the preceding draft.
            closeHistory(tr);
            return true;
          })
          // Parse the mention markup into a node, rather than literal text.
          .insertContentAt(range, content, { contentType: "markdown" })
          .run();
        window.getSelection()?.collapseToEnd();
        return;
      }

      if (isIssueCommandActionKey(props.id)) {
        editor.chain().focus().deleteRange(range).run();
        options.onCommandAction?.(props.id);
        return;
      }

      if (props.id.startsWith(SKILL_ITEM_PREFIX)) {
        insertSlashSkill(
          editor,
          range,
          props.id.slice(SKILL_ITEM_PREFIX.length),
          props.label,
        );
        return;
      }

      // Insert the plain-text prefix (e.g. "/note ") rather than a rich node,
      // so a menu selection and a hand-typed command are byte-identical and the
      // backend can detect the marker with a simple prefix match. The trailing
      // space terminates the suggestion match so the menu does not re-open.
      editor
        .chain()
        .focus()
        .insertContentAt(range, [{ type: "text", text: `/${props.label} ` }])
        .run();

      window.getSelection()?.collapseToEnd();
    },
    render: createSuggestionPopupRender<SlashCommandItem, SlashCommandItem, SlashCommandListRef, SlashCommandListProps>({
      pluginKey,
      component: SlashCommandList,
      subscribe: options.subscribeQuickActions,
      getProps: (props) => ({
        // Read the current catalog even when Tiptap finishes an older items
        // request after a catalog notification.
        items: buildBuiltinCommandItems(
          props.query,
          options.getQuickActions?.() ?? [],
          [],
          options.getSupportedActions?.() ?? [],
          options.getActionDescription,
        ),
        blocks: availableBlocks(),
        query: props.query,
        command: props.command,
        hideOnEmpty: true,
      }),
      onKeyDown: (ref, props) => ref?.onKeyDown(props) ?? false,
    }),
  };
}

// Unified Chat `/` menu (Commands + Quick Actions + Blocks)

type ChatSlashGroup = "command" | "quick_action" | "block";

function chatSlashGroupOf(item: SlashCommandItem): ChatSlashGroup {
  if (item.id.startsWith(BLOCK_ITEM_PREFIX)) return "block";
  if (isQuickActionItem(item)) return "quick_action";
  return "command";
}

interface ChatSlashCommandListProps {
  query: string;
  quickActions: { id: string; name: string; description?: string }[];
  blocks: BlockMenuItem[];
  command: (item: SlashCommandItem) => void;
}

interface ChatSlashCommandListRef {
  onKeyDown: (props: { event: KeyboardEvent; query?: string }) => boolean;
}

function buildChatSlashVisibleItems(
  query: string,
  quickActions: { id: string; name: string; description?: string }[],
  blocks: BlockMenuItem[],
  blockLabelOf: (kind: InsertBlockKind) => string,
  commandDescOf: (key: BuiltinCommandKey) => string,
): SlashCommandItem[] {
  const q = query.trim().toLowerCase();
  const cmdItems = CHAT_CONTROL_COMMANDS.filter((cmd) => {
    if (matchesBuiltinCommand(cmd, q)) return true;
    if (!cmd.descriptionKey) return false;
    const desc = commandDescOf(cmd.descriptionKey);
    return desc.toLowerCase().includes(q) || matchesPinyin(desc, q);
  });
  const qaItems: SlashCommandItem[] = quickActions
    .filter(
      (action) =>
        !q ||
        action.name.toLowerCase().includes(q) ||
        matchesPinyin(action.name, q) ||
        (action.description ?? "").toLowerCase().includes(q),
    )
    .map((action) => ({
      id: `${QUICK_ACTION_ITEM_PREFIX}${action.id}`,
      label: action.name,
      description: action.description || undefined,
    }));
  const blockItems: SlashCommandItem[] = filterBlockMenuItems(blocks, query, blockLabelOf).map(
    (block) => ({
      id: `${BLOCK_ITEM_PREFIX}${block.kind}`,
      label: blockLabelOf(block.kind),
      block,
    }),
  );
  return [...cmdItems, ...qaItems, ...blockItems];
}

const ChatSlashCommandList = forwardRef<
  ChatSlashCommandListRef,
  ChatSlashCommandListProps
>(function ChatSlashCommandList({ query, quickActions, blocks, command }, ref) {
  const { t } = useT("editor");
  const blockLabelOf = useCallback(
    (kind: InsertBlockKind) => t(($) => $.block_menu.blocks[kind]),
    [t],
  );
  const commandDescOf = useCallback(
    (key: BuiltinCommandKey) => t(($) => $.slash_command.commands[key]),
    [t],
  );
  const visible = useMemo(
    () => buildChatSlashVisibleItems(query, quickActions, blocks, blockLabelOf, commandDescOf),
    [query, quickActions, blocks, blockLabelOf, commandDescOf],
  );
  const [selectedIndex, setSelectedIndex] = useState(0);
  const itemRefs = useRef<(HTMLButtonElement | null)[]>([]);

  useEffect(() => {
    setSelectedIndex(0);
  }, [visible]);

  useEffect(() => {
    itemRefs.current[selectedIndex]?.scrollIntoView({ block: "nearest" });
  }, [selectedIndex]);

  useImperativeHandle(ref, () => ({
    onKeyDown: ({ event, query: liveQuery = query }) => {
      if (isImeComposing(event)) return false;
      const stale = liveQuery !== query;
      const current = stale
        ? buildChatSlashVisibleItems(liveQuery, quickActions, blocks, blockLabelOf, commandDescOf)
        : visible;
      if (current.length === 0) return false;
      const direction = pickerNavigationDirection(event);
      if (direction !== null) {
        const delta = direction === "next" ? 1 : current.length - 1;
        setSelectedIndex((i) => (i + delta) % current.length);
        return true;
      }
      if (isPickerAcceptKey(event)) {
        const item = current[stale ? 0 : selectedIndex];
        if (item) command(item);
        return true;
      }
      return false;
    },
  }));

  if (visible.length === 0) return null;

  const groupTitle = (group: ChatSlashGroup) => {
    if (group === "command") return t(($) => $.slash_command.group_commands);
    if (group === "quick_action") return t(($) => $.slash_command.group_quick_actions);
    return t(($) => $.slash_command.group_blocks);
  };

  return (
    <div
      data-mc="editor-menu"
      data-kind="slash"
      role="listbox"
      className="w-72 max-h-[min(320px,var(--suggestion-available-height,320px))] overflow-y-auto rounded-md border bg-popover py-1 shadow-menu"
    >
      {visible.map((item, index) => {
        const isSelected = selectedIndex === index;
        const group = chatSlashGroupOf(item);
        const prevGroup = index > 0 ? chatSlashGroupOf(visible[index - 1]!) : null;
        const showGroupHeader = index === 0 || group !== prevGroup;
        const description = item.descriptionKey
          ? commandDescOf(item.descriptionKey)
          : item.description;
        return (
          <div key={item.id}>
            {showGroupHeader && (
              <div
                className={cn(
                  "px-3 py-1 text-micro font-medium text-muted-foreground",
                  index > 0 && "mt-1 border-t border-border/60 pt-1.5",
                )}
              >
                {groupTitle(group)}
              </div>
            )}
            {item.block ? (
              <button
                ref={(el) => {
                  itemRefs.current[index] = el;
                }}
                type="button"
                role="option"
                aria-selected={isSelected}
                data-selected={isSelected || undefined}
                className={cn(
                  "flex w-full items-center gap-2 px-3 py-1 text-left text-caption transition-colors",
                  isSelected ? "bg-accent" : "hover:bg-accent/50",
                )}
                onMouseDown={(e) => e.preventDefault()}
                onMouseEnter={() => setSelectedIndex(index)}
                onClick={() => command(item)}
              >
                <span className="flex size-5 shrink-0 items-center justify-center rounded-sm border bg-background text-muted-foreground">
                  <item.block.icon className="size-3" />
                </span>
                <span className="min-w-0 flex-1 truncate">{item.label}</span>
                {item.block.shortcut && (
                  <kbd className="shrink-0 font-mono text-micro text-muted-foreground">
                    {item.block.shortcut}
                  </kbd>
                )}
              </button>
            ) : (
              <button
                ref={(el) => {
                  itemRefs.current[index] = el;
                }}
                type="button"
                role="option"
                aria-selected={isSelected}
                data-selected={isSelected || undefined}
                className={cn(
                  "flex w-full flex-col gap-0.5 px-3 py-1.5 text-left text-caption transition-colors",
                  isSelected ? "bg-accent" : "hover:bg-accent/50",
                )}
                onMouseDown={(e) => e.preventDefault()}
                onMouseEnter={() => setSelectedIndex(index)}
                onClick={() => command(item)}
              >
                <span className="font-medium">/{item.label}</span>
                {description && (
                  <span className="truncate text-muted-foreground">
                    {description}
                  </span>
                )}
              </button>
            )}
          </div>
        );
      })}
    </div>
  );
});

/**
 * Unified Chat `/` picker (MUL-11460 M2):
 * 1. Control commands (`/compact`, `/clear`, `/new`, `/plan`, `/issue`, `/help`)
 * 2. Workspace Quick Actions (inserting `action.prompt` directly)
 * 3. Document Blocks (headings, lists, code, tables, uploads)
 */
export function createChatSlashCommandSuggestion(
  options: BuiltinCommandSuggestionOptions = {},
  uploadRef?: RefObject<UploadHandler | undefined>,
): Omit<SuggestionOptions<SlashCommandItem>, "editor"> {
  const pluginKey = new PluginKey("chatSlashCommandSuggestion");
  const getBlocks = () =>
    BLOCK_MENU_ITEMS.filter((item) => !item.needsUpload || !!uploadRef?.current);

  return {
    char: "/",
    pluginKey,
    allowedPrefixes: null,
    shouldShow: ({ editor, range, transaction }) => {
      const doc = transaction?.doc ?? editor.state.doc;
      return isTriggerArmedAt(editor, range.from) && isSlashBoundary(doc, range.from);
    },
    items: () => CHAT_CONTROL_COMMANDS,
    command: ({ editor, range, props }) => {
      if (props.block) {
        insertBlock(editor, range, props.block.kind, { upload: uploadRef?.current });
        return;
      }

      if (isQuickActionItem(props)) {
        const content = options.getQuickActionContent?.(quickActionIdFromItem(props));
        if (!content) return;
        editor
          .chain()
          .focus()
          .command(({ tr }) => {
            closeHistory(tr);
            return true;
          })
          .insertContentAt(range, content, { contentType: "markdown" })
          .run();
        window.getSelection()?.collapseToEnd();
        return;
      }

      if (props.id.startsWith(CHAT_COMMAND_ITEM_PREFIX)) {
        // Immediate commands (/compact, /clear, /new, /help) run right away when
        // the trigger is the entire draft; otherwise (or for arg-taking /plan,
        // /issue) insert `/label ` so the user can type arguments before sending.
        const beforeText = editor.state.doc.textBetween(0, range.from, "\n", "\uFFFC").trim();
        const afterText = editor.state.doc.textBetween(range.to, editor.state.doc.content.size, "\n", "\uFFFC").trim();
        if (props.immediate && !beforeText && !afterText && options.onImmediateCommand) {
          editor.chain().focus().deleteRange(range).run();
          options.onImmediateCommand(`/${props.label}`);
          return;
        }
        editor
          .chain()
          .focus()
          .insertContentAt(range, [{ type: "text", text: `/${props.label} ` }])
          .run();
        window.getSelection()?.collapseToEnd();
      }
    },
    render: createSuggestionPopupRender<
      SlashCommandItem,
      SlashCommandItem,
      ChatSlashCommandListRef,
      ChatSlashCommandListProps
    >({
      pluginKey,
      component: ChatSlashCommandList,
      subscribe: options.subscribeQuickActions,
      getProps: (props) => ({
        query: props.query,
        quickActions: options.getQuickActions?.() ?? [],
        blocks: getBlocks(),
        command: props.command,
      }),
      onKeyDown: (ref, props) =>
        ref?.onKeyDown({
          event: props.event,
          query: props.view.state.doc.textBetween(props.range.from + 1, props.range.to),
        }) ?? false,
    }),
  };
}
