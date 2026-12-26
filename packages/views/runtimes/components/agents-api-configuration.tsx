"use client";

import { useT } from "../../i18n";
import { ConnectionConfiguration } from "./connection-configuration";
import { toast } from "sonner";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { agentsApiOptions } from "@multica/core/runtimes/agents-api";
import { AgentsApiConnectForm } from "./agents-api-connect-form";

/**
 * Connects the workspace to AgentsApi. An existing connection is managed section
 * by section on the AgentsApi runtime page.
 */
export function AgentsApiConfiguration({
  onConnected,
}: {
  /** Called after a first-time connection succeeds. */
  onConnected?: () => void;
} = {}) {
  const wsId = useWorkspaceId();
  const query = useQuery(agentsApiOptions(wsId));
  const { t } = useT("runtimes");
  const connected = t(($) => $.agents_api.connect.connected);
  return (
    <ConnectionConfiguration wsId={wsId} query={query} labels={{
      loading: t(($) => $.managed_connection.loading), unavailable: t(($) => $.agents_api.unavailable),
      connected, adminHint: t(($) => $.agents_api.page.not_connected_hint),
    }}>
      {(connection) => (
        <AgentsApiConnectForm wsId={wsId} connection={connection}
          submitLabel={t(($) => $.managed_connection.connect.submit)}
          onConnected={() => { toast.success(connected); onConnected?.(); }} />
      )}
    </ConnectionConfiguration>
  );
}
