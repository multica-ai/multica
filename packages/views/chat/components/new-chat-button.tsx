"use client";

import React, { useMemo, useState } from "react";
import { ChevronDown, Plus } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Tooltip, TooltipTrigger, TooltipContent } from "@multica/ui/components/ui/tooltip";
import { ActorAvatar } from "../../common/actor-avatar";
import {
  PickerEmpty,
  PickerItem,
  PickerSection,
  PropertyPicker,
} from "../../issues/components/pickers/property-picker";
import { matchesPinyin } from "../../editor/extensions/pinyin-match";
import type { Agent, Squad } from "@multica/core/types";
import { isAgentRuntimeBound } from "@multica/core/agents";
import { toast } from "sonner";
import { useT } from "../../i18n";

/**
 * Shared by the new-chat button and the composer. A squad and its
 * leader are distinct choices even when they use the same runtime.
 */
export function AgentPicker({
  agents,
  squads = [],
  userId,
  currentAgentId,
  currentSquadId,
  onSelect,
  trigger,
  triggerRender,
  tooltip,
  side = "bottom",
  align = "start",
}: {
  agents: Agent[];
  squads?: Squad[];
  userId: string | undefined;
  currentAgentId?: string;
  currentSquadId?: string;
  onSelect: (agent: Agent, squad?: Squad) => void;
  trigger: React.ReactNode;
  triggerRender: React.ReactElement;
  tooltip?: React.ReactNode;
  side?: "top" | "bottom";
  align?: "start" | "center" | "end";
}) {
  const { t } = useT("chat");
  const { t: tIssues } = useT("issues");
  const [open, setOpen] = useState(false);
  const [filter, setFilter] = useState("");
  const { mine, others } = useMemo(() => {
    const mine: Agent[] = [];
    const others: Agent[] = [];
    for (const a of agents) {
      if (a.owner_id === userId) mine.push(a);
      else others.push(a);
    }
    return { mine, others };
  }, [agents, userId]);

  const query = filter.trim().toLowerCase();
  const matches = (name: string) =>
    !query || name.toLowerCase().includes(query) || matchesPinyin(name, query);
  const filteredMine = mine.filter((agent) => matches(agent.name));
  const filteredOthers = others.filter((agent) => matches(agent.name));

  const leaders = new Map(agents.map((agent) => [agent.id, agent]));
  const filteredSquads = squads.flatMap((squad) => {
    const leader = leaders.get(squad.leader_id);
    return leader && !squad.archived_at && matches(squad.name) ? [{ squad, leader }] : [];
  });

  const handlePick = (agent: Agent) => {
    onSelect(agent);
    setOpen(false);
  };

  return (
    <PropertyPicker
      open={open}
      onOpenChange={setOpen}
      width="w-64"
      align={align}
      side={side}
      searchable
      searchPlaceholder={t(($) => $.window.agent_filter_placeholder)}
      onSearchChange={setFilter}
      triggerRender={triggerRender}
      trigger={trigger}
      tooltip={tooltip}
    >
      {filteredMine.length === 0 && filteredOthers.length === 0 && filteredSquads.length === 0 ? (
        <PickerEmpty />
      ) : (
        <>
          {filteredMine.length > 0 && (
            <PickerSection label={t(($) => $.window.my_agents)}>
              {filteredMine.map((agent) => (
                <AgentPickerItem
                  key={agent.id}
                  agent={agent}
                  isCurrent={agent.id === currentAgentId}
                  onSelect={handlePick}
                />
              ))}
            </PickerSection>
          )}
          {filteredSquads.length > 0 && (
            <PickerSection label={tIssues(($) => $.pickers.assignee.squads_group)}>
              {filteredSquads.map(({ squad, leader }) => (
                <AgentPickerItem
                  key={squad.id}
                  agent={leader}
                  squad={squad}
                  isCurrent={squad.id === currentSquadId}
                  onSelect={() => {
                    onSelect(leader, squad);
                    setOpen(false);
                  }}
                />
              ))}
            </PickerSection>
          )}
          {filteredOthers.length > 0 && (
            <PickerSection label={t(($) => $.window.others)}>
              {filteredOthers.map((agent) => (
                <AgentPickerItem
                  key={agent.id}
                  agent={agent}
                  isCurrent={agent.id === currentAgentId}
                  onSelect={handlePick}
                />
              ))}
            </PickerSection>
          )}
        </>
      )}
    </PropertyPicker>
  );
}

