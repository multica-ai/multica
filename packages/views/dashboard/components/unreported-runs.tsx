"use client";

import { useInfiniteQuery } from "@tanstack/react-query";
import {
  dashboardUnreportedRunsOptions,
  type DashboardScope,
} from "@multica/core/dashboard/queries";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@multica/ui/components/ui/dialog";
import { useT } from "../../i18n";

type RunScope = { scope: DashboardScope; agentId: string };

export function UnreportedRuns({
  scope,
  agentId,
  agentName,
  label,
}: RunScope & { agentName: string; label: string }) {
  const { t } = useT("usage");
  return (
    <Dialog>
      <TruncatedTooltip content={label}>
        <DialogTrigger
          className="block max-w-full cursor-pointer truncate text-left text-caption text-muted-foreground underline decoration-dotted underline-offset-2 hover:text-foreground"
        >
          {label}
        </DialogTrigger>
      </TruncatedTooltip>
      <DialogContent animateSize>
        <DialogHeader>
          <DialogTitle>{t(($) => $.unreported.title, { name: agentName })}</DialogTitle>
          <DialogDescription>{t(($) => $.unreported.explanation)}</DialogDescription>
        </DialogHeader>
        <RunList scope={scope} agentId={agentId} />
      </DialogContent>
    </Dialog>
  );
}

// The dialog portal mounts this query only when a reader opens a real agent row.
function RunList({ scope, agentId }: RunScope) {
  const { t, i18n } = useT("usage");
  const { t: common } = useT("common");
  const query = useInfiniteQuery(dashboardUnreportedRunsOptions(scope, agentId));
  if (query.isPending) return <p role="status">{common(($) => $.loading)}</p>;
  if (query.isError && !query.isFetchNextPageError) {
    return <p role="status">{t(($) => $.unreported.unavailable)}</p>;
  }
  const runs = query.data.pages.flatMap((page) => page.runs);
  if (!runs.length) return <p role="status">{t(($) => $.unreported.empty)}</p>;

  const date = new Intl.DateTimeFormat(i18n.resolvedLanguage ?? i18n.language, {
    timeZone: scope.tz,
    dateStyle: "medium",
    timeStyle: "short",
  });
  return (
    <div className="max-h-[50vh] overflow-y-auto">
      <ul className="divide-y">
        {runs.map((run) => (
          <li key={run.task_id} className="space-y-1 py-2">
            <div className="flex flex-wrap items-baseline justify-between gap-x-2">
              <span className="text-body font-medium">{t(($) => $.unreported.reasons[run.reason])}</span>
              <time className="text-caption text-muted-foreground" dateTime={run.completed_at}>
                {date.format(new Date(run.completed_at))}
              </time>
            </div>
            <code className="select-all break-all text-caption text-muted-foreground">{run.task_id}</code>
          </li>
        ))}
      </ul>
      {query.isFetchNextPageError && <p role="status">{t(($) => $.unreported.unavailable)}</p>}
      {query.hasNextPage && (
        <Button
          variant="ghost"
          size="sm"
          disabled={query.isFetchingNextPage}
          onClick={() => void query.fetchNextPage()}
        >
          {query.isFetchingNextPage ? common(($) => $.loading) : common(($) => $.expandable_description.expand)}
        </Button>
      )}
    </div>
  );
}
