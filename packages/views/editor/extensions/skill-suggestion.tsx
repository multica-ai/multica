"use client";

import {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
} from "react";
import { Extension, type Editor } from "@tiptap/core";
import Suggestion from "@tiptap/suggestion";
import type { SuggestionOptions } from "@tiptap/suggestion";
import type { Node as ProseMirrorNode } from "@tiptap/pm/model";
import { PluginKey } from "@tiptap/pm/state";
import type { QueryClient } from "@tanstack/react-query";
import { getCurrentWsId } from "@multica/core/platform";
import { useAuthStore } from "@multica/core/auth";
import { skillListOptions, workspaceKeys } from "@multica/core/workspace/queries";
import { isSlashPickableSkill } from "@multica/core/agents";
import { isDollarSkillQueryValid, isMentionBoundaryAfter } from "@multica/core/markdown";
import { isImeComposing } from "@multica/core/utils";
import type { AgentSkillRef, MemberWithUser, SkillSummary } from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";
import {
  isPickerAcceptKey,
  pickerNavigationDirection,
} from "../../common/picker-keys";
import { useT } from "../../i18n";
import { SkillIcon } from "../../skills/lib/skill-icon";
import { matchesPinyin } from "./pinyin-match";
import {
  createSuggestionPopupRender,
  usePointerHoverGuard,
  useScopedSelectionKey,
} from "./suggestion-popup";
import { isTriggerArmedAt } from "./suggestion-trigger-arming";

const MAX_ITEMS = 24;

export interface SkillPickerItem {
  id: string;
  label: string;
  description: string;
  /** "agent" = enabled on the target agent; "workspace" = mounted ephemerally for this run. */
  group: "agent" | "workspace";
}

export type SkillPickerMode = "execute" | "reference";

interface SkillPickerListProps {
  items: SkillPickerItem[];
  query: string;
  mode: SkillPickerMode;
  command: (item: SkillPickerItem) => void;
}

export interface SkillPickerListRef {
  onKeyDown: (props: { event: KeyboardEvent }) => boolean;
}

const hasCodeMark = (
  marks: readonly { type: { name: string; spec: { code?: boolean } } }[],
): boolean => marks.some((m) => m.type.spec.code || m.type.name === "code");

function isInsideCodeContext(doc: ProseMirrorNode, pos: number): boolean {
  if (pos < 0 || pos > doc.content.size) return true;
  const $pos = doc.resolve(pos);
  if ($pos.parent.type.spec.code) return true;
  // Inspect the trigger character itself first: at the leading edge of an
  // inline code span after plain text (e.g. `Run ` + inline-code `$s`),
  // `$pos.marks()` and `$pos.nodeBefore` reflect the preceding plain text
  // while `$pos.nodeAfter` / `doc.resolve(pos + 1).marks()` carries the
  // `code` mark on `$`.
  if ($pos.nodeAfter && hasCodeMark($pos.nodeAfter.marks)) {
    return true;
  }
  if (pos + 1 <= doc.content.size && hasCodeMark(doc.resolve(pos + 1).marks())) {
    return true;
  }
  if (hasCodeMark($pos.marks())) {
    return true;
  }
  if ($pos.nodeBefore && hasCodeMark($pos.nodeBefore.marks)) {
    return true;
  }
  return false;
}

export function isDollarBoundary(doc: ProseMirrorNode, from: number): boolean {
  if (from < 0 || from > doc.content.size) return false;
  if (isInsideCodeContext(doc, from)) return false;
  const $pos = doc.resolve(from);
  const textBefore = $pos.parent.textBetween(0, $pos.parentOffset, "\uFFFC", "\uFFFC");
  // Never trigger on `$$` block math syntax.
  if (textBefore.endsWith("$")) return false;
  return isMentionBoundaryAfter(textBefore);
}

const NO_MATCH = 5;

