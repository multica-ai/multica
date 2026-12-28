"use client";

import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useScrollFade } from "@multica/ui/hooks/use-scroll-fade";
import { ChevronDown, X as XIcon } from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import { cn } from "@multica/ui/lib/utils";
import type { IssueAssigneeType } from "@multica/core/types";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { isAgentRuntimeBound } from "@multica/core/agents";
import {
  agentListOptions,
  memberListOptions,
  squadListOptions,
} from "@multica/core/workspace/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import {
  rankAssigneePicks,
  selectAssigneePicks,
  useAssigneePicksStore,
} from "@multica/core/issues/stores/assignee-picks-store";
import {
  actorCountKey,
  useQuickCreateStore,
} from "@multica/core/issues/stores/quick-create-store";
import {
  createShortcutChord,
  shortcutMatchesEvent,
  type ShortcutChord,
} from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";
import { ActorAvatar } from "../common/actor-avatar";
import { ShortcutKeycaps } from "../common/shortcut-keycaps";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { AssigneePicker, canAssignAgent } from "../issues/components/pickers/assignee-picker";
import { useT } from "../i18n";

type ActorChoice = {
  type: IssueAssigneeType;
  id: string;
};

const sameActor = (a: ActorChoice | null, b: ActorChoice | null) =>
  !!a && !!b && a.type === b.type && a.id === b.id;

// ⌥1–⌥3 pick the top 3 quick-switch chips (mixing members, agents, and squads).
// Command/Ctrl+digit is owned by browsers and the desktop tab strip.
const QUICK_SWITCH_SHORTCUTS: readonly ShortcutChord[] = ["1", "2", "3"].map((key) =>
  createShortcutChord(key, { alt: true }),
);

/**
 * Top "Assign to" quick-switch row for the unified Create Issue dialog
 * (MUL-11737). Surfaces the user's top 3 most frequently assigned actors —
 * members, agents, and squads ranked together — under ⌥1–⌥3, plus a pinned
 * chip for any other selected assignee and the full searchable AssigneePicker
 * behind the trailing chevron.
 */
export function QuickAssigneeBar({
  assigneeType,
  assigneeId,
  onChange,
  shortcutScope,
}: {
  shortcutScope?: React.RefObject<HTMLElement | null>;
  assigneeType?: IssueAssigneeType;
  assigneeId?: string;
  onChange: (type?: IssueAssigneeType, id?: string) => void;
}) {
  const { t } = useT("modals");
  const wsId = useWorkspaceId();
  const userId = useAuthStore((s) => s.user?.id);
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const { data: squads = [] } = useQuery(squadListOptions(wsId));
  const { getActorName } = useActorName();

  // Snapshot rankings at dialog open so keep-open mode never reorders chips
  // under ⌥1–⌥3 mid-session.
  const picks = useAssigneePicksStore(selectAssigneePicks(userId, wsId));
  const [picksAtOpen] = useState(picks);
  const legacyQuickCounts = useQuickCreateStore((s) => s.actorCreateCounts);
  const [legacyCountsAtOpen] = useState(legacyQuickCounts);

  const memberRole = useMemo(
    () => members.find((m) => m.user_id === userId)?.role,
    [members, userId],
  );

  const assignableAgents = useMemo(
    () =>
      agents.filter(
        (a) =>
          !a.archived_at &&
          isAgentRuntimeBound(a) &&
          canAssignAgent(a, userId, memberRole),
      ),
    [agents, userId, memberRole],
  );
  const assignableAgentIds = useMemo(
    () => new Set(assignableAgents.map((a) => a.id)),
    [assignableAgents],
  );
  const assignableSquads = useMemo(
    () =>
      squads.filter(
        (s) => !s.archived_at && assignableAgentIds.has(s.leader_id),
      ),
    [squads, assignableAgentIds],
  );

  const candidates = useMemo<ActorChoice[]>(() => {
    const out: ActorChoice[] = [];
    for (const s of assignableSquads) out.push({ type: "squad", id: s.id });
    for (const a of assignableAgents) out.push({ type: "agent", id: a.id });
    for (const m of members) out.push({ type: "member", id: m.user_id });
    return out;
  }, [assignableSquads, assignableAgents, members]);

  const frequentActors = useMemo<ActorChoice[]>(() => {
    const ranked = rankAssigneePicks(picksAtOpen);
    const rankScore = new Map<string, { count: number; order: number }>();
    ranked.forEach((entry, order) => {
      rankScore.set(`${entry.type}:${entry.id}`, { count: entry.count, order });
    });

    const legacyScore = (c: ActorChoice): number =>
      c.type === "agent" || c.type === "squad"
        ? (legacyCountsAtOpen[actorCountKey(c.type, c.id)] ?? 0)
        : 0;

    return candidates
      .map((actor, index) => {
        const key = `${actor.type}:${actor.id}`;
        const picked = rankScore.get(key);
        return {
          actor,
          index,
          count: (picked?.count ?? 0) + legacyScore(actor),
          order: picked?.order ?? Number.MAX_SAFE_INTEGER,
        };
      })
      .sort((a, b) => b.count - a.count || a.order - b.order || a.index - b.index)
      .slice(0, QUICK_SWITCH_SHORTCUTS.length)
      .map(({ actor }) => actor);
  }, [candidates, picksAtOpen, legacyCountsAtOpen]);

  // Capture phase so macOS ⌥1–⌥3 switch chips before the editor inserts "¡".
  // Idempotent: pressing ⌥1 always selects chip 1 without toggling it off.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (shortcutScope && !shortcutScope.current?.contains(document.activeElement)) return;
      if (e.defaultPrevented || isImeComposing(e)) return;
      const index = QUICK_SWITCH_SHORTCUTS.findIndex((s) => shortcutMatchesEvent(s, e));
      const next = frequentActors[index];
      if (!next) return;
      e.preventDefault();
      e.stopPropagation();
      onChange(next.type, next.id);
    };
    document.addEventListener("keydown", onKeyDown, true);
    return () => document.removeEventListener("keydown", onKeyDown, true);
  }, [frequentActors, onChange, shortcutScope]);

  const selected: ActorChoice | null =
    assigneeType && assigneeId ? { type: assigneeType, id: assigneeId } : null;
  const pinnedActor =
    selected && !frequentActors.some((a) => sameActor(a, selected)) ? selected : null;

  const hasChips = frequentActors.length > 0 || pinnedActor !== null;
  const allActorsLabel = t(($) => $.create_issue.all_assignees_tooltip);
  const clearLabel = t(($) => $.create_issue.clear_assignee_aria);
  const strip = useRef<HTMLDivElement>(null);
  const fade = useScrollFade(strip, 16, "horizontal");

  return (
    <div data-mc="assignee-bar" className="flex min-w-0 items-center gap-2 text-caption">
      <span className="shrink-0 whitespace-nowrap text-muted-foreground">{t(($) => $.create_issue.assign_to)}</span>
      <div
        ref={strip}
        data-mc="assignee-track"
        style={fade}
        role="group"
        aria-label={t(($) => $.create_issue.frequent_assignees_aria)}
        className="no-scrollbar flex min-w-0 scroll-px-4 items-center gap-0.5 overflow-x-auto empty:hidden max-sm:flex-1"
      >
        {frequentActors.map((a, i) => (
          <AssigneeChip
            key={`${a.type}:${a.id}`}
            actor={a}
            name={getActorName(a.type, a.id)}
            selected={sameActor(a, selected)}
            shortcut={QUICK_SWITCH_SHORTCUTS[i]}
            clearLabel={clearLabel}
            onSelect={() => onChange(a.type, a.id)}
            onClear={() => onChange(undefined, undefined)}
          />
        ))}
        {pinnedActor && (
          <>
            {frequentActors.length > 0 && (
              <span aria-hidden="true" className="mx-1 h-3.5 w-px shrink-0 bg-border" />
            )}
            <AssigneeChip
              actor={pinnedActor}
              name={getActorName(pinnedActor.type, pinnedActor.id)}
              selected
              clearLabel={clearLabel}
              onSelect={() => onChange(pinnedActor.type, pinnedActor.id)}
              onClear={() => onChange(undefined, undefined)}
            />
          </>
        )}
      </div>
      <AssigneePicker
        assigneeType={assigneeType ?? null}
        assigneeId={assigneeId ?? null}
        onUpdate={(u) =>
          onChange(u.assignee_type ?? undefined, u.assignee_id ?? undefined)
        }
        recordPicks={false}
        align="start"
        tooltip={hasChips ? allActorsLabel : undefined}
        triggerRender={
          <button
            type="button"
            aria-label={hasChips ? allActorsLabel : undefined}
            className={cn(
              "flex h-6 shrink-0 max-sm:h-8 items-center justify-center rounded-md text-muted-foreground hover:bg-accent/60 hover:text-foreground data-popup-open:bg-accent data-popup-open:text-accent-foreground transition-colors cursor-pointer",
              hasChips ? "w-6" : "px-1.5",
            )}
          />
        }
        trigger={
          hasChips ? (
            <ChevronDown className="size-3.5" />
          ) : (
            <span>{t(($) => $.create_issue.pick_assignee)}</span>
          )
        }
      />
    </div>
  );
}

