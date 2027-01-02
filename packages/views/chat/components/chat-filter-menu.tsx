"use client";

import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  activeChatFilterCount,
  CHAT_ACTIVITY_PRESETS,
  CHAT_AGENT_STATE_FILTERS,
  CHAT_NO_PROJECT_SENTINEL,
  type ChatFilterFacets,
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
import { AlarmClock, FolderMinus } from "@multica/ui/icons";
import { ActorAvatar } from "../../common/actor-avatar";
import {
  FilterMenu,
  FilterMenuValueItem,
  useFilterMenuState,
  type FilterMenuDimension,
  type FilterMenuGroup,
  type FilterMenuValueHit,
} from "../../common/filter-menu";
import {
  FilterOperatorToggle,
  ProjectSubContent,
} from "../../issues/components/issues-header";
import { ProjectIcon } from "../../projects/components/project-icon";
import { useT } from "../../i18n";
import {
  ActivitySubContent,
  AgentStateSubContent,
  AgentSubContent,
  CHAT_AGENT_STATE_ICONS,
  CHAT_FILTER_ICONS,
  useChatFilterChips,
  useChatFilterLabels,
} from "./chat-filter-options";

const CHAT_KEYS: readonly ChatFilterDimension[] = [
  "unread",
  "agent",
  "project",
  "activity",
];
const LIVE_KEYS: readonly ChatFilterDimension[] = ["agentState", "waiting"];