function AgentPickerItem({
  agent,
  squad,
  isCurrent,
  onSelect,
}: {
  agent: Agent;
  squad?: Squad;
  isCurrent: boolean;
  onSelect: (agent: Agent) => void;
}) {
  const { t } = useT("chat");
  const runtimeBound = isAgentRuntimeBound(agent);
  return (
    <PickerItem
      selected={isCurrent}
      disabled={!runtimeBound}
      tooltip={
        runtimeBound ? undefined : t(($) => $.window.agent_needs_runtime_hint)
      }
      onClick={() => onSelect(agent)}
    >
      <ActorAvatar
        actorType={squad ? "squad" : "agent"}
        actorId={squad?.id ?? agent.id}
        size="md"
        enableHoverCard
        showStatusDot={!squad}
      />
      <span className="truncate flex-1">{squad?.name ?? agent.name}</span>
      {!runtimeBound && (
        <span className="shrink-0 text-micro text-warning">
          {t(($) => $.window.agent_needs_runtime)}
        </span>
      )}
    </PickerItem>
  );
}

/**
 * "New chat" ⊕ button. Per the Chat V2 design, starting a new chat is where the
 * agent is chosen — so this opens an AgentPicker and reports the pick via
 * `onStart`. No agent is pre-checked: a new chat has no "current" agent yet.
 * Skip the menu for one available recipient. With none, show the empty state.
 */
export function NewChatButton({
  agents,
  squads = [],
  userId,
  onStart,
  side = "bottom",
}: {
  agents: Agent[];
  squads?: Squad[];
  userId: string | undefined;
  onStart: (agent: Agent | null, squad?: Squad) => void;
  side?: "top" | "bottom";
}) {
  const { t } = useT("chat");
  const label = t(($) => $.window.new_chat_tooltip);

  if (agents.length <= 1 && squads.length === 0) {
    const only = agents[0] ?? null;
    return (
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant="ghost"
              size="icon-sm"
              className="text-muted-foreground"
              aria-label={label}
              onClick={() => {
                if (only && !isAgentRuntimeBound(only)) {
                  toast.error(t(($) => $.input.runtime_required_toast));
                  return;
                }
                onStart(only);
              }}
            />
          }
        >
          <Plus />
        </TooltipTrigger>
        <TooltipContent side={side === "top" ? "top" : "bottom"}>{label}</TooltipContent>
      </Tooltip>
    );
  }

  return (
    <AgentPicker
      agents={agents}
      userId={userId}
      squads={squads}
      onSelect={onStart}
      side={side}
      align="start"
      triggerRender={
        <IconButton
          variant="ghost"
          size="icon-sm"
          className="text-muted-foreground"
          label={label}
          tooltipSide={side === "top" ? "top" : "bottom"}
        />
      }
      trigger={<Plus />}
    />
  );
}

export function AgentDropdown({
  agents,
  squads,
  activeAgent,
  activeSquad,
  userId,
  onSelect,
}: {
  agents: Agent[];
  squads: Squad[];
  activeAgent: Agent | null;
  activeSquad?: Squad;
  userId: string | undefined;
  onSelect: (agent: Agent, squad?: Squad) => void;
}) {
  const { t } = useT("chat");
  const recipient = activeSquad ?? activeAgent;
  if (!recipient && agents.length === 0) {
    return <span className="text-caption text-muted-foreground">{t(($) => $.window.no_agents)}</span>;
  }

  return (
    <AgentPicker
      agents={agents}
      squads={squads}
      userId={userId}
      currentAgentId={activeSquad ? undefined : activeAgent?.id}
      currentSquadId={activeSquad?.id}
      onSelect={onSelect}
      side="top"
      triggerRender={
        <button
          type="button"
          className="flex min-w-0 max-w-full items-center gap-1 rounded-md px-1 py-1 cursor-pointer outline-none transition-colors hover:bg-accent aria-expanded:bg-accent"
        />
      }
      trigger={
        <>
          {recipient && (
            <span className="shrink-0">
              <ActorAvatar
                actorType={activeSquad ? "squad" : "agent"}
                actorId={recipient.id}
                size="md"
                enableHoverCard
                showStatusDot={!activeSquad}
              />
            </span>
          )}
          <span className="min-w-0 text-caption font-medium max-w-28 truncate">
            {recipient?.name ?? t(($) => $.window.new_chat_tooltip)}
          </span>
          <ChevronDown className="size-3 text-muted-foreground shrink-0" />
        </>
      }
    />
  );
}
