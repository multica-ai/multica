"use client";

import { useState } from "react";
import { INBOX_SNOOZE_MORNING, inboxSnoozeLimit, inboxSnoozePickedTime } from "@multica/core/inbox/snooze";
import { Clock } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@multica/ui/components/ui/dialog";
import { LazyCalendar } from "@multica/ui/components/ui/lazy-calendar";
import { TimeInput } from "@multica/ui/components/ui/time-input";
import { useMobileBreakpoint } from "@multica/ui/hooks/use-mobile";
import { useLocale, useT } from "../../i18n";
import { useSnoozeNow } from "./use-snooze-choices";

export function InboxSnoozeDialog({
  open,
  onClose,
  onOpenChangeComplete,
  onSnooze,
}: {
  open: boolean;
  onClose: () => void;
  onOpenChangeComplete: (open: boolean) => void;
  onSnooze: (until: Date) => void;
}) {
  const { t } = useT("inbox");
  const { t: common } = useT("common");
  const locale = useLocale();
  const narrow = useMobileBreakpoint();
  const now = useSnoozeNow();
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const lastDay = inboxSnoozeLimit(now);
  const [day, setDay] = useState(() => new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1));
  const [time, setTime] = useState(INBOX_SNOOZE_MORNING);
  const until = inboxSnoozePickedTime(day, time, now);

  const month = new Intl.DateTimeFormat(locale, { month: "long", year: "numeric" });
  const weekday = new Intl.DateTimeFormat(locale, { weekday: "short" });
  const date = new Intl.DateTimeFormat(locale, { dateStyle: "full" });
  const selectedDate = day.toLocaleDateString(locale, { dateStyle: "medium" });

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
      onOpenChangeComplete={onOpenChangeComplete}
    >
      <DialogContent
        showCloseButton={false}
        className="max-w-[min(22rem,calc(100%-2rem))] sm:max-w-sm md:max-w-xl md:gap-5 md:p-6"
      >
        <DialogTitle className="flex items-center gap-2 leading-tight">
          <Clock className="size-4 shrink-0 text-muted-foreground" />
          {t(($) => $.snooze.picker_title)}
        </DialogTitle>
        {/* Reserve all six weeks while the calendar chunk loads so the footer stays put. */}
        <div className="min-h-68 min-[360px]:min-h-75">
          <LazyCalendar
            mode="single"
            required
            autoFocus
            selected={day}
            onSelect={setDay}
            numberOfMonths={narrow ? 1 : 2}
            defaultMonth={narrow ? day : today}
            weekStartsOn={1}
            showOutsideDays={false}
            fixedWeeks
            startMonth={today}
            endMonth={lastDay}
            disabled={[{ before: today }, { after: lastDay }]}
            formatters={{
              formatCaption: (value) => month.format(value),
              formatWeekdayName: (value) => weekday.format(value),
            }}
            labels={{
              labelGrid: (value) => month.format(value),
              labelWeekday: (value) => weekday.format(value),
              labelDayButton: (value) => date.format(value),
              labelNext: () => t(($) => $.snooze.next_month_button),
              labelPrevious: () => t(($) => $.snooze.previous_month_button),
            }}
            className="bg-transparent p-0 min-[360px]:[--cell-size:--spacing(8)]"
            classNames={{
              months: "relative flex gap-6",
              nav: "absolute right-0 top-0 flex items-center gap-1",
              month_caption: "flex h-(--cell-size) items-center px-1",
              // With Monday first, the last two columns are always the weekend.
              month_grid: "relative isolate w-full border-collapse before:absolute before:inset-y-0 before:right-0 before:-z-10 before:w-2/7 before:rounded-md before:bg-muted/60",
              weekdays: "flex w-full border-b py-2",
              week: "mt-1 flex w-full",
              disabled: "text-muted-foreground",
            }}
          />
        </div>
        {!until && (
          <p role="alert" className="text-caption text-destructive">
            {t(($) => $.snooze.custom_invalid)}
          </p>
        )}
        <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
          <div
            role="group"
            aria-label={t(($) => $.snooze.picker_time)}
            className="flex items-center justify-between gap-2"
          >
            <span className="text-label text-muted-foreground">{selectedDate}</span>
            <TimeInput
              value={time}
              onChange={setTime}
              hourLabel={t(($) => $.snooze.picker_hour)}
              minuteLabel={t(($) => $.snooze.picker_minute)}
            />
          </div>
          <div className="flex justify-end gap-2">
            <Button className="max-md:flex-1" variant="outline" onClick={onClose}>
              {common(($) => $.cancel)}
            </Button>
            <Button
              className="max-md:flex-1"
              disabled={!until}
              onClick={() => {
                const picked = inboxSnoozePickedTime(day, time, new Date());
                if (!picked) return;
                onClose();
                onSnooze(picked);
              }}
            >
              {t(($) => $.snooze.apply)}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
