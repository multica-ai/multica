"use client";

import { useState } from "react";
import { toast } from "sonner";
import { CalendarClock, ChevronRight, Clock, ListChecks, RefreshCw } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Progress } from "@multica/ui/components/ui/progress";
import { cn } from "@multica/ui/lib/utils";
import { useFireChatWakeup } from "@multica/core/chat/mutations";
import type { ChatWakeup } from "@multica/core/types";
import { useCancelChatFollowup } from "../../autopilots/components/use-cancel-followup";
import { formatDeadlineClock, RetryButton, WakeupIssueList, wakeupReportState } from "../../chat/components/chat-wakeups";
import { wakeupIntervalLabel, WakeupTimingEditor } from "../../chat/components/chat-wakeup-timing-editor";
import { useLocale, useT } from "../../i18n";
import { PanelPage } from "./project-panel-page";

/** Names the full list in the project card, so focus returns to its row. */
export const ALL_PAGE = "all";
const ROWS_SHOWN = 4;

function ConditionMeter({ progress }: Pick<ChatWakeup, "progress">) {
  const { t } = useT("chat");
  if (!progress?.total) return null;
  const { ready, total } = progress;
  const label = t(($) => $.wakeup.ready, { ready, total });
  return (
    <span className="inline-flex shrink-0 items-center gap-2 text-caption font-normal text-muted-foreground tabular-nums">
      <Progress
        value={(100 * ready) / total}
        aria-label={label}
        className="w-10 [&_[data-slot=progress-indicator]]:bg-brand [&_[data-slot=progress-track]]:bg-surface-border"
      />
      {ready}/{total}
    </span>
  );
}

function useTiming(wakeup: ChatWakeup) {
  const { t } = useT("projects");
  const { t: chat } = useT("chat");
  const locale = useLocale();
  const reminder = wakeup.kind === "at";
  const next = formatDeadlineClock(reminder ? wakeup.fire_at : wakeup.next_eval_at, locale);
  const deadline = formatDeadlineClock(wakeup.expires_at, locale);
  const interval = wakeup.interval_seconds
    ? t(($) => $.wakeup.every, { interval: wakeupIntervalLabel(locale, wakeup.interval_seconds) })
    : "";
  return { reminder, next, deadline, interval, due: chat(($) => $.wakeup.due, { time: deadline }) };
}

/** Only the main channel names who asked, and only they may change a follow-up there. */
function useRequester(wakeup: ChatWakeup, me: string | undefined) {
  const { t } = useT("projects");
  if (!wakeup.requester_id) return { mine: true, label: "" };
  const mine = wakeup.requester_id === me;
  const name = wakeup.requester_name;
  return { mine, label: mine ? t(($) => $.wakeup.by_you) : name ? t(($) => $.wakeup.by, { name }) : "" };
}