export function ChatFilterMenu({
  tab,
  filters,
  facets,
  agents,
}: {
  tab: ChatTab;
  filters: ChatFilters;
  facets: ChatFilterFacets;
  agents: readonly Agent[];
}) {
  const { t } = useT("chat");
  const wsId = useWorkspaceId();
  const labels = useChatFilterLabels();

  const setUnreadOnly = useChatFilterStore((s) => s.setUnreadOnly);
  const toggleAgent = useChatFilterStore((s) => s.toggleAgent);
  const toggleProject = useChatFilterStore((s) => s.toggleProject);
  const setActivity = useChatFilterStore((s) => s.setActivity);
  const setAgentState = useChatFilterStore((s) => s.setAgentState);
  const setWaitingOnly = useChatFilterStore((s) => s.setWaitingOnly);
  const setNegated = useChatFilterStore((s) => s.setNegated);
  const clearTabFilters = useChatFilterStore((s) => s.clearTabFilters);

  const chips = useChatFilterChips(wsId, tab, filters, agents);
  const chipByKey = new Map(
    chips.map((chip) => [chip.key as ChatFilterDimension, chip]),
  );
  const activeKeysNow = chips.map((chip) => chip.key as ChatFilterDimension);
  const menuState = useFilterMenuState<ChatFilterDimension>(activeKeysNow);

  const { data: projects = [] } = useQuery({
    ...projectListOptions(wsId),
    enabled: menuState.open && menuState.query.length > 0,
  });

  const activeCount = activeChatFilterCount(filters, tab);
  const triggerLabel =
    activeCount > 0
      ? t(($) => $.filters.active_count, { count: activeCount })
      : t(($) => $.filters.button);

  const availableKeys =
    tab === "chats" ? [...CHAT_KEYS, ...LIVE_KEYS] : CHAT_KEYS;

  const countTrailing = (count: number) =>
    count > 0 ? (
      <span className="ml-auto shrink-0 whitespace-nowrap pl-3 text-caption tabular-nums text-muted-foreground">
        {count}
      </span>
    ) : undefined;

  const submenuBody = (key: ChatFilterDimension): ReactNode => {
    switch (key) {
      case "unread":
        return (
          <FilterMenuValueItem
            checked={filters.unreadOnly}
            onToggle={() => setUnreadOnly(wsId, !filters.unreadOnly)}
            icon={
              <span className="flex size-3.5 items-center justify-center">
                <span className="size-1.5 rounded-full bg-brand" />
              </span>
            }
            label={labels.unread}
            trailing={countTrailing(facets.unreadCount)}
          />
        );
      case "agent":
        return (
          <>
            <FilterOperatorToggle
              negated={filters.negated.includes("agent")}
              onNegatedChange={(negated) => setNegated(wsId, "agent", negated)}
              flush
            />
            <div className="min-h-0 max-h-72 overflow-x-hidden overflow-y-auto p-1.5">
              <AgentSubContent
                agents={agents}
                counts={facets.agents}
                selected={filters.agentIds}
                onToggle={(agentId) => toggleAgent(wsId, agentId)}
              />
            </div>
          </>
        );
      case "project":
        return (
          <>
            <FilterOperatorToggle
              negated={filters.negated.includes("project")}
              onNegatedChange={(negated) =>
                setNegated(wsId, "project", negated)
              }
              flush
            />
            <ProjectSubContent
              counts={facets.projects}
              selected={filters.projectIds.filter(
                (id) => id !== CHAT_NO_PROJECT_SENTINEL,
              )}
              onToggle={(id) => toggleProject(wsId, id)}
              includeNoProject={filters.projectIds.includes(
                CHAT_NO_PROJECT_SENTINEL,
              )}
              onToggleNoProject={() =>
                toggleProject(wsId, CHAT_NO_PROJECT_SENTINEL)
              }
              noProjectCount={facets.noProjectCount}
            />
          </>
        );
      case "activity":
        return (
          <ActivitySubContent
            counts={facets.activity}
            selected={filters.activity}
            onSelect={(preset) => setActivity(wsId, preset)}
          />
        );
      case "agentState":
        return (
          <AgentStateSubContent
            counts={facets.agentState}
            selected={filters.agentState}
            onSelect={(state) => setAgentState(wsId, state)}
          />
        );
      case "waiting":
        return (
          <FilterMenuValueItem
            checked={filters.waitingOnly}
            onToggle={() => setWaitingOnly(wsId, !filters.waitingOnly)}
            icon={<AlarmClock className="size-3.5 text-brand" />}
            label={labels.waiting}
            trailing={countTrailing(facets.waitingCount)}
          />
        );
    }
  };

  const dimensions: FilterMenuDimension<ChatFilterDimension>[] =
    availableKeys.map((key) => {
      const chip = chipByKey.get(key);
      return {
        key,
        icon: CHAT_FILTER_ICONS[key],
        label: labels.dimension[key],
        activeSummary: chip
          ? { value: chip.value, negated: chip.negated }
          : undefined,
        flushContent: key === "project" || key === "agent",
        renderSubmenu: () => submenuBody(key),
      };
    });

  const groups: FilterMenuGroup<ChatFilterDimension>[] = [
    { title: t(($) => $.filters.section_chat), keys: CHAT_KEYS },
    { title: t(($) => $.filters.section_live), keys: LIVE_KEYS },
  ];

  const valueHits: FilterMenuValueHit<ChatFilterDimension>[] = [];
  if (menuState.query) {
    valueHits.push({
      key: "unread",
      value: "unread",
      label: labels.unread,
      checked: filters.unreadOnly,
      onToggle: () => setUnreadOnly(wsId, !filters.unreadOnly),
    });

    const agentNegated = filters.negated.includes("agent");
    for (const agent of agents) {
      valueHits.push({
        key: "agent",
        value: agent.id,
        label: agent.name,
        icon: (
          <ActorAvatar
            actorType="agent"
            actorId={agent.id}
            name={agent.name}
            avatarUrl={agent.avatar_url}
            size="xs"
          />
        ),
        checked: filters.agentIds.includes(agent.id),
        negated: agentNegated,
        onToggle: () => toggleAgent(wsId, agent.id),
      });
    }

    const projectNegated = filters.negated.includes("project");
    valueHits.push({
      key: "project",
      value: CHAT_NO_PROJECT_SENTINEL,
      label: labels.noProject,
      icon: <FolderMinus className="size-3.5 text-muted-foreground" />,
      checked: filters.projectIds.includes(CHAT_NO_PROJECT_SENTINEL),
      negated: projectNegated,
      onToggle: () => toggleProject(wsId, CHAT_NO_PROJECT_SENTINEL),
    });
    for (const project of projects) {
      valueHits.push({
        key: "project",
        value: project.id,
        label: project.title,
        icon: <ProjectIcon project={project} size="sm" />,
        checked: filters.projectIds.includes(project.id),
        negated: projectNegated,
        onToggle: () => toggleProject(wsId, project.id),
      });
    }

    for (const preset of CHAT_ACTIVITY_PRESETS) {
      valueHits.push({
        key: "activity",
        value: preset,
        label: labels.activity[preset],
        checked: filters.activity === preset,
        onToggle: () =>
          setActivity(wsId, filters.activity === preset ? null : preset),
      });
    }

    if (tab === "chats") {
      for (const state of CHAT_AGENT_STATE_FILTERS) {
        const Icon = CHAT_AGENT_STATE_ICONS[state];
        valueHits.push({
          key: "agentState",
          value: state,
          label: labels.agentState[state],
          icon: <Icon className="size-3.5 text-muted-foreground" />,
          checked: filters.agentState === state,
          onToggle: () =>
            setAgentState(wsId, filters.agentState === state ? null : state),
        });
      }

      valueHits.push({
        key: "waiting",
        value: "waiting",
        label: labels.waiting,
        checked: filters.waitingOnly,
        onToggle: () => setWaitingOnly(wsId, !filters.waitingOnly),
      });
    }
  }

  return (
    <FilterMenu
      state={menuState}
      activeCount={activeCount}
      triggerLabel={triggerLabel}
      dimensions={dimensions}
      groups={groups}
      valueHits={valueHits}
      onReset={() => clearTabFilters(wsId, tab)}
    />
  );
}
