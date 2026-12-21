import type { ReactNode } from "react";
import { ChevronRight, type Settings2 } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";

export function ConnectionDisclosure({
  icon: Icon,
  title,
  summary,
  open,
  onToggle,
  children,
}: {
  icon: typeof Settings2;
  title: string;
  summary: string;
  open: boolean;
  onToggle: () => void;
  children: ReactNode;
}) {
  return (
    <div>
      <button
        type="button"
        aria-expanded={open}
        onClick={onToggle}
        className="flex w-full items-center gap-2 px-3 py-2.5 text-left transition-colors hover:bg-accent/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
      >
        <Icon aria-hidden="true" className="size-3.5 text-muted-foreground" />
        <span className="flex-1 text-label font-medium">{title}</span>
        <span className="truncate text-caption tabular-nums text-muted-foreground">
          {summary}
        </span>
        <ChevronRight
          aria-hidden="true"
          className={cn(
            "size-3.5 shrink-0 text-muted-foreground transition-transform",
            open && "rotate-90",
          )}
        />
      </button>
      {open ? <div className="space-y-3 px-3 pb-3">{children}</div> : null}
    </div>
  );
}
