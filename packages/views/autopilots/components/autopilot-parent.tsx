"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { ChevronDown, X } from "@multica/ui/icons";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { IssuePickerModal } from "../../modals/issue-picker-modal";

export function AutopilotParent({
  id,
  onChange,
  compact = false,
}: {
  id: string | null;
  onChange?: (id: string | null) => void;
  compact?: boolean;
}) {
  const { t } = useT("autopilots");
  const { t: issues } = useT("issues");
  const [open, setOpen] = useState(false);
  const wsId = useWorkspaceId();
  const { data, isLoading, isError } = useQuery({
    ...issueDetailOptions(wsId, id ?? ""),
    enabled: !!id,
    retry: false,
  });

  const value = !id ? (
    <span className="truncate text-muted-foreground">{issues(($) => $.swimlane.no_parent)}</span>
  ) : isLoading ? (
    <Skeleton className="h-4 w-24" />
  ) : isError || !data ? (
    <span className="truncate text-muted-foreground">{t(($) => $.dialog.parent_unavailable)}</span>
  ) : (
    <span className="truncate" title={data.title}>{data.identifier} {data.title}</span>
  );
  if (!onChange) return value;

  return (
    <div className={cn("flex min-w-0 flex-1 items-center gap-1", !compact && "rounded-md border bg-background pr-1")}>
      <button
        type="button"
        aria-label={issues(($) => $.actions.set_parent_issue)}
        aria-haspopup="dialog"
        onClick={() => setOpen(true)}
        className={cn(
          "flex min-w-0 flex-1 items-center justify-between gap-1.5 rounded-md text-left hover:bg-accent/40",
          !compact && "px-3 py-2 text-body font-medium",
        )}
      >
        {value}
        <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />
      </button>
      {id && (
        <button
          type="button"
          aria-label={issues(($) => $.actions.remove_parent_issue)}
          onClick={() => onChange(null)}
          className="shrink-0 rounded-sm p-1 text-muted-foreground hover:bg-accent hover:text-foreground"
        >
          <X className="size-3.5" />
        </button>
      )}
      <IssuePickerModal
        open={open}
        onOpenChange={setOpen}
        title={issues(($) => $.detail.section_parent_issue)}
        description={t(($) => $.dialog.parent_hint)}
        excludeIds={[]}
        onSelect={(issue) => onChange(issue.id)}
      />
    </div>
  );
}
