import { Badge } from "@multica/ui/components/ui/badge";

export type ManagedStatus = "stopped" | "online" | "error" | "offline" | "starting";
export type ManagedBadgeStatus = "not_configured" | ManagedStatus;

export function managedStatus(connection: { enabled: boolean; status: string }): ManagedStatus {
  if (!connection.enabled) return "stopped";
  if (connection.status === "online") return "online";
  if (connection.status === "error") return "error";
  if (connection.status === "offline") return "offline";
  return "starting";
}

export function ManagedStatusBadge({
  connection,
  labelForStatus,
}: {
  labelForStatus: (status: ManagedBadgeStatus) => string;
  connection: { configured: boolean; enabled: boolean; status: string };
}) {
  const status = connection.configured ? managedStatus(connection) : "not_configured";
  const tone =
    status === "online"
      ? "bg-success/10 text-success"
      : status === "error"
        ? "bg-destructive/10 text-destructive"
        : status === "starting"
          ? "bg-warning/10 text-warning"
          : "bg-muted text-muted-foreground";
  return (
    <Badge variant="secondary" className={tone}>
      <span aria-hidden="true" className="size-1.5 rounded-full bg-current" />
      {labelForStatus(status)}
    </Badge>
  );
}
