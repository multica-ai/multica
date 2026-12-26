"use client";
import { ConnectionConfiguration } from "./connection-configuration";
import { toast } from "sonner";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { qoderOptions } from "@multica/core/runtimes/qoder";
import { QoderConnectForm } from "./qoder-connect-form";
import { useT } from "../../i18n";

/**
 * Connects the workspace to Qoder. An existing connection is managed section
 * by section on the Qoder runtime page.
 */
export function QoderConfiguration({
  onConnected,
}: {
  /** Called after a first-time connection succeeds. */
  onConnected?: () => void;
} = {}) {
  const wsId = useWorkspaceId();
  const query = useQuery(qoderOptions(wsId));
  const { t } = useT("runtimes");
  const connected = t(($) => $.qoder.connect.connected);
  return (
    <ConnectionConfiguration wsId={wsId} query={query} labels={{
      loading: t(($) => $.managed_connection.loading), unavailable: t(($) => $.qoder.unavailable),
      connected, adminHint: t(($) => $.qoder.page.not_connected_hint),
    }}>
      {(connection) => (
        <QoderConnectForm wsId={wsId} connection={connection}
          submitLabel={t(($) => $.managed_connection.connect.submit)}
          onConnected={() => { toast.success(connected); onConnected?.(); }} />
      )}
    </ConnectionConfiguration>
  );
}