function skillMatchRank(item: { label: string; description: string }, q: string): number {
  const name = item.label.toLowerCase();
  if (name === q) return 0;
  if (name.startsWith(q)) return 1;
  if (name.includes(q)) return 2;
  if (matchesPinyin(item.label, q)) return 3;
  const desc = item.description.toLowerCase();
  if (desc.includes(q) || matchesPinyin(item.description, q)) return 4;
  return NO_MATCH;
}

/**
 * An agent's skills arrive from the agent list as id and name only, so their
 * descriptions are looked up in the workspace skills. Until those are loaded
 * an agent's skill is offered by name alone.
 */
export function buildSkillPickerItems(
  targetSkills: readonly AgentSkillRef[],
  workspaceSkills: readonly Pick<SkillSummary, "id" | "name" | "description">[],
  query: string,
): SkillPickerItem[] {
  const q = query.trim().toLowerCase();

  const descriptions = new Map(
    workspaceSkills.map((s) => [s.id, s.description ?? ""]),
  );
  const seen = new Set<string>();
  const agentItems: SkillPickerItem[] = [];
  for (const s of targetSkills) {
    if (!isSlashPickableSkill(s) || seen.has(s.id)) continue;
    seen.add(s.id);
    agentItems.push({
      id: s.id,
      label: s.name,
      description: descriptions.get(s.id) ?? "",
      group: "agent",
    });
  }

  const workspaceItems: SkillPickerItem[] = [];
  for (const s of workspaceSkills) {
    if (seen.has(s.id)) continue;
    seen.add(s.id);
    workspaceItems.push({
      id: s.id,
      label: s.name,
      description: s.description ?? "",
      group: "workspace",
    });
  }

  const rankGroup = (list: SkillPickerItem[]): SkillPickerItem[] => {
    if (!q) return list;
    return list
      .map((item) => ({ item, rank: skillMatchRank(item, q) }))
      .filter((entry) => entry.rank !== NO_MATCH)
      .sort((a, b) => a.rank - b.rank)
      .map((entry) => entry.item);
  };

  return [...rankGroup(agentItems), ...rankGroup(workspaceItems)].slice(0, MAX_ITEMS);
}