function FollowupRow({ wakeup, me, onSelect }: { wakeup: ChatWakeup; me?: string; onSelect: () => void }) {
  const { t } = useT("projects");
  const { t: chat } = useT("chat");
  const locale = useLocale();
  const { reminder, next, interval, due } = useTiming(wakeup);
  const requester = useRequester(wakeup, me);
  const condition = wakeup.kind === "condition";
  const Icon = condition ? ListChecks : Clock;
  const report = wakeupReportState(wakeup);
  const waiting = wakeup.progress?.items.filter((item) => !item.satisfied);
  const hint = requester.label || (waiting?.length
    ? chat(($) => $.wakeup.waiting, {
        name: new Intl.ListFormat(locale).format(waiting.map((item) => item.title || item.identifier)),
      })
    : interval);
  const state = report ? chat(($) => $.wakeup.report[report]) : reminder ? chat(($) => $.wakeup.kind.at) : due;
  const body = (
    <>
      <Icon aria-hidden className="mt-0.5 size-4 shrink-0 self-start text-muted-foreground" />
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="flex min-w-0 items-center justify-between gap-1.5 leading-5">
          <span className="truncate text-label text-foreground" title={wakeup.title}>{wakeup.title}</span>
          {report ? null : condition ? (
            <ConditionMeter progress={wakeup.progress} />
          ) : (
            <span className="shrink-0 text-caption text-muted-foreground tabular-nums">
              {reminder ? next : t(($) => $.wakeup.check_at, { time: next })}
            </span>
          )}
        </span>
        <span className="flex min-w-0 gap-1 text-caption text-muted-foreground tabular-nums">
          {(!report || requester.label) && hint && (
            <><span className="truncate">{hint}</span><span aria-hidden>·</span></>
          )}
          <span className={cn("shrink-0", report === "failed" && "text-destructive")}>{state}</span>
        </span>
      </span>
    </>
  );
  // A follow-up that came back has nothing left to change, only a failed report to retry.
  if (report) {
    return (
      <div className="flex items-center gap-2 border border-transparent px-2 py-1.5">
        {body}
        {report === "failed" && requester.mine && (
          <RetryButton
            wakeup={wakeup}
            sessionId={wakeup.chat_session_id}
            className="-mr-2 font-normal text-muted-foreground"
          />
        )}
      </div>
    );
  }
  return (
    <Button
      data-panel-page={wakeup.id}
      variant="ghost"
      size="sm"
      onClick={onSelect}
      className="h-auto w-full justify-start gap-2 px-2 py-1.5 text-left text-label font-normal"
    >
      {body}
      <ChevronRight aria-hidden className="size-3.5 shrink-0 text-faint-foreground" />
    </Button>
  );
}

interface FollowupListProps {
  wakeups: ChatWakeup[];
  me?: string;
  onSelect: (id: string) => void;
}

/** The first screen shows at most four rows, so it never scrolls. */
export function FollowupSection({ wakeups, me, onSelect }: FollowupListProps) {
  const { t } = useT("projects");
  const { t: autopilots } = useT("autopilots");
  if (!wakeups.length) return null;
  const shown = wakeups.length > ROWS_SHOWN ? wakeups.slice(0, ROWS_SHOWN - 1) : wakeups;
  return (
    <section className="border-t border-surface-border p-1.5">
      <h3 className="flex h-7 items-center gap-1 px-2 text-caption text-muted-foreground">
        {autopilots(($) => $.automation.tabs.followups)}
        <span className="tabular-nums">{wakeups.length}</span>
      </h3>
      {shown.map((w) => <FollowupRow key={w.id} wakeup={w} me={me} onSelect={() => onSelect(w.id)} />)}
      {shown.length < wakeups.length && (
        <Button
          data-panel-page={ALL_PAGE}
          variant="ghost"
          size="sm"
          onClick={() => onSelect(ALL_PAGE)}
          className="h-8 w-full justify-start px-2 pl-8 text-caption font-normal text-muted-foreground tabular-nums"
        >
          {t(($) => $.wakeup.more, { number: wakeups.length - shown.length })}
          <ChevronRight aria-hidden className="ml-auto size-3.5 text-faint-foreground" />
        </Button>
      )}
    </section>
  );
}

export function FollowupListPage({ wakeups, me, onSelect, onBack }: FollowupListProps & { onBack: () => void }) {
  const { t: autopilots } = useT("autopilots");
  return (
    <PanelPage title={autopilots(($) => $.automation.tabs.followups)} aside={wakeups.length} onBack={onBack}>
      <div className="max-h-[22rem] overflow-y-auto p-1.5">
        {wakeups.map((w) => <FollowupRow key={w.id} wakeup={w} me={me} onSelect={() => onSelect(w.id)} />)}
      </div>
    </PanelPage>
  );
}

