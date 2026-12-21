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
import type { AgentSkillSummary } from "@multica/core/types";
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
  /** Raw description (skill picker). Built-in commands use descriptionKey. */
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
  /**
   * When true, render nothing instead of an empty-state box when there are no
   * matching items. Used by the built-in command menu in issue comments, where
   * `/` is common in prose (paths, dates) and a popup on every slash would be
   * noise. The chat skill picker leaves this false so it can still explain
   * "no skills configured".
   */
  hideOnEmpty?: boolean;
}

export interface SlashCommandListRef {
  onKeyDown: (props: { event: KeyboardEvent }) => boolean;
}

export const SlashCommandList = forwardRef<
  SlashCommandListRef,
  SlashCommandListProps
>(function SlashCommandList({ items, query, command, hideOnEmpty = false }, ref) {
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
  // localized; skills carry a raw description string from their config.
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
          const itemIsQuickAction = isQuickActionItem(item);
          const prevIsQuickAction = prevItem ? isQuickActionItem(prevItem) : undefined;
          const showGroupHeader =
            hideOnEmpty &&
            (index === 0 || itemIsQuickAction !== prevIsQuickAction);
          return (
            <div key={item.id}>
              {showGroupHeader && (
                <div className="px-3 py-1 text-micro font-medium text-muted-foreground">
                  {itemIsQuickAction
                    ? t(($) => $.slash_command.group_quick_actions)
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
 * Built-in slash commands offered in the issue comment composer. Unlike the
 * chat `/` picker (which lists the active agent's skills), these are a fixed,
 * hand-curated set. Currently only `/note`, which marks a comment as a
 * human-only note that won't trigger the assigned agent — mirrors the backend
 * `noteCommentPrefix` in server/internal/handler/comment.go.
 */
export const BUILTIN_COMMANDS: SlashCommandItem[] = [
  { id: "note", label: "note", descriptionKey: "note" },
];

const SKILL_ITEM_PREFIX = "skill:";

/** Marks a menu entry as a configured quick action rather than a built-in. */
export const QUICK_ACTION_ITEM_PREFIX = "quick-action:";

export function isQuickActionItem(item: SlashCommandItem): boolean {
  return item.id.startsWith(QUICK_ACTION_ITEM_PREFIX);
}

export function quickActionIdFromItem(item: SlashCommandItem): string {
  return item.id.slice(QUICK_ACTION_ITEM_PREFIX.length);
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
// and built-in commands (`/note`). Skills moved cleanly to `$` so `/` never
// collides with skills or hides them behind non-empty queries.
export function buildBuiltinCommandItems(
  query: string,
  quickActions: { id: string; name: string; description?: string }[] = [],
  _skills: AgentSkillSummary[] = [],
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
  const builtinItems = BUILTIN_COMMANDS.filter((command) =>
    command.label.toLowerCase().startsWith(q),
  );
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
        ),
        query: props.query,
        command: props.command,
        hideOnEmpty: true,
      }),
      onKeyDown: (ref, props) => ref?.onKeyDown(props) ?? false,
    }),
  };
}
