"use client";

import {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
} from "react";
import type { Editor } from "@tiptap/core";
import type { SuggestionOptions } from "@tiptap/suggestion";
import type { Node as ProseMirrorNode } from "@tiptap/pm/model";
import { PluginKey } from "@tiptap/pm/state";
import { closeHistory } from "@tiptap/pm/history";
import { isImeComposing } from "@multica/core/utils";
import { isSlashTriggerBoundaryAfter } from "@multica/core/markdown";
import type { AgentSkillRef } from "@multica/core/types";
import { useT } from "../../i18n";
import { matchesPinyin } from "./pinyin-match";
import {
  createSuggestionPopupRender,
  usePointerHoverGuard,
  useScopedSelectionKey,
} from "./suggestion-popup";
import {
  isPickerAcceptKey,
  pickerNavigationDirection,
} from "../../common/picker-keys";
import { isTriggerArmedAt } from "./suggestion-trigger-arming";

const MAX_ITEMS = 20;

/** Known built-in command ids — the keys under editor `slash_command.commands`. */
export type BuiltinCommandKey = "note";

export interface SlashCommandItem {
  id: string;
  label: string;
  /** Raw description (quick actions). Built-in commands use descriptionKey. */
  description?: string;
  /**
   * For built-in commands: the i18n key under editor `slash_command.commands`.
   * When set, the menu renders the translated copy instead of `description`,
   * so the visible string stays localized (the typed `/label` does not).
   */
  descriptionKey?: BuiltinCommandKey;
}

interface SlashCommandListProps {
  items: SlashCommandItem[];
  query: string;
  command: (item: SlashCommandItem) => void;
}

export interface SlashCommandListRef {
  onKeyDown: (props: { event: KeyboardEvent }) => boolean;
}

export const SlashCommandList = forwardRef<
  SlashCommandListRef,
  SlashCommandListProps
>(function SlashCommandList({ items, query, command }, ref) {
  const { t } = useT("editor");
  const [selectedKey, setSelectedKey] = useScopedSelectionKey(query);
  const handleRowMouseMove = usePointerHoverGuard();
  const itemRefs = useRef<(HTMLButtonElement | null)[]>([]);

  const selectedIndex = useMemo(() => {
    if (items.length === 0) return -1;
    if (selectedKey === null) return 0;
    const idx = items.findIndex((item) => item.id === selectedKey);
    return idx === -1 ? 0 : idx;
  }, [items, selectedKey]);

  useEffect(() => {
    if (selectedIndex >= 0) {
      itemRefs.current[selectedIndex]?.scrollIntoView({ block: "nearest" });
    }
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
        const next = ((selectedIndex < 0 ? 0 : selectedIndex) + delta) % items.length;
        setSelectedKey(items[next]!.id);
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

  // Stay out of the way when nothing matches so `/` in prose (paths, dates)
  // reads as text rather than showing an empty popup.
  if (items.length === 0) return null;

  // Built-in commands carry an i18n key so the visible description stays
  // localized; quick actions carry their configured description string.
  const describe = (item: SlashCommandItem): string | undefined =>
    item.descriptionKey === "note"
      ? t(($) => $.slash_command.commands.note)
      : item.description;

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
          const group = commandGroup(item);
          const prevGroup = prevItem ? commandGroup(prevItem) : undefined;
          const showGroupHeader = index === 0 || group !== prevGroup;
          return (
            <div key={item.id}>
              {showGroupHeader && (
                <div className="px-3 py-1 text-micro font-medium text-muted-foreground">
                  {group === "quick-action"
                    ? t(($) => $.slash_command.group_quick_actions)
                    : group === "agent-command"
                      ? t(($) => $.slash_command.group_agent_commands)
                      : t(($) => $.slash_command.group_commands)}
                </div>
              )}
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
                onMouseMove={(event) => handleRowMouseMove(event, () => setSelectedKey(item.id))}
                onClick={() => selectItem(index)}
              >
                <span className="font-medium">/{item.label}</span>
                {description && (
                  <span className="truncate text-muted-foreground">
                    {description}
                  </span>
                )}
              </button>
            </div>
          );
        })}
      </div>
    );
});

// Built-in command menu (issue comments)

/**
 * Built-in slash commands offered in the issue comment composer. Currently
 * only `/note`, which marks a comment as a human-only note that won't trigger
 * the assigned agent — mirrors the backend `noteCommentPrefix` in
 * server/internal/handler/comment.go.
 */
export const BUILTIN_COMMANDS: SlashCommandItem[] = [
  { id: "note", label: "note", descriptionKey: "note" },
];

