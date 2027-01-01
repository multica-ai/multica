import type { ReactNode } from "react";
import type { VCSProvider } from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";

export const VCS_PROVIDER_LABELS: Record<VCSProvider, string> = {
  forgejo: "Forgejo",
  gitea: "Gitea",
  gitlab: "GitLab",
};

/** The square logo tile code hosts share on this page. */
export function HostMark({ children }: { children: ReactNode }) {
  return (
    <span
      aria-hidden="true"
      className="flex size-9 shrink-0 items-center justify-center rounded-lg border border-surface-border bg-background text-foreground"
    >
      {children}
    </span>
  );
}

export function HostStatus({
  tone,
  label,
}: {
  tone: "success" | "muted";
  label: string;
}) {
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap text-caption font-normal",
        tone === "success" ? "text-success" : "text-muted-foreground",
      )}
    >
      {tone === "success" ? (
        <span aria-hidden="true" className="size-1.5 shrink-0 rounded-full bg-success" />
      ) : null}
      {label}
    </span>
  );
}
