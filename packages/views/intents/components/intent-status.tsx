"use client";

import { toast } from "sonner";
import { useUpdateIntent } from "@multica/core/intents";
import { INTENT_STATUSES, type IntentStatus } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { ChevronDown } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { elapsedParts } from "./format";

const STATUS_DOT: Record<IntentStatus, string> = {
  on_track: "bg-success",
  at_risk: "bg-warning",
  stuck: "bg-destructive",
  met: "bg-info",
  paused: "bg-muted-foreground/50",
};

function isKnownStatus(status: string): status is IntentStatus {
  return (INTENT_STATUSES as readonly string[]).includes(status);
}

export function useIntentStatusLabel() {
  const { t } = useT("intents");
  return (status: string) => (isKnownStatus(status) ? t(($) => $.status[status]) : t(($) => $.status.unknown));
}

/** "for 3 d": how long the intent has been in its status. */
export function useStatusDuration() {
  const { t } = useT("intents");
  return (since: string): string | null => {
    const parts = elapsedParts(since);
    if (!parts) return null;
    const duration = t(($) => $.duration[parts.unit], { n: parts.n });
    return t(($) => $.status.for, { duration });
  };
}

function StatusDot({ status }: { status: string }) {
  return (
    <span
      aria-hidden="true"
      className={cn("size-2 shrink-0 rounded-full", isKnownStatus(status) ? STATUS_DOT[status] : "bg-muted-foreground/50")}
    />
  );
}

/** Read-only status chip: dot + name (never color alone) + time in status. */
export function IntentStatusChip({ status, since }: { status: string; since?: string }) {
  const labelOf = useIntentStatusLabel();
  const durationOf = useStatusDuration();
  const duration = since ? durationOf(since) : null;
  return (
    <span className="inline-flex min-w-0 items-center gap-1.5 text-caption">
      <StatusDot status={status} />
      <span className="font-medium text-foreground">{labelOf(status)}</span>
      {duration && <span className="truncate text-muted-foreground">{duration}</span>}
    </span>
  );
}

/**
 * Status control for one intent. The change shows at once (optimistic, with
 * rollback and a toast if the server refuses).
 */
export function IntentStatusMenu({ intentId, status, since }: { intentId: string; status: string; since: string }) {
  const { t } = useT("intents");
  const labelOf = useIntentStatusLabel();
  const update = useUpdateIntent();
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <Button variant="outline" size="sm" aria-label={`${t(($) => $.status.change)}: ${labelOf(status)}`} className="min-h-10 sm:min-h-0" />
        }
      >
        <IntentStatusChip status={status} since={since} />
        <ChevronDown aria-hidden="true" className="size-3 text-muted-foreground" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-44">
        <DropdownMenuRadioGroup
          value={status}
          onValueChange={(value) => {
            if (!isKnownStatus(value) || value === status) return;
            update.mutateAsync({ id: intentId, status: value }).catch(() => {
              toast.error(t(($) => $.status.error));
            });
          }}
        >
          {INTENT_STATUSES.map((value) => (
            <DropdownMenuRadioItem key={value} value={value}>
              <StatusDot status={value} />
              {labelOf(value)}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
