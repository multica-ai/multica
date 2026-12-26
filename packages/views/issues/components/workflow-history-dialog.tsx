"use client";

import { useEffect, useMemo, useState } from "react";
import { useCustomPricingStore } from "@multica/core/runtimes/custom-pricing-store";
import type { TimelineEntry } from "@multica/core/types";
import { ChevronRight, History, Paperclip } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@multica/ui/components/ui/collapsible";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from "@multica/ui/components/ui/dialog";
import { useLocale, useT } from "../../i18n";
import { formatDuration } from "../../dashboard/utils";
import { formatTokens, hasTokenFigure, summarizeTaskUsage } from "../../runtimes/utils";
import { workflowHistory, type HistoryInput, type Visit } from "../utils/workflow-history";
import { formatActivity, statusLabel } from "./activity-text";
import { StatusIcon } from "./status-icon";
import { plainTriggerSummary, useFormatSpend, useStatusLabel } from "./task-run-labels";

type Props = HistoryInput & {
  actorName: (type: string, id: string) => string;
  onRun: (id: string) => void;
  onComment: (id: string) => void;
};
type Event = Visit["events"][number];
const PAGE_SIZE = 20;
const link = "max-w-full text-left wrap-anywhere hover:underline focus-visible:ring-2 focus-visible:ring-ring";

export function WorkflowHistoryDialog(props: Props) {
  const { t } = useT("issues");
  const title = t(($) => $.workflow_history.title);
  const { issue, actorName } = props;
  return (
    <Dialog>
      <DialogTrigger render={<Button variant="ghost" size="sm" className="h-7 gap-1.5 px-2 text-caption text-muted-foreground" />}>
        <History aria-hidden className="size-3.5" />
        {title}
      </DialogTrigger>
      <DialogContent className="flex max-h-[min(90dvh,52rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-3xl">
        <div className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-1 border-b px-5 py-4 pr-12">
          <DialogTitle>{title}</DialogTitle>
          <span className="ml-auto flex min-w-0 items-center gap-1.5 text-caption text-muted-foreground">
            <StatusIcon status={issue.status} className="size-3.5 shrink-0" />
            <span className="truncate">
              {statusLabel(issue.status, t)} · {issue.assignee_type && issue.assignee_id
                ? actorName(issue.assignee_type, issue.assignee_id) : t(($) => $.table.unassigned)}
            </span>
          </span>
        </div>
        <HistoryBody {...props} />
      </DialogContent>
    </Dialog>
  );
}

