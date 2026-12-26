"use client";

import { useT } from "../../i18n";
import { ConnectionManagement, DisconnectConnectionDialog, type DisconnectDialogProps } from "./connection-management";
import { toast } from "sonner";
import { useQuery } from "@tanstack/react-query";
import type { Agent } from "@multica/core/types";
import { useWorkspaceId } from "@multica/core/hooks";
import { CONTEXTDB_AGENTS_API_NAME } from "@multica/core/runtimes";
import {
  agentsApiOptions,
  useDisconnectAgentsApi,
  useResumeAgentsApi,
  useStopAgentsApi,
  type AgentsApiConnection,
} from "@multica/core/runtimes/agents-api";
import { ConnectionSummary, ManagedConnectionDetail } from "./managed-connection-detail";
import { AgentsApiConfiguration } from "./agents-api-configuration";
import {
  AgentsApiConnectionCard,
  AgentsApiLimitsCard,
  savedAgentsApiInput,
} from "./agents-api-connection-cards";

export const AGENTS_API_RUNTIME_LOCATOR = "agents-api";

export function AgentsApiDetailPage() {
  const { t } = useT("runtimes");
  const wsId = useWorkspaceId();
  const connection = useQuery(agentsApiOptions(wsId));
  return (
    <ManagedConnectionDetail
      wsId={wsId}
      provider="agents_api"
      title={CONTEXTDB_AGENTS_API_NAME}
      connection={connection}
      labels={{
        status: (status) => t(($) => $.managed_connection.status[status]),
        unavailable: t(($) => $.agents_api.unavailable),
        createAgent: t(($) => $.managed_connection.create_agent),
        configuration: t(($) => $.managed_connection.page.configuration),
        notConnectedTitle: t(($) => $.agents_api.page.not_connected_title),
        notConnectedHint: t(($) => $.agents_api.page.not_connected_hint),
        disconnected: t(($) => $.agents_api.disconnect_confirm.done),
      }}
      Summary={AgentsApiSummary}
      Configuration={AgentsApiConfiguration}
      ConnectionCard={AgentsApiConnectionCard}
      LimitsCard={AgentsApiLimitsCard}
      ManageCard={ManageCard}
    />
  );
}

function AgentsApiSummary({
  data,
  agentCount,
}: {
  data: AgentsApiConnection;
  agentCount: number;
}) {
  const { t } = useT("runtimes");
  return <ConnectionSummary endpoint={data.baseUrl}
    agents={t(($) => $.managed_connection.agent_count, { count: agentCount })}
    workload={data.enabled && data.status === "online"
          ? t(($) => $.managed_connection.usage, {
              active: data.activeRuns,
              limit: data.maxConcurrency,
              queued: data.queuedRuns,
            })
          : t(($) => $.managed_connection.page.workload_idle)} />;
}

function ManageCard({
  wsId,
  data,
  boundAgents,
  onDisconnected,
}: {
  wsId: string;
  data: AgentsApiConnection;
  boundAgents: Agent[];
  onDisconnected: () => void;
}) {
  const { t } = useT("runtimes");
  const stop = useStopAgentsApi(wsId);
  const resume = useResumeAgentsApi(wsId);
  return (
    <ConnectionManagement providerKey="agents_api" enabled={data.enabled} boundAgents={boundAgents}
      pausing={stop.isPending} resuming={resume.isPending}
      pause={(settled) => stop.mutate(undefined, {
        onError: (err) => toast.error(err.message), onSettled: settled,
      })}
      resume={() => resume.mutate(savedAgentsApiInput(data, t(($) => $.agents_api.cloud_title)), {
        onSuccess: () => toast.success(t(($) => $.agents_api.page.resumed)),
        onError: (err) => toast.error(err.message),
      })}
      disconnectDialog={(onClose) => (
        <DisconnectAgentsApiDialog wsId={wsId} agents={boundAgents}
          onClose={onClose} onDisconnected={onDisconnected} />
      )}
    />
  );
}

export function DisconnectAgentsApiDialog({ wsId, ...props }: DisconnectDialogProps) {
  const disconnect = useDisconnectAgentsApi(wsId);
  return <DisconnectConnectionDialog {...props} providerKey="agents_api"
    pending={disconnect.isPending} disconnect={disconnect.mutate} />;
}
