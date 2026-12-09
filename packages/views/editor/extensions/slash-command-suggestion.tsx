"use client";

import {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useRef,
  useState,
} from "react";
import type { QueryClient } from "@tanstack/react-query";
import type { Editor } from "@tiptap/core";
import type { SuggestionOptions } from "@tiptap/suggestion";
import { PluginKey } from "@tiptap/pm/state";
import { closeHistory } from "@tiptap/pm/history";
import { useAuthStore } from "@multica/core/auth";
import { useChatStore } from "@multica/core/chat";
import { chatKeys } from "@multica/core/chat/queries";
import { getCurrentWsId } from "@multica/core/platform";
import { canAssignAgentToIssue } from "@multica/core/permissions";
import { isImeComposing } from "@multica/core/utils";
import { workspaceKeys } from "@multica/core/workspace/queries";
import type { Agent, AgentSkillSummary, ChatSession, MemberWithUser } from "@multica/core/types";
import { useT } from "../../i18n";
import {
  createSuggestionPopupRender,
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
      <div className="rounded-md border bg-popover p-2 text-caption text-muted-foreground shadow-md">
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
      className="rounded-md border bg-popover py-1 shadow-md w-72 max-h-[min(300px,var(--suggestion-available-height,300px))] overflow-y-auto"
    >
      {items.map((item, index) => {
        const description = describe(item);
        return (
          <button
            key={item.id}
            ref={(el) => {
              itemRefs.current[index] = el;
            }}
            className={`flex w-full flex-col gap-0.5 px-3 py-1.5 text-left text-caption transition-colors ${
              selectedIndex === index ? "bg-accent" : "hover:bg-accent/50"
            }`}
            onClick={() => selectItem(index)}
          >
            <span className="font-medium">/{item.label}</span>
            {description && (
              <span className="truncate text-muted-foreground">
                {description}
              </span>
            )}
          </button>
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

function buildItems(qc: QueryClient, query: string, sessionId?: string | null): SlashCommandItem[] {
  const wsId = getCurrentWsId();
  if (!wsId) return [];

  const agents: Agent[] = qc.getQueryData(workspaceKeys.agents(wsId)) ?? [];
  const members: MemberWithUser[] =
    qc.getQueryData(workspaceKeys.members(wsId)) ?? [];
  // Tiptap calls suggestion items outside React render, so direct store reads
  // are intentional here.
  const { selectedAgentId } = useChatStore.getState();
  const userId = useAuthStore.getState().user?.id ?? null;
  const memberRole = members.find((m) => m.user_id === userId)?.role ?? null;

  const availableAgents = agents.filter(
    (a) =>
      !a.archived_at &&
      canAssignAgentToIssue(a, { userId, role: memberRole }).allowed,
  );
  let activeAgent: Agent | undefined;
  if (sessionId) {
    // 直链打开会话时，工作区的 Agent 偏好可能仍指向上一次选择
    const sessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));
    const session = sessions?.find((s) => s.id === sessionId);
    activeAgent = availableAgents.find((a) => a.id === session?.agent_id);
  } else {
    activeAgent = availableAgents.find((a) => a.id === selectedAgentId) ?? availableAgents[0];
  }

  const q = query.toLowerCase();
  return rankSkillMatches(
    (activeAgent?.skills ?? []).filter((skill) => skill.enabled !== false),
    q,
  )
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

export function createSlashCommandSuggestion(qc: QueryClient, getSessionId?: () => string | null): Omit<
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
    items: ({ query }) => buildItems(qc, query, getSessionId?.()),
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

// Quick actions and built-ins match on label prefix only. Skills use the
// shared name/description ranking; unrelated path/date queries stay empty.
export function buildBuiltinCommandItems(
  query: string,
  quickActions: { id: string; name: string; description?: string }[] = [],
  skills: AgentSkillSummary[] = [],
): SlashCommandItem[] {
  const q = query.toLowerCase();
  // Quick actions lead: on an issue they are the reason a user reaches for
  // `/`, and `/note` is a rarely-used escape hatch.
  const actionItems: SlashCommandItem[] = quickActions
    .filter((action) => action.name.toLowerCase().startsWith(q))
    .map((action) => ({
      id: `${QUICK_ACTION_ITEM_PREFIX}${action.id}`,
      label: action.name,
      description: action.description || undefined,
    }));
  const skillItems: SlashCommandItem[] = q ? rankSkillMatches(skills, q).map((skill) => ({
    id: `${SKILL_ITEM_PREFIX}${skill.id}`,
    label: skill.name,
    description: skill.description ?? "",
  })) : [];
  const builtinItems = BUILTIN_COMMANDS.filter((command) =>
    command.label.toLowerCase().startsWith(q),
  );
  const cap = Math.max(0, MAX_ITEMS - builtinItems.length);
  return [...actionItems, ...skillItems].slice(0, cap).concat(builtinItems);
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
    // Only open over a `/` the user actually typed, so a pasted path
    // (`/usr/local/bin`) never opens the command menu (MUL-5429).
    shouldShow: ({ editor, range }) => isTriggerArmedAt(editor, range.from),
    items: ({ editor, query }) => buildBuiltinCommandItems(
      query,
      options.getQuickActions?.() ?? [],
      query ? (options.getSkills?.(editor) ?? []) : [],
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
          props.query ? (options.getSkills?.(props.editor) ?? []) : [],
        ),
        query: props.query,
        command: props.command,
        hideOnEmpty: true,
      }),
      onKeyDown: (ref, props) => ref?.onKeyDown(props) ?? false,
    }),
  };
}