function HistoryBody({ issue, timeline, inventory, tasks, ...actions }: Props) {
  const { t } = useT("issues");
  const locale = useLocale();
  const [limit, setLimit] = useState(PAGE_SIZE);
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 30_000);
    return () => clearInterval(timer);
  }, []);
  const history = useMemo(() => workflowHistory({ issue, timeline, inventory, tasks }, now),
    [issue, timeline, inventory, tasks, now]);
  const unknown = t(($) => $.workflow_history.unknown);
  const duration = (ms: number | null) => ms == null ? unknown : ms === 0 ? "0s" : formatDuration(ms / 1000, "<1s");
  const date = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" });
  const clock = new Intl.DateTimeFormat(locale, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
  const metrics = [
    [t(($) => $.workflow_history.elapsed), duration(history.elapsedMs)],
    [t(($) => $.workflow_history.execution), duration(history.executionMs)],
    [t(($) => $.workflow_history.wait), duration(history.reviewMs)],
    [t(($) => $.status.blocked), duration(history.blockedMs)],
    [t(($) => $.workflow_history.retries), history.retries ?? unknown],
    [t(($) => $.workflow_history.rework), history.rework ?? unknown],
  ] as const;
  const actor = (entry: TimelineEntry) => entry.actor_name || actions.actorName(entry.actor_type, entry.actor_id);
  return (
    <div className="min-h-0 overflow-y-auto px-5 pb-4 text-caption">
      <dl className="grid grid-cols-2 gap-3 py-4 wrap-anywhere min-[420px]:grid-cols-3 sm:grid-cols-6">
        {metrics.map(([label, value]) => (
          <div key={label}>
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="mt-1 text-title-sm font-semibold tabular-nums">{value}</dd>
          </div>
        ))}
      </dl>
      <DialogDescription className="pb-3 text-caption">{t(($) => $.workflow_history.note)}</DialogDescription>
      {history.partial && <p role="status" className="pb-3">{t(($) => $.workflow_history.partial)}</p>}
      <ol className="divide-y border-t">
        {history.visits.slice(0, limit).map((visit) => {
          const { owner, status, exit } = visit;
          const outcome = visit.outcome === "returned" ? t(($) => $.workflow_history.returned)
            : visit.outcome === "done" ? t(($) => $.status.done) : unknown;
          const cleared = status === "blocked" && exit && visit.duration != null && exit.details?.to !== "blocked";
          const target = exit?.details?.to;
          return (
            <li key={visit.id} className="space-y-2 py-3 wrap-anywhere">
              <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                {status && <StatusIcon status={status} />}
                <h3 className="text-body font-medium">{status ? statusLabel(status, t) : unknown}</h3>
                {!exit && visit === history.visits.at(-1) && <span className="text-brand">{t(($) => $.workflow_history.current)}</span>}
                <span className="text-muted-foreground">{visit.start == null ? unknown : date.format(visit.start)}</span>
                <span className="ml-auto font-medium tabular-nums">{duration(visit.duration)}</span>
              </div>
              <div className="flex flex-wrap gap-x-4 gap-y-1 pl-6 text-muted-foreground">
                <span>{t(($) => $.detail.prop_assignee)} <span className="text-foreground">
                  {owner ? actions.actorName(owner.type, owner.id) : owner === null ? t(($) => $.table.unassigned) : unknown}
                </span></span>
                <span>{t(($) => $.workflow_history.outcome)} <span className="text-foreground">{outcome}</span></span>
                {visit.workflow && <span>{visit.workflow}</span>}
                {status === "in_review" && (
                  <span>{t(($) => $.workflow_history.review_file)} <span className="text-foreground">
                    {[...visit.reviewFiles].join(", ") || unknown}
                  </span></span>
                )}
              </div>
              {visit.brief && (
                <Collapsible className="pl-6">
                  <CollapsibleTrigger className="group inline-flex items-center gap-1 text-brand focus-visible:ring-2 focus-visible:ring-ring">
                    <ChevronRight aria-hidden className="size-3.5 transition-transform duration-200 ease-ui-out group-aria-expanded:rotate-90 motion-reduce:transition-none" />
                    {t(($) => $.workflows.timeline.show_brief)}
                  </CollapsibleTrigger>
                  <CollapsibleContent><p className="py-2 whitespace-pre-wrap">{visit.brief}</p></CollapsibleContent>
                </Collapsible>
              )}
              <Evidence clock={clock} events={visit.events} actor={actor} versions={history.versions} {...actions} />
              {exit && (
                <p className="pl-6 text-muted-foreground">
                  {cleared && typeof target === "string"
                    ? <><span className="font-medium text-foreground">{t(($) => $.workflow_history.cleared, { name: actor(exit) })}</span>{" → "}{statusLabel(target, t)}</>
                    : <>{actor(exit)} {formatActivity(exit, t, locale, actions.actorName)}</>}
                </p>
              )}
            </li>
          );
        })}
      </ol>
      {history.visits.length > limit && (
        <Button variant="outline" size="sm" onClick={() => setLimit(limit + PAGE_SIZE)}>{t(($) => $.table.load_more)}</Button>
      )}
    </div>
  );
}