export const SkillPickerList = forwardRef<SkillPickerListRef, SkillPickerListProps>(
  function SkillPickerList({ items, query, mode, command }, ref) {
    const { t } = useT("editor");
    const [selectedKey, setSelectedKey] = useScopedSelectionKey(query);
    const handleRowMouseMove = usePointerHoverGuard();
    const itemRefs = useRef<(HTMLButtonElement | null)[]>([]);

    const sections = useMemo(() => {
      const agent = items.filter((i) => i.group === "agent");
      const workspace = items.filter((i) => i.group === "workspace");
      const out: Array<{ group: "agent" | "workspace"; items: SkillPickerItem[] }> = [];
      if (agent.length > 0) out.push({ group: "agent", items: agent });
      if (workspace.length > 0) out.push({ group: "workspace", items: workspace });
      return out;
    }, [items]);

    const orderedItems = useMemo(
      () => sections.flatMap((section) => section.items),
      [sections],
    );

    const selectedIndex = useMemo(() => {
      if (orderedItems.length === 0) return -1;
      if (selectedKey === null) return 0;
      const idx = orderedItems.findIndex((item) => item.id === selectedKey);
      return idx === -1 ? 0 : idx;
    }, [orderedItems, selectedKey]);

    useEffect(() => {
      if (selectedIndex >= 0) {
        itemRefs.current[selectedIndex]?.scrollIntoView({ block: "nearest" });
      }
    }, [selectedIndex]);

    const selectItem = useCallback(
      (index: number) => {
        const item = orderedItems[index];
        if (!item) return;
        command(item);
      },
      [orderedItems, command],
    );

    useImperativeHandle(ref, () => ({
      onKeyDown: ({ event }) => {
        if (isImeComposing(event)) return false;
        const direction = pickerNavigationDirection(event);
        if (direction !== null) {
          if (orderedItems.length === 0) return false;
          const delta = direction === "next" ? 1 : orderedItems.length - 1;
          const next = ((selectedIndex < 0 ? 0 : selectedIndex) + delta) % orderedItems.length;
          setSelectedKey(orderedItems[next]!.id);
          return true;
        }
        if (isPickerAcceptKey(event)) {
          if (orderedItems.length === 0) return false;
          selectItem(selectedIndex);
          return true;
        }
        return false;
      },
    }));

    if (items.length === 0) {
      return (
        <div className="rounded-menu border border-floating-border bg-popover px-3 py-2 text-caption text-muted-foreground shadow-menu">
          {t(($) =>
            query.trim()
              ? $.slash_command.no_results
              : $.slash_command.no_skills_configured,
          )}
        </div>
      );
    }

    let runningIndex = 0;

    return (
      <div
        data-mc="editor-menu"
        data-kind="skill"
        className="w-80 max-h-[min(320px,var(--suggestion-available-height,320px))] overflow-y-auto rounded-menu border border-floating-border bg-popover p-1 shadow-menu"
      >
        {sections.map((section) => (
          <div key={section.group} className="mb-1 last:mb-0">
            <div className="px-2 py-1 text-micro font-medium text-muted-foreground">
              {section.group === "agent"
                ? t(($) => $.skill_picker.group_enabled)
                : mode === "execute"
                  ? t(($) => $.skill_picker.group_workspace)
                  : t(($) => $.skill_picker.group_workspace_reference)}
            </div>
            {section.items.map((item) => {
              const index = runningIndex++;
              const isSelected = index === selectedIndex;
              return (
                <button
                  key={item.id}
                  ref={(el) => {
                    itemRefs.current[index] = el;
                  }}
                  type="button"
                  data-selected={isSelected || undefined}
                  className={cn(
                    "flex w-full items-start gap-2 rounded-menu-item px-2 py-1.5 text-left text-caption transition-colors",
                    isSelected ? "bg-accent" : "hover:bg-accent/50",
                  )}
                  onMouseDown={(e) => e.preventDefault()}
                  onMouseMove={(event) => handleRowMouseMove(event, () => setSelectedKey(item.id))}
                  onClick={() => selectItem(index)}
                >
                  <SkillIcon className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />
                  <div className="min-w-0 flex-1">
                    <div className="truncate font-mono font-medium text-foreground">
                      ${item.label}
                    </div>
                    {item.description && (
                      <div className="truncate text-micro text-muted-foreground">
                        {item.description}
                      </div>
                    )}
                  </div>
                </button>
              );
            })}
          </div>
        ))}
      </div>
    );
  },
);

function insertDollarSkill(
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
          mentionSuggestionChar: "$",
        },
      },
      { type: "text", text: " " },
    ])
    .run();

  window.getSelection()?.collapseToEnd();
}

export interface SkillSuggestionExtensionOptions {
  queryClient?: QueryClient;
  /** "execute" for Chat & Issue comments (ephemeral mounting); "reference" elsewhere. */
  mode?: SkillPickerMode;
  /** Enabled skills of the target agent(s), read lazily on every keystroke. */
  getTargetSkills?: (editor: Editor) => AgentSkillRef[];
  /** Live invalidation hook when target agent skills change while the menu is open. */
  subscribeTargetSkills?: (refresh: () => void) => () => void;
}

