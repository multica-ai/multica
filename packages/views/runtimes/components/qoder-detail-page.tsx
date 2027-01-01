"use client";
import { ConnectionManagement, DisconnectConnectionDialog, type DisconnectDialogProps } from "./connection-management";
import { toast } from "sonner";
import { useQuery } from "@tanstack/react-query";
import type { Agent, AgentRuntime } from "@multica/core/types";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  QODER_REGIONS,
  qoderOptions,
  useDisconnectQoder,
  useResumeQoder,
  useStopQoder,
  type QoderConnection,
} from "@multica/core/runtimes/qoder";
import { ConnectionSummary, ManagedConnectionDetail } from "./managed-connection-detail";
import { useT } from "../../i18n";
import { QoderConfiguration } from "./qoder-configuration";
import {
  QoderConnectionCard,
  QoderLimitsCard,
  QoderRepositoriesCard,
  savedQoderInput,
} from "./qoder-connection-cards";

/** Route locator of the workspace's Qoder Cloud Agents page. */
export const QODER_RUNTIME_LOCATOR = "qoder";


/**
 * Whether a runtimes route locator names Qoder: its own locator, the machine
 * id its runtime registers under, or the id of a Qoder runtime.
 */
export function isQoderLocator(
  locator: string,
  runtimes: AgentRuntime[],
): boolean {
  return (
    locator === QODER_RUNTIME_LOCATOR ||
    locator.startsWith("cloud:qoder-managed-") ||
    runtimes.some(
      (runtime) => runtime.id === locator && runtime.provider === "qoder_cloud",
    )
  );
}

/**
 * The workspace's Qoder Cloud Agents: one shared connection, so the page
 * manages the connection directly instead of listing harnesses on a machine.
 */
export function QoderDetailPage() {
  const { t } = useT("runtimes");
  const wsId = useWorkspaceId();
  const connection = useQuery(qoderOptions(wsId));
  return (
    <ManagedConnectionDetail
      wsId={wsId}
      provider="qoder_cloud"
      title={t(($) => $.qoder.cloud_title)}
      connection={connection}
      labels={{
        status: (status) => t(($) => $.managed_connection.status[status]),
        unavailable: t(($) => $.qoder.unavailable),
        createAgent: t(($) => $.managed_connection.create_agent),
        configuration: t(($) => $.managed_connection.page.configuration),
        notConnectedTitle: t(($) => $.qoder.page.not_connected_title),
        notConnectedHint: t(($) => $.qoder.page.not_connected_hint),
        disconnected: t(($) => $.qoder.disconnect_confirm.done),
      }}
      Summary={QoderSummary}
      Configuration={QoderConfiguration}
      ConnectionCard={QoderConnectionCard}
      LimitsCard={QoderLimitsCard}
      ExtraConnectionCard={QoderRepositoriesCard}
      ManageCard={ManageCard}
    />
  );
}

function QoderSummary({
  data,
  agentCount,
}: {
  data: QoderConnection;
  agentCount: number;
}) {
  const { t } = useT("runtimes");
  const region =
    data.baseUrl === QODER_REGIONS.cn
      ? t(($) => $.qoder.region_cn)
      : t(($) => $.qoder.region_global);
  return <ConnectionSummary endpoint={region}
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
  data: QoderConnection;
  boundAgents: Agent[];
  onDisconnected: () => void;
}) {
  const { t } = useT("runtimes");
  const stop = useStopQoder(wsId);
  const resume = useResumeQoder(wsId);
  return (
    <ConnectionManagement providerKey="qoder" enabled={data.enabled} boundAgents={boundAgents}
      pausing={stop.isPending} resuming={resume.isPending}
      pause={(settled) => stop.mutate(undefined, {
        onError: (err) => toast.error(err.message), onSettled: settled,
      })}
      resume={() => resume.mutate(savedQoderInput(data, t(($) => $.qoder.cloud_title)), {
        onSuccess: () => toast.success(t(($) => $.qoder.page.resumed)),
        onError: (err) => toast.error(err.message),
      })}
      disconnectDialog={(onClose) => (
        <DisconnectQoderDialog wsId={wsId} agents={boundAgents}
          onClose={onClose} onDisconnected={onDisconnected} />
      )}
    />
  );
}

export function DisconnectQoderDialog({ wsId, ...props }: DisconnectDialogProps) {
  const disconnect = useDisconnectQoder(wsId);
  return <DisconnectConnectionDialog {...props} providerKey="qoder"
    pending={disconnect.isPending} disconnect={disconnect.mutate} />;
}
