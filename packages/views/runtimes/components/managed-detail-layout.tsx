import type { Agent } from "@multica/core/types";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { OBJECT_PAGE_BODY } from "../../layout/object-page";

export function ManageRow({
  title,
  hint,
  destructive,
  children,
}: {
  title: string;
  hint?: string;
  destructive?: boolean;
  children: React.ReactNode;
}) {
  return (
    <div className="space-y-1 px-4 py-3">
      <div className="flex items-center justify-between gap-3">
        <p
          className={cn(
            "min-w-0 text-body font-medium",
            destructive && "text-destructive",
          )}
        >
          {title}
        </p>
        <div className="shrink-0">{children}</div>
      </div>
      {hint ? <p className="text-pretty text-caption text-muted-foreground">{hint}</p> : null}
    </div>
  );
}

export function AgentNames({ agents }: { agents: Agent[] }) {
  if (agents.length === 0) return null;
  return (
    <ul className="max-h-40 space-y-1 overflow-y-auto rounded-md bg-muted/60 px-3 py-2 text-caption">
      {agents.map((agent) => (
        <li key={agent.id} className="truncate">
          {agent.name}
        </li>
      ))}
    </ul>
  );
}

export function ManagedBodySkeleton() {
  return (
    <div className={cn(OBJECT_PAGE_BODY, "space-y-8")}>
      <div className="flex items-center gap-3">
        <Skeleton className="size-12 rounded-xl" />
        <div className="flex-1 space-y-2">
          <Skeleton className="h-5 w-56" />
          <Skeleton className="h-4 w-40" />
        </div>
      </div>
      <Skeleton className="h-64 w-full rounded-lg" />
    </div>
  );
}