export function createSkillSuggestionExtension(
  options: SkillSuggestionExtensionOptions = {},
) {
  const pluginKey = new PluginKey("dollarSkillSuggestion");

  const isCurrentUserGuest = (): boolean => {
    if (!options.queryClient) return false;
    const wsId = getCurrentWsId();
    if (!wsId) return false;
    const userId =
      typeof useAuthStore.getState === "function"
        ? (useAuthStore.getState()?.user?.id ?? null)
        : null;
    if (!userId) return false;
    const members =
      options.queryClient.getQueryData<MemberWithUser[]>(workspaceKeys.members(wsId)) ?? [];
    return members.find((m) => m.user_id === userId)?.role === "guest";
  };

  // Pure synchronous cache read — never initiates network fetches during
  // render/update cycles, preventing retry/error recursion when the query fails.
  const getWorkspaceSkills = (): SkillSummary[] => {
    if (!options.queryClient || isCurrentUserGuest()) return [];
    const wsId = getCurrentWsId();
    if (!wsId) return [];
    return (
      options.queryClient.getQueryData<SkillSummary[]>(
        skillListOptions(wsId).queryKey,
      ) ?? []
    );
  };

  // Called once when the `$` popup opens and torn down on exit. Initiates at
  // most one prefetch per open session when the cache is cold, and only
  // refreshes the popup when cached skill data actually changes.
  const subscribeSkills = (refresh: () => void): (() => void) => {
    const unsubTarget = options.subscribeTargetSkills?.(refresh);
    let unsubWorkspace: (() => void) | undefined;
    if (options.queryClient && !isCurrentUserGuest()) {
      const wsId = getCurrentWsId();
      if (wsId) {
        const queryOpts = skillListOptions(wsId);
        const targetKey = JSON.stringify(queryOpts.queryKey);
        let lastData = options.queryClient.getQueryData<SkillSummary[]>(
          queryOpts.queryKey,
        );
        unsubWorkspace = options.queryClient.getQueryCache().subscribe((event) => {
          if (
            event.type === "updated" &&
            JSON.stringify(event.query.queryKey) === targetKey
          ) {
            const nextData = event.query.state.data as SkillSummary[] | undefined;
            if (nextData !== lastData) {
              lastData = nextData;
              refresh();
            }
          }
        });
        if (
          lastData === undefined &&
          options.queryClient.getQueryState(queryOpts.queryKey)?.fetchStatus !== "fetching"
        ) {
          void options.queryClient.prefetchQuery(queryOpts);
        }
      }
    }
    return () => {
      unsubTarget?.();
      unsubWorkspace?.();
    };
  };

  return Extension.create({
    name: "skillSuggestion",
    // Match @tiptap/extension-mention (101) so an open `$` skill picker gets
    // first refusal on Enter before submitShortcut (100) and base editor keymaps.
    priority: 101,

    addProseMirrorPlugins() {
      const suggestionOptions: SuggestionOptions<SkillPickerItem> = {
        editor: this.editor,
        char: "$",
        pluginKey,
        allowedPrefixes: null,
        allowSpaces: false,
        shouldShow: ({ editor, range, query, transaction }) => {
          const doc = transaction?.doc ?? editor.state.doc;
          return (
            !isCurrentUserGuest() &&
            isTriggerArmedAt(editor, range.from) &&
            isDollarBoundary(doc, range.from) &&
            isDollarSkillQueryValid(query)
          );
        },
        items: ({ editor, query }) =>
          buildSkillPickerItems(
            options.getTargetSkills?.(editor) ?? [],
            getWorkspaceSkills(),
            query,
          ),
        command: ({ editor, range, props }) => {
          insertDollarSkill(editor, range, props.id, props.label);
        },
        render: createSuggestionPopupRender<
          SkillPickerItem,
          SkillPickerItem,
          SkillPickerListRef,
          SkillPickerListProps
        >({
          pluginKey,
          component: SkillPickerList,
          subscribe: subscribeSkills,
          getProps: (props) => ({
            items: buildSkillPickerItems(
              options.getTargetSkills?.(props.editor) ?? [],
              getWorkspaceSkills(),
              props.query,
            ),
            query: props.query,
            mode: options.mode ?? "reference",
            command: props.command,
          }),
          onKeyDown: (ref, props) => ref?.onKeyDown(props) ?? false,
        }),
      };

      return [Suggestion(suggestionOptions)];
    },
  });
}
