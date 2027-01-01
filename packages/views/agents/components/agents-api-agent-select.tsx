"use client";

import { useT } from "../../i18n";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { agentsApiAgentsOptions, agentsApiEnvironmentsOptions } from "@multica/core/runtimes/agents-api";

import { RemoteAgentSelect } from "./remote-agent-select";

export function AgentsApiAgentSelect({
  value,
  onChange,
  disabled = false,
  workspaceId,
  environmentId,
  onEnvironmentChange,
}: {
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
  workspaceId?: string;
  environmentId: string;
  onEnvironmentChange: (id: string) => void;
}) {
  const currentWorkspaceId = useWorkspaceId();
  const wsId = workspaceId ?? currentWorkspaceId;
  const { t } = useT("runtimes");
  const { t: agentText } = useT("agents");
  const query = useQuery(agentsApiAgentsOptions(wsId));
  const environments = useQuery(agentsApiEnvironmentsOptions(wsId));
  return (<>
    <RemoteAgentSelect
      value={value}
      onChange={onChange}
      disabled={disabled}
      query={query}
      labels={{
        label: t(($) => $.managed_connection.agent),
        placeholder: t(($) => $.agents_api.select_agent),
        hint: agentText(($) => $.inspector.agents_api_execution_note),
        loading: t(($) => $.managed_connection.loading),
        empty: t(($) => $.agents_api.no_agents),
        missing: t(($) => $.managed_connection.agent_unavailable),
        refresh: t(($) => $.managed_connection.refresh_catalog),
      }}
    />
    <RemoteAgentSelect
      value={environmentId}
      onChange={onEnvironmentChange}
      disabled={disabled}
      query={environments}
      labels={{
        label: t(($) => $.managed_connection.environment),
        placeholder: t(($) => $.managed_connection.select_environment),
        empty: t(($) => $.agents_api.no_environments),
        hint: "",
        loading: t(($) => $.managed_connection.loading),
        missing: t(($) => $.managed_connection.select_environment),
        refresh: t(($) => $.managed_connection.refresh_catalog),
      }}
    />
  </>);
}
