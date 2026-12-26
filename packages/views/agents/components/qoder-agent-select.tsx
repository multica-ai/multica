"use client";

import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { qoderAgentsOptions } from "@multica/core/runtimes/qoder";
import { useT } from "../../i18n";

import { RemoteAgentSelect } from "./remote-agent-select";

export function QoderAgentSelect({
  value,
  onChange,
  disabled = false,
}: {
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
}) {
  const wsId = useWorkspaceId();
  const { t } = useT("runtimes");
  const query = useQuery(qoderAgentsOptions(wsId));
  return (
    <RemoteAgentSelect
      value={value}
      onChange={onChange}
      disabled={disabled}
      query={query}
      labels={{
        label: t(($) => $.managed_connection.agent),
        placeholder: t(($) => $.qoder.select_agent),
        hint: t(($) => $.qoder.agent_hint),
        loading: t(($) => $.managed_connection.loading),
        empty: t(($) => $.qoder.no_agents),
        missing: t(($) => $.managed_connection.agent_unavailable),
        refresh: t(($) => $.managed_connection.refresh_catalog),
      }}
    />
  );
}