/** Marks a menu entry as a configured quick action rather than a built-in. */
export const QUICK_ACTION_ITEM_PREFIX = "quick-action:";

export function isQuickActionItem(item: SlashCommandItem): boolean {
  return item.id.startsWith(QUICK_ACTION_ITEM_PREFIX);
}

export function quickActionIdFromItem(item: SlashCommandItem): string {
  return item.id.slice(QUICK_ACTION_ITEM_PREFIX.length);
}

/** Marks a menu entry as an agent runtime's built-in command. */
export const AGENT_COMMAND_ITEM_PREFIX = "agent-command:";

/** Which header the menu renders above an item. */
type SlashCommandGroup = "quick-action" | "agent-command" | "builtin";

function commandGroup(item: SlashCommandItem): SlashCommandGroup {
  if (isQuickActionItem(item)) return "quick-action";
  if (item.id.startsWith(AGENT_COMMAND_ITEM_PREFIX)) return "agent-command";
  return "builtin";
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

// `/` in issue comments is strictly for verbs — workspace Quick Actions
// and built-in commands (`/note`). Skills live exclusively on `$`.
export function buildBuiltinCommandItems(
  query: string,
  quickActions: { id: string; name: string; description?: string }[] = [],
  agentCommands: { name: string; description?: string }[] = [],
  builtinCommands: SlashCommandItem[] = BUILTIN_COMMANDS,
): SlashCommandItem[] {
  const q = query.trim().toLowerCase();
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
  const builtinItems = builtinCommands.filter((command) =>
    command.label.toLowerCase().startsWith(q),
  );
  // The agent runtime's built-in commands (ACP available_commands_update).
  // Executed by sending "/<name>" as message text — the backend never
  // interprets the pick beyond what it advertised the command to do.
  const agentItems: SlashCommandItem[] = agentCommands
    .filter((command) => !q || command.name.toLowerCase().includes(q))
    .map((command) => ({
      id: `${AGENT_COMMAND_ITEM_PREFIX}${command.name}`,
      label: command.name,
      description: command.description || undefined,
    }));
  const reserved = builtinItems.length + agentItems.length;
  const cap = Math.max(0, MAX_ITEMS - reserved);
  return actionItems.slice(0, cap).concat(builtinItems, agentItems.slice(0, MAX_ITEMS - builtinItems.length));
}

export interface BuiltinCommandSuggestionOptions {
  /**
   * Configured quick actions offered alongside the built-ins. Read lazily on
   * every keystroke and catalog notification without remounting the editor.
   */
  getQuickActions?: () => { id: string; name: string; description?: string }[];
  /** Reads enabled skills for the draft's current target agents (consumed by the `$` skill picker). */
  getSkills?: (editor: Editor) => AgentSkillRef[];
  subscribeQuickActions?: (refresh: () => void) => () => void;
  /**
   * Builds draft text synchronously from the cached catalog. Returning ""
   * leaves the composer untouched when an action or its target is unavailable.
   */
  getQuickActionContent?: (quickActionId: string) => string;
  /**
   * The agent runtime's built-in slash commands for the live session. Read
   * lazily on every keystroke; empty (the default) hides the group.
   */
  getAgentCommands?: () => { name: string; description?: string }[];
  /**
   * The static command set shown in every `/` menu. Chat composers pass []
   * (nothing on the receiving end reads `/note`); issue comments keep the
   * default.
   */
  builtinCommands?: SlashCommandItem[];
}

export function createBuiltinCommandSuggestion(
  options: BuiltinCommandSuggestionOptions = {},
): Omit<SuggestionOptions<SlashCommandItem>, "editor"> {
  const pluginKey = new PluginKey("builtinCommandSuggestion");

  return {
    char: "/",
    pluginKey,
    allowedPrefixes: null,
    // Only open over a `/` the user actually typed at a valid command boundary.
    shouldShow: ({ editor, range, transaction }) => {
      const doc = transaction?.doc ?? editor.state.doc;
      return isTriggerArmedAt(editor, range.from) && isSlashBoundary(doc, range.from);
    },
    items: ({ query }) => buildBuiltinCommandItems(
      query,
      options.getQuickActions?.() ?? [],
      options.getAgentCommands?.() ?? [],
      options.builtinCommands,
    ),
    command: ({ editor, range, props }) => {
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
          options.getAgentCommands?.() ?? [],
          options.builtinCommands,
        ),
        query: props.query,
        command: props.command,
      }),
      onKeyDown: (ref, props) => ref?.onKeyDown(props) ?? false,
    }),
  };
}
