import type { QoderConnection } from "@multica/core/runtimes/qoder";
import { Badge } from "@multica/ui/components/ui/badge";
import { useT } from "../../i18n";

export function QoderStatusBadge({
  connection,
}: {
  connection: QoderConnection;
}) {
  const { t } = useT("runtimes");
  const status = !connection.configured
    ? "not_configured"
    : !connection.enabled
      ? "stopped"
      : connection.status === "online"
        ? "online"
        : connection.status === "error"
          ? "error"
          : connection.status === "offline"
            ? "offline"
            : "starting";
  const variant =
    status === "online"
      ? "success"
      : status === "error"
        ? "destructive"
        : status === "starting"
          ? "warning"
          : "neutral";
  return (
    <Badge variant={variant} dot live={status === "starting"}>
      {t(($) => $.qoder[status])}
    </Badge>
  );
}
