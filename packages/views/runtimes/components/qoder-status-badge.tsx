import type { ManagedConnectionStatus } from "@multica/core/runtimes/managed-cloud";
import { useT } from "../../i18n";
import { ManagedStatusBadge } from "./managed-status-badge";

export function QoderStatusBadge({ connection }: { connection: Pick<ManagedConnectionStatus, "configured" | "enabled" | "status"> }) {
  const { t } = useT("runtimes");
  return <ManagedStatusBadge connection={connection} labelForStatus={(status) => t(($) => $.managed_connection.status[status])} />;
}