function Evidence({ clock, events, actor, versions, actorName, onComment, onRun }: Pick<Props, "actorName" | "onComment" | "onRun"> & {
  clock: Intl.DateTimeFormat;
  events: Event[];
  versions: Map<string, string>;
  actor: (entry: TimelineEntry) => string;
}) {
  const { t } = useT("issues");
  const locale = useLocale();
  const [limit, setLimit] = useState(PAGE_SIZE);
  if (!events.length) return null;

  return (
    <ul className="ml-2 space-y-1.5 border-l py-1 pl-4">
      {events.slice(0, limit).map((event) => {
        const run = event.kind === "run";
        const stamp = run ? event.task.started_at ?? event.task.created_at : event.entry.created_at;
        return (
          <li key={run ? event.task.id : event.entry.id} className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <time dateTime={stamp} className="w-28 text-muted-foreground tabular-nums">{clock.format(Date.parse(stamp))}</time>
            <div className="min-w-0 flex-1 basis-60">
              {run ? <Run event={event} name={actorName("agent", event.task.agent_id)} onRun={onRun} />
                : event.entry.type === "activity"
                  ? <>{actor(event.entry)} {formatActivity(event.entry, t, locale, actorName)}</>
                  : (
                    <>
                      {event.replyTo && (
                        <DialogClose className={link + " text-brand"} onClick={() => onComment(event.replyTo!.id)}>
                          {t(($) => $.workflow_history.reply, {
                            file: event.replyTo.attachments?.map((a) => versions.get(a.id)).join(", ") || actor(event.replyTo),
                          })}
                        </DialogClose>
                      )}
                      <DialogClose className={link + " block"} onClick={() => onComment(event.entry.id)}>
                        <span className="mr-1 font-medium">{actor(event.entry)}</span>
                        {event.source && <span className="text-muted-foreground"> #{event.source.slice(-6)}</span>}
                        {" "}{plainTriggerSummary((event.entry.content ?? "").slice(0, 180), t(($) => $.execution_log.trigger_image))}
                        {event.files.map((file) => (
                          <span key={file} className="ml-2 inline-flex max-w-full items-center gap-1 text-brand">
                            <Paperclip aria-hidden className="size-3 shrink-0" />{file}
                          </span>
                        ))}
                      </DialogClose>
                    </>
                  )}
            </div>
          </li>
        );
      })}
      {events.length > limit && (
        <li><Button size="sm" variant="ghost" onClick={() => setLimit(limit + PAGE_SIZE)}>{t(($) => $.table.load_more)}</Button></li>
      )}
    </ul>
  );
}

function Run({ event, name, onRun }: { event: Extract<Event, { kind: "run" }>; name: string; onRun: Props["onRun"] }) {
  const { t } = useT("issues");
  const { task, retryOf, duration } = event;
  const status = useStatusLabel(task.status);
  const formatSpend = useFormatSpend();
  useCustomPricingStore((s) => s.pricings);
  const usage = summarizeTaskUsage(task.usage);
  const cancelledBeforeDispatch = task.status === "cancelled" && !task.started_at && !task.dispatched_at;
  return (
    <DialogClose disabled={cancelledBeforeDispatch} className={link + " flex flex-wrap gap-x-2 disabled:no-underline"} onClick={() => onRun(task.id)}>
      <span className="font-medium">{t(($) => $.inline_run.label, { name })} #{task.id.slice(-6)}</span>
      {retryOf && <span>{t(($) => $.workflow_history.retry, { id: "#" + retryOf.slice(-6) })}</span>}
      <span className={task.status === "failed" ? "text-destructive" : undefined}>{status}</span>
      <span className="text-muted-foreground tabular-nums">
        {duration == null ? t(($) => $.workflow_history.unknown) : formatDuration(duration / 1000, "<1s")}
        {usage && hasTokenFigure(usage) && " · " + t(($) => $.runs_timeline.tokens_count, { tokens: formatTokens(usage.tokens) })}
        {usage && " · " + formatSpend(usage)}
      </span>
    </DialogClose>
  );
}