function Schedule({ wakeup }: { wakeup: ChatWakeup }) {
  const { t } = useT("projects");
  const { t: chat } = useT("chat");
  const { reminder, next, interval, deadline } = useTiming(wakeup);
  const rows = [
    {
      icon: Clock,
      label: reminder ? chat(($) => $.wakeup.timing_reminder) : t(($) => $.wakeup.next_check),
      value: wakeup.kind === "condition" ? null : next,
    },
    { icon: RefreshCw, label: t(($) => $.wakeup.interval), value: interval },
    { icon: CalendarClock, label: t(($) => $.wakeup.deadline), value: reminder ? null : deadline },
  ];
  return (
    <dl className="mt-2">
      {rows.map(({ icon: Icon, label, value }) => value && (
        <div key={label} className="flex min-h-7 items-center gap-2 text-caption text-muted-foreground">
          <dt className="flex items-center gap-2"><Icon aria-hidden className="size-3.5" />{label}</dt>
          <dd className="ml-auto text-right text-foreground tabular-nums">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

export function FollowupDetail({ wakeup, me, onBack }: {
  wakeup: ChatWakeup;
  me?: string;
  onBack: () => void;
}) {
  const { t } = useT("projects");
  const { t: chat } = useT("chat");
  const cancel = useCancelChatFollowup();
  const fire = useFireChatWakeup();
  const pending = cancel.isPending || fire.isPending;
  const [editing, setEditing] = useState(false);
  const condition = wakeup.kind === "condition";
  const { due } = useTiming(wakeup);
  const requester = useRequester(wakeup, me);
  const sessionId = wakeup.chat_session_id;
  const items = wakeup.progress?.items;
  return (
    <PanelPage
      title={condition ? t(($) => $.wakeup.conditional) : t(($) => $.wakeup.timed)}
      aside={requester.label}
      onBack={onBack}
    >
      <section className="p-3.5">
        <div className="flex items-center justify-between gap-2">
          <h3 className="min-w-0 text-label font-medium text-foreground [overflow-wrap:anywhere]">{wakeup.title}</h3>
          <ConditionMeter progress={wakeup.progress} />
        </div>
        {wakeup.instruction && (
          <p className="mt-1 text-caption leading-relaxed text-muted-foreground [overflow-wrap:anywhere]">
            {wakeup.instruction}
          </p>
        )}
        {wakeup.last_check_note && (
          <p className="mt-1 text-caption text-muted-foreground [overflow-wrap:anywhere]">
            {chat(($) => $.wakeup.last_check, { note: wakeup.last_check_note })}
          </p>
        )}
        {items && items.length > 0 && (
          <WakeupIssueList items={[...items].sort((a, b) => Number(a.satisfied) - Number(b.satisfied))} />
        )}
        {(!condition || !requester.mine) && <Schedule wakeup={wakeup} />}
        {!requester.mine ? null : editing ? (
          <WakeupTimingEditor wakeup={wakeup} sessionId={sessionId} onClose={() => setEditing(false)} />
        ) : (
          <div className="mt-2 flex flex-wrap items-center justify-end gap-1 border-t border-surface-border pt-3">
            {condition && (
              <Button
                variant="ghost"
                size="xs"
                className="-ml-1.5 mr-auto gap-1.5 font-normal text-muted-foreground tabular-nums"
                aria-label={`${t(($) => $.wakeup.adjust)} · ${due}`}
                title={t(($) => $.wakeup.adjust)}
                disabled={pending}
                onClick={() => setEditing(true)}
              >
                <Clock aria-hidden className="size-3.5" />{due}
              </Button>
            )}
            <Button
              variant="ghost"
              size="sm"
              className={cn("text-caption font-normal text-muted-foreground", !condition && "-ml-2 mr-auto")}
              disabled={pending}
              onClick={() => void cancel.cancel(wakeup)}
            >
              {t(($) => $.wakeup.cancel)}
            </Button>
            <Button
              variant="outline"
              size="sm"
              className="text-caption font-medium"
              disabled={pending}
              onClick={() => {
                if (!condition) setEditing(true);
                else void fire.mutateAsync({ sessionId, wakeupId: wakeup.id }).catch(() => toast.error(chat(($) => $.wakeup.wake_failed)));
              }}
            >
              {condition ? chat(($) => $.wakeup.wake) : t(($) => $.wakeup.adjust)}
            </Button>
          </div>
        )}
      </section>
    </PanelPage>
  );
}