function AssigneeChip({
  actor,
  name,
  selected,
  shortcut,
  clearLabel,
  onSelect,
  onClear,
}: {
  actor: ActorChoice;
  name: string;
  selected: boolean;
  shortcut?: ShortcutChord;
  clearLabel: string;
  onSelect: () => void;
  onClear: () => void;
}) {
  const chip = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    // Reveal the whole selection, including its clear button, after a picker or shortcut change.
    if (selected) chip.current?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [selected, actor.type, actor.id, name]);

  return (
    <span
      ref={chip}
      data-mc="assignee-chip"
      data-selected={selected}
      className={cn(
        "inline-flex h-6 max-sm:h-8 shrink-0 max-w-40 items-center rounded-md transition-colors",
        selected
          ? "bg-surface-selected text-surface-selected-foreground"
          : "text-muted-foreground hover:bg-accent/60 hover:text-foreground",
      )}
    >
      <TooltipHint
        label={name}
        shortcut={shortcut ? <ShortcutKeycaps shortcut={shortcut} decorative /> : undefined}
      >
        <button
          type="button"
          aria-pressed={selected}
          onClick={onSelect}
          className={cn(
            "inline-flex h-full min-w-0 items-center gap-1.5 pl-1 cursor-pointer",
            // Reserve the clear button slot so selecting a chip never moves its neighbors.
            selected ? "pr-1" : "pr-6",
          )}
        >
          <ActorAvatar
            actorType={actor.type}
            actorId={actor.id}
            size="xs"
            profileLink={false}
          />
          <span className="truncate">{name}</span>
        </button>
      </TooltipHint>
      {selected && (
        <TooltipHint label={clearLabel}>
          <button
            type="button"
            aria-label={clearLabel}
            onClick={(e) => {
              e.stopPropagation();
              onClear();
            }}
            className="inline-flex h-full shrink-0 items-center pl-0.5 pr-1.5 text-muted-foreground hover:text-foreground cursor-pointer"
          >
            <XIcon className="size-3" />
          </button>
        </TooltipHint>
      )}
    </span>
  );
}
