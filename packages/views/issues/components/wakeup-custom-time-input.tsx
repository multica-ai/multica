"use client";

import { useState } from "react";
import { parseNaturalDateTime, type NaturalDateTimeCandidate } from "@multica/core/time/natural";
import { CalendarDays, Clock } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { LazyCalendar } from "@multica/ui/components/ui/lazy-calendar";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { TimeInput } from "@multica/ui/components/ui/time-input";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT } from "../../i18n";

function pad(n: number): string {
  return String(n).padStart(2, "0");
}

function toLocalDateTimeValue(date: Date): string {
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

function toHHMM(date: Date): string {
  return `${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

function startOfDay(date: Date): Date {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate());
}

function combineDayAndTime(day: Date, hhmm: string): Date | null {
  if (!/^\d{2}:\d{2}$/.test(hhmm)) return null;
  const [hours, minutes] = hhmm.split(":").map(Number);
  if (hours === undefined || minutes === undefined) return null;
  const result = new Date(day.getFullYear(), day.getMonth(), day.getDate(), hours, minutes, 0, 0);
  if (result.getHours() !== hours || result.getMinutes() !== minutes) return null;
  return result;
}

/**
 * Natural-language + calendar/time picker replacement for native
 * `<input type="datetime-local">` in Issue Wakeup creation. Emits a local
 * `YYYY-MM-DDTHH:mm` string (or `""` when empty/invalid) to stay compatible
 * with `WakeupDraft.atCustom`.
 */
export function WakeupCustomTimeInput({
  value,
  onChange,
  ariaLabel,
  className,
}: {
  value: string;
  onChange: (next: string) => void;
  ariaLabel: string;
  className?: string;
}) {
  const { t } = useT("issues");
  const { t: inbox } = useT("inbox");
  const { t: common } = useT("common");
  const locale = useLocale();

  const [query, setQuery] = useState("");
  const [candidates, setCandidates] = useState<NaturalDateTimeCandidate[]>([]);
  const [selectedIndex, setSelectedIndex] = useState(0);
  const [parseError, setParseError] = useState<"past" | "too_far" | "unrecognized" | null>(null);
  const [calendarOpen, setCalendarOpen] = useState(false);

  const parsedValue = value ? new Date(value) : null;
  const hasValidValue = parsedValue !== null && Number.isFinite(parsedValue.getTime());

  const [pickedDay, setPickedDay] = useState<Date>(() => {
    const base = hasValidValue ? parsedValue : new Date(Date.now() + 3_600_000);
    return startOfDay(base);
  });
  const [pickedTime, setPickedTime] = useState<string>(() => {
    const base = hasValidValue ? parsedValue : new Date(Date.now() + 3_600_000);
    return toHHMM(base);
  });

  const formatDateTime = (date: Date) =>
    new Intl.DateTimeFormat(locale, {
      weekday: "short",
      month: "short",
      day: "numeric",
      ...(date.getFullYear() === new Date().getFullYear() ? {} : { year: "numeric" as const }),
      hour: "numeric",
      minute: "2-digit",
    }).format(date);

  const handleTextChange = (nextText: string) => {
    setQuery(nextText);
    const trimmed = nextText.trim();
    if (!trimmed) {
      setCandidates([]);
      setSelectedIndex(0);
      setParseError(null);
      onChange("");
      return;
    }
    const result = parseNaturalDateTime(trimmed, new Date(), { locale });
    if (result.candidates.length > 0) {
      setCandidates(result.candidates);
      setSelectedIndex(0);
      setParseError(null);
      const first = result.candidates[0]!.date;
      setPickedDay(startOfDay(first));
      setPickedTime(toHHMM(first));
      onChange(toLocalDateTimeValue(first));
    } else {
      setCandidates([]);
      setSelectedIndex(0);
      setParseError(result.error ?? "unrecognized");
      onChange("");
    }
  };

  const selectCandidate = (index: number) => {
    const candidate = candidates[index];
    if (!candidate) return;
    setSelectedIndex(index);
    setPickedDay(startOfDay(candidate.date));
    setPickedTime(toHHMM(candidate.date));
    onChange(toLocalDateTimeValue(candidate.date));
  };

  const openCalendar = (open: boolean) => {
    if (open) {
      const base = hasValidValue && parsedValue.getTime() > Date.now()
        ? parsedValue
        : new Date(Date.now() + 3_600_000);
      setPickedDay(startOfDay(base));
      setPickedTime(toHHMM(base));
    }
    setCalendarOpen(open);
  };

  const pickedInstant = combineDayAndTime(pickedDay, pickedTime);
  const pickedValid = pickedInstant !== null && pickedInstant.getTime() > Date.now();
  const today = startOfDay(new Date());

  const applyCalendar = () => {
    if (!pickedInstant || pickedInstant.getTime() <= Date.now()) return;
    setCandidates([]);
    setSelectedIndex(0);
    setParseError(null);
    setQuery(formatDateTime(pickedInstant));
    onChange(toLocalDateTimeValue(pickedInstant));
    setCalendarOpen(false);
  };

  const errorText =
    parseError === "past"
      ? inbox(($) => $.snooze.input_past)
      : parseError === "too_far"
        ? inbox(($) => $.snooze.input_too_far)
        : parseError
          ? inbox(($) => $.snooze.input_invalid)
          : null;

  return (
    <div className={cn("flex flex-col gap-1.5", className)}>
      <div className="flex items-center gap-1.5">
        <Input
          type="text"
          autoComplete="off"
          aria-label={ariaLabel}
          aria-invalid={parseError !== null}
          placeholder={t(($) => $.wakeups.custom_time_placeholder)}
          value={query}
          onChange={(event) => handleTextChange(event.target.value)}
          className="h-8 flex-1"
        />
        <Popover open={calendarOpen} onOpenChange={openCalendar}>
          <PopoverTrigger
            render={
              <Button
                type="button"
                variant="outline"
                size="icon-sm"
                aria-label={t(($) => $.wakeups.pick_date_time)}
                className="size-8 shrink-0"
              />
            }
          >
            <CalendarDays className="size-3.5" aria-hidden="true" />
          </PopoverTrigger>
          <PopoverContent align="end" className="w-auto gap-0 p-0">
            <LazyCalendar
              mode="single"
              required
              selected={pickedDay}
              defaultMonth={pickedDay}
              onSelect={(day: Date | undefined) => {
                if (day) setPickedDay(day);
              }}
              startMonth={today}
              disabled={[{ before: today }]}
              className="bg-transparent"
            />
            <div className="flex items-center justify-between gap-2 border-t border-surface-border px-2.5 py-2">
              <TimeInput
                value={pickedTime}
                onChange={setPickedTime}
                hourLabel={inbox(($) => $.snooze.picker_hour)}
                minuteLabel={inbox(($) => $.snooze.picker_minute)}
              />
              <Button type="button" size="xs" disabled={!pickedValid} onClick={applyCalendar}>
                {common(($) => $.confirm)}
              </Button>
            </div>
          </PopoverContent>
        </Popover>
      </div>

      {candidates.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5" aria-live="polite">
          {candidates.map((candidate, index) => {
            const active = index === selectedIndex;
            const note =
              candidate.disambiguation === "tomorrow_monday"
                ? inbox(($) => $.snooze.disambiguate_tomorrow_monday)
                : candidate.disambiguation === "following_monday"
                  ? inbox(($) => $.snooze.disambiguate_following_monday)
                  : undefined;
            const label = formatDateTime(candidate.date);
            if (candidates.length === 1) {
              return (
                <span
                  key={label}
                  className="inline-flex items-center gap-1.5 text-caption text-muted-foreground tabular-nums"
                >
                  <Clock className="size-3 shrink-0 text-brand" aria-hidden="true" />
                  <span>{label}</span>
                </span>
              );
            }
            return (
              <Button
                key={label}
                type="button"
                size="xs"
                variant={active ? "brand" : "outline"}
                aria-pressed={active}
                onClick={() => selectCandidate(index)}
              >
                <span>{label}</span>
                {note && <span className="opacity-75">· {note}</span>}
              </Button>
            );
          })}
        </div>
      )}

      {errorText && (
        <p role="status" className="text-caption text-muted-foreground">
          {errorText}
        </p>
      )}
    </div>
  );
}
