"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { Bot } from "@multica/ui/icons";
import { useAuthStore } from "@multica/core/auth";
import { useChatStore } from "@multica/core/chat";
import { useCurrentWorkspace } from "@multica/core/paths";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { useT } from "../../i18n";
import { canAssignAgent } from "../../issues/components/pickers/assignee-picker";
import { SettingsInsetBlock, SettingsRow } from "./settings-layout";

const LAST_USED_AGENT = "last-used";

/**
 * The agent Ask Multica starts a new chat with. Unset, a new chat goes to the
 * agent last chatted with. Stored on this device per workspace.
 */
export function QuickChatAgentRow({ inset = false }: { inset?: boolean } = {}) {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const workspaceName = workspace?.name ?? t(($) => $.page.workspace_fallback);
  const user = useAuthStore((s) => s.user);
  const enabled = useChatStore((s) => s.floatingChatEnabled);
  const agentId = useChatStore((s) => s.quickChatAgentId);
  const setAgentId = useChatStore((s) => s.setQuickChatAgentId);
  const { data: agents = [] } = useQuery({ ...agentListOptions(wsId), enabled: !!wsId });
  const { data: members = [] } = useQuery({ ...memberListOptions(wsId), enabled: !!wsId });
  const role = members.find((member) => member.user_id === user?.id)?.role;

  const options = useMemo(
    () => [
      { value: LAST_USED_AGENT, label: t(($) => $.chat.ask_agent_last_used) },
      ...agents
        .filter((agent) => !agent.archived_at && canAssignAgent(agent, user?.id, role))
        .map((agent) => ({ value: agent.id, label: agent.name })),
    ],
    [agents, user?.id, role, t],
  );
  const value = options.some((option) => option.value === agentId) ? agentId! : LAST_USED_AGENT;
  const label = t(($) => $.chat.ask_agent_label);

  const selectControl = (
    <Select
      items={options}
      value={value}
      disabled={!enabled}
      onValueChange={(next) => {
        if (next) setAgentId(next === LAST_USED_AGENT ? null : next);
      }}
    >
      <SelectTrigger size="sm" className={inset ? "w-44 bg-surface" : "w-full"} aria-label={label}>
        <SelectValue>{options.find((option) => option.value === value)?.label}</SelectValue>
      </SelectTrigger>
      <SelectContent align="end">
        {options.map((option) => (
          <SelectItem key={option.value} value={option.value}>
            {option.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );

  if (inset) {
    return (
      <SettingsInsetBlock className={!enabled ? "opacity-55" : undefined}>
        <div className="flex min-w-0 items-center gap-3">
          <span
            aria-hidden="true"
            className="grid size-7.5 shrink-0 place-items-center rounded-lg border border-surface-border bg-surface text-foreground shadow-surface"
          >
            <Bot className="size-3.5" />
          </span>
          <div className="min-w-0">
            <div className="truncate text-label font-medium leading-5 text-foreground">
              {label}
            </div>
            <div className="truncate text-caption leading-4 text-muted-foreground">
              {t(($) => $.layout.scope.workspace_only, { name: workspaceName })}
            </div>
          </div>
        </div>
        <div className="shrink-0">{selectControl}</div>
      </SettingsInsetBlock>
    );
  }

  return (
    <SettingsRow label={label} description={t(($) => $.chat.ask_agent_hint)} size="select">
      {selectControl}
    </SettingsRow>
  );
}
