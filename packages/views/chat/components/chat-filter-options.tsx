"use client";

import { AnimatePresence, motion } from "motion/react";
import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useReducedMotion } from "@multica/core/appearance";
import {
  CHAT_ACTIVITY_PRESETS,
  CHAT_AGENT_STATE_FILTERS,
  CHAT_NO_PROJECT_SENTINEL,
  hasActiveChatFilters,
  type ChatActivityPreset,
  type ChatAgentStateFilter,
  type ChatFilters,
  type ChatTab,
} from "@multica/core/chat/filters";
import {
  useChatFilterStore,
  type ChatFilterDimension,
} from "@multica/core/chat/filter-store";
import { useWorkspaceId } from "@multica/core/hooks";
import { projectListOptions } from "@multica/core/projects/queries";
import type { Agent } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import {
  Activity,
  AlarmClock,
  Bot,
  BotOff,
  Clock,
  Eye,
  FolderKanban,
  type IconComponent,
} from "@multica/ui/icons";
import { UI_CLIP_UNTIL_SETTLED, UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { ActorAvatar } from "../../common/actor-avatar";
import { FilterMenuValueItem } from "../../common/filter-menu";
import {
  ChipSpan,
  summarize,
  type FilterChip,
} from "../../issues/components/filter-chips-bar";
import { useT } from "../../i18n";

export const CHAT_FILTER_ICONS: Record<ChatFilterDimension, IconComponent> = {
  unread: Eye,
  agent: Bot,
  project: FolderKanban,
  activity: Clock,
  agentState: Activity,
  waiting: AlarmClock,
};

export const CHAT_AGENT_STATE_ICONS: Record<ChatAgentStateFilter, IconComponent> = {
  running: Activity,
  idle: BotOff,
};

const CHIP_ICON_CLASS = "size-3 shrink-0 text-muted-foreground";

function CountTrailing({ count }: { count: number }) {
  if (count <= 0) return null;
  return (
    <span className="ml-auto shrink-0 whitespace-nowrap pl-3 text-caption tabular-nums text-muted-foreground">
      {count}
    </span>
  );
}

/** Display names for every chat filter dimension and option without a directory. */
export function useChatFilterLabels() {
  const { t } = useT("chat");
  const { t: tIssues } = useT("issues");
  const dimension: Record<ChatFilterDimension, string> = {
    unread: tIssues(($) => $.filters.section_read_state),
    agent: t(($) => $.filters.agent),
    project: t(($) => $.filters.project),
    activity: t(($) => $.filters.activity),
    agentState: t(($) => $.filters.agent_state),
    waiting: t(($) => $.filters.wakeup),
  };
  const activity: Record<ChatActivityPreset, string> = {
    today: t(($) => $.filters.activity_today),
    last_7_days: t(($) => $.filters.activity_last_7_days),
    last_30_days: t(($) => $.filters.activity_last_30_days),
  };
  const agentState: Record<ChatAgentStateFilter, string> = {
    running: t(($) => $.filters.agent_running),
    idle: t(($) => $.filters.agent_idle),
  };
  return {
    dimension,
    activity,
    agentState,
    unread: tIssues(($) => $.filters.read_state_unread),
    waiting: t(($) => $.filters.waiting),
    noProject: tIssues(($) => $.filters.no_project),
  };
}

export function AgentSubContent({
  agents,
  counts,
  selected,
  onToggle,
}: {
  agents: readonly Agent[];
  counts: ReadonlyMap<string, number>;
  selected: readonly string[];
  onToggle: (agentId: string) => void;
}) {
  const { t } = useT("chat");
  if (agents.length === 0) {
    return (
      <div className="px-2 py-1.5 text-caption text-muted-foreground">
        {t(($) => $.filters.no_agents)}
      </div>
    );
  }
  return (
    <>
      {agents.map((agent) => (
        <FilterMenuValueItem
          key={agent.id}
          checked={selected.includes(agent.id)}
          onToggle={() => onToggle(agent.id)}
          icon={
            <ActorAvatar
              actorType="agent"
              actorId={agent.id}
              name={agent.name}
              avatarUrl={agent.avatar_url}
              size="xs"
            />
          }
          label={agent.name}
          trailing={<CountTrailing count={counts.get(agent.id) ?? 0} />}
        />
      ))}
    </>
  );
}

export function ActivitySubContent({
  counts,
  selected,
  onSelect,
}: {
  counts: Record<ChatActivityPreset, number>;
  selected: ChatActivityPreset | null;
  onSelect: (preset: ChatActivityPreset | null) => void;
}) {
  const labels = useChatFilterLabels();
  const Icon = CHAT_FILTER_ICONS.activity;

  return (
    <>
      {CHAT_ACTIVITY_PRESETS.map((preset) => {
        const checked = selected === preset;
        return (
          <FilterMenuValueItem
            key={preset}
            checked={checked}
            onToggle={() => onSelect(checked ? null : preset)}
            icon={<Icon className="size-3.5 text-muted-foreground" />}
            label={labels.activity[preset]}
            trailing={<CountTrailing count={counts[preset]} />}
          />
        );
      })}
    </>
  );
}

export function AgentStateSubContent({
  counts,
  selected,
  onSelect,
}: {
  counts: { running: number; idle: number };
  selected: ChatAgentStateFilter | null;
  onSelect: (state: ChatAgentStateFilter | null) => void;
}) {
  const labels = useChatFilterLabels();

  return (
    <>
      {CHAT_AGENT_STATE_FILTERS.map((state) => {
        const checked = selected === state;
        const Icon = CHAT_AGENT_STATE_ICONS[state];
        return (
          <FilterMenuValueItem
            key={state}
            checked={checked}
            onToggle={() => onSelect(checked ? null : state)}
            icon={<Icon className="size-3.5 text-muted-foreground" />}
            label={labels.agentState[state]}
            trailing={<CountTrailing count={counts[state]} />}
          />
        );
      })}
    </>
  );
}

/** One chip per active chat filter dimension applicable to `tab`, in menu order. */
export function useChatFilterChips(
  wsId: string,
  tab: ChatTab,
  filters: ChatFilters,
  agents: readonly Agent[],
): FilterChip[] {
  const labels = useChatFilterLabels();
  const clearDimension = useChatFilterStore((s) => s.clearDimension);

  const hasProjectsFilter = filters.projectIds.length > 0;
  const { data: projects = [] } = useQuery({
    ...projectListOptions(wsId),
    enabled: hasProjectsFilter,
  });

  return useMemo<FilterChip[]>(() => {
    const out: FilterChip[] = [];
    const agentMap = new Map(agents.map((a) => [a.id, a]));
    const projectMap = new Map(projects.map((p) => [p.id, p]));

    if (filters.unreadOnly) {
      const Icon = CHAT_FILTER_ICONS.unread;
      out.push({
        key: "unread",
        icon: <Icon className={CHIP_ICON_CLASS} />,
        label: labels.dimension.unread,
        value: labels.unread,
        onRemove: () => clearDimension(wsId, "unread"),
      });
    }

    if (filters.agentIds.length > 0) {
      const Icon = CHAT_FILTER_ICONS.agent;
      const selectedAgents = filters.agentIds
        .map((id) => agentMap.get(id))
        .filter((a): a is Agent => !!a);
      const names = filters.agentIds.map((id) => agentMap.get(id)?.name ?? id);
      out.push({
        key: "agent",
        icon: <Icon className={CHIP_ICON_CLASS} />,
        label: labels.dimension.agent,
        negated: filters.negated.includes("agent"),
        value: summarize(names),
        valueIcons:
          selectedAgents.length > 0 ? (
            <span className="flex shrink-0 -space-x-1">
              {selectedAgents.slice(0, 3).map((agent) => (
                <ActorAvatar
                  key={agent.id}
                  actorType="agent"
                  actorId={agent.id}
                  name={agent.name}
                  avatarUrl={agent.avatar_url}
                  size="xs"
                />
              ))}
            </span>
          ) : undefined,
        onRemove: () => clearDimension(wsId, "agent"),
      });
    }

    if (filters.projectIds.length > 0) {
      const Icon = CHAT_FILTER_ICONS.project;
      const names = filters.projectIds.map((id) =>
        id === CHAT_NO_PROJECT_SENTINEL
          ? labels.noProject
          : (projectMap.get(id)?.title ?? id),
      );
      out.push({
        key: "project",
        icon: <Icon className={CHIP_ICON_CLASS} />,
        label: labels.dimension.project,
        negated: filters.negated.includes("project"),
        value: summarize(names),
        onRemove: () => clearDimension(wsId, "project"),
      });
    }

    if (filters.activity !== null) {
      const Icon = CHAT_FILTER_ICONS.activity;
      out.push({
        key: "activity",
        icon: <Icon className={CHIP_ICON_CLASS} />,
        label: labels.dimension.activity,
        value: labels.activity[filters.activity],
        onRemove: () => clearDimension(wsId, "activity"),
      });
    }

    if (tab === "chats") {
      if (filters.agentState !== null) {
        const Icon = CHAT_FILTER_ICONS.agentState;
        out.push({
          key: "agentState",
          icon: <Icon className={CHIP_ICON_CLASS} />,
          label: labels.dimension.agentState,
          value: labels.agentState[filters.agentState],
          onRemove: () => clearDimension(wsId, "agentState"),
        });
      }

      if (filters.waitingOnly) {
        const Icon = CHAT_FILTER_ICONS.waiting;
        out.push({
          key: "waiting",
          icon: <Icon className={CHIP_ICON_CLASS} />,
          label: labels.dimension.waiting,
          value: labels.waiting,
          onRemove: () => clearDimension(wsId, "waiting"),
        });
      }
    }

    return out;
  }, [agents, clearDimension, filters, labels, projects, tab, wsId]);
}

export function ChatFilterChipsBar({
  tab,
  filters,
  agents,
}: {
  tab: ChatTab;
  filters: ChatFilters;
  agents: readonly Agent[];
}) {
  const { t } = useT("chat");
  const wsId = useWorkspaceId();
  const reduceMotion = useReducedMotion();
  const clearTabFilters = useChatFilterStore((s) => s.clearTabFilters);
  const chips = useChatFilterChips(wsId, tab, filters, agents);

  const hasAny = hasActiveChatFilters(filters, tab) && chips.length > 0;

  return (
    <AnimatePresence initial={false}>
      {hasAny && (
        <motion.div
          key="chat-filter-chips-bar"
          initial={
            reduceMotion
              ? false
              : { opacity: 0, height: 0, marginBottom: 0, overflow: "hidden" }
          }
          animate={{
            opacity: 1,
            height: "auto",
            marginBottom: 8,
            transition: {
              duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast,
              ease: UI_EASE_OUT,
            },
            ...UI_CLIP_UNTIL_SETTLED,
          }}
          exit={
            reduceMotion
              ? { opacity: 0, transition: { duration: 0 } }
              : {
                  opacity: 0,
                  height: 0,
                  marginBottom: 0,
                  overflow: "hidden",
                  transition: {
                    duration: UI_MOTION_DURATION.micro,
                    ease: UI_EASE_IN,
                  },
                }
          }
          className="shrink-0 px-0.5"
        >
          <div className="relative flex flex-wrap items-center gap-1.5 rounded-lg bg-muted/50 px-1.5 py-1.5">
            <AnimatePresence initial={false} mode="popLayout">
              {chips.map((chip) => (
                <ChipSpan key={chip.key} chip={chip} compact />
              ))}
            </AnimatePresence>
            <Button
              variant="ghost"
              size="sm"
              onClick={() => clearTabFilters(wsId, tab)}
              className="ml-auto h-6 px-2 text-caption text-muted-foreground"
            >
              {t(($) => $.filters.chip_clear)}
            </Button>
          </div>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
