"use client";

import { useEffect, useRef, useState } from "react";
import {
  toDateOnly,
  dateOnlyToLocalDate,
  formatDateOnly,
  isPastDateOnly,
} from "@multica/core/issues/date";
import { isNaturalTimePrefix, parseNaturalDateOnly } from "@multica/core/time/natural";
import { isImeComposing } from "@multica/core/utils";
import { CalendarClock, Check, X } from "@multica/ui/icons";
import { LazyCalendar } from "@multica/ui/components/ui/lazy-calendar";
import {
  Popover,
  PopoverTrigger,
  PopoverContent,
} from "@multica/ui/components/ui/popover";
import { DeferredTooltip } from "@multica/ui/components/common/deferred-tooltip";
import { DeferredPopup } from "./deferred-popup";
import { useLocale, useT } from "../i18n";

/**
 * Default class of the date pill trigger — shared with the deferred lookalike
 * trigger so the swap on first interaction is pixel-identical.
 */
const DATE_TRIGGER_CLASS =
  "flex items-center gap-1.5 cursor-pointer rounded-xs px-1 -mx-1 hover:bg-accent/30 transition-colors";

interface DateOnlyPickerProps {
  /** Selected calendar day ("YYYY-MM-DD") or null. */
  value: string | null;
  /** Emits the new calendar day, or null when cleared. */
  onChange: (value: string | null) => void;
  /** Trigger icon — the entity picks CalendarClock (start) vs CalendarDays (due). */
  icon: React.ReactNode;
  /** Placeholder label shown when no date is set. */
  placeholder: string;
  /** Label of the empty-value row at the top of the popover ("No due date"). */
  emptyLabel: string;
  /** Paint the value with `text-destructive` when it is in the past (due dates). */
  highlightOverdue?: boolean;
  /** Fully custom trigger contents (replaces the icon + date/placeholder). */
  trigger?: React.ReactNode;
  /** Custom trigger element (e.g. a pill button). */
  triggerRender?: React.ReactElement<Record<string, unknown>>;
  /** Hover tooltip naming the field; hidden while the popover is open. */
  tooltip?: React.ReactNode;
  /** Controlled open state — lets a ⋯ overflow menu reveal + open the pill. */
  open?: boolean;
  onOpenChange?: (v: boolean) => void;
  align?: "start" | "center" | "end";
  /** Open the popover on first mount (progressive-disclosure sidebars). */
  defaultOpen?: boolean;
}

/**
 * Entity-agnostic calendar-day picker: the shared behaviour behind every
 * start/due-date pill (issues, projects, …). It owns the Popover + natural
 * language quick input + Calendar + clear wiring and the calendar-day transport
 * ("YYYY-MM-DD", no timezone shift, via @multica/core/issues/date); each entity
 * wraps it to supply only the field name (through `onChange`), the icon, and
 * the localized copy. Keeping this in one place stops the per-entity pills from
 * drifting in behaviour or display formatting.
 *
 * Uncontrolled usages render a deferred lookalike trigger and mount the
 * Popover + Calendar machinery on first interaction — the default trigger is
 * computable from props alone, so every uncontrolled pill defers. See
 * `DeferredPopup` for why.
 */
export function DateOnlyPicker(props: DateOnlyPickerProps) {
  // A one-shot defaultOpen must not replace the mounted calendar with a cold trigger.
  const [initialDefaultOpen] = useState(props.defaultOpen ?? false);
  const canDefer =
    props.open === undefined &&
    props.onOpenChange === undefined &&
    !props.defaultOpen && !initialDefaultOpen;
  if (!canDefer) {
    return <DateOnlyPickerImpl {...props} />;
  }
  return (
    <DeferredPopup
      trigger={props.trigger ?? <DateTriggerContent {...props} />}
      triggerRender={props.triggerRender}
      triggerClassName={DATE_TRIGGER_CLASS}
      tooltip={props.tooltip}
    >
      {(open, onOpenChange) => (
        <DateOnlyPickerImpl {...props} open={open} onOpenChange={onOpenChange} />
      )}
    </DeferredPopup>
  );
}

/**
 * Shared popover body for every calendar-day picker (issue/project start & due
 * dates and custom date properties): natural-language quick input above the
 * clear row and calendar grid.
 */
export function DateOnlyPopoverBody({
  value,
  emptyLabel,
  onSelect,
  onClear,
}: {
  value: string | null | undefined;
  emptyLabel: string;
  onSelect: (dateOnly: string) => void;
  onClear: () => void;
}) {
  const { t: common } = useT("common");
  const { t: inbox } = useT("inbox");
  const locale = useLocale();
  const date = dateOnlyToLocalDate(value);
  const [query, setQuery] = useState("");
  const [navState, setNavState] = useState<{ query: string; index: number }>({
    query: "",
    index: 0,
  });
  const lastPointerRef = useRef<{ x: number; y: number } | null>(null);
  const [month, setMonth] = useState<Date | undefined>(() => date);

  const trimmed = query.trim();
  const now = new Date();
  const parsed = trimmed ? parseNaturalDateOnly(trimmed, now, { locale }) : { candidates: [] };
  const candidates = parsed.candidates;
  const rawIndex = navState.query === query ? navState.index : 0;
  const activeIndex =
    candidates.length === 0 ? -1 : Math.min(Math.max(rawIndex, 0), candidates.length - 1);
  const activeCandidate = activeIndex >= 0 ? candidates[activeIndex] : undefined;
  const activeMonthKey = activeCandidate
    ? `${activeCandidate.date.getFullYear()}-${activeCandidate.date.getMonth()}`
    : null;

  useEffect(() => {
    if (activeCandidate) {
      setMonth(new Date(activeCandidate.date.getFullYear(), activeCandidate.date.getMonth(), 1));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only jump month when highlighted candidate month changes
  }, [activeMonthKey]);

  const showError =
    !!trimmed &&
    candidates.length === 0 &&
    !(parsed.error === "unrecognized" && isNaturalTimePrefix(trimmed));

  const formatCandidate = (dateOnly: string, d: Date) =>
    formatDateOnly(
      dateOnly,
      {
        weekday: "short",
        month: "short",
        day: "numeric",
        ...(d.getFullYear() === now.getFullYear() ? {} : { year: "numeric" as const }),
      },
      locale,
    );

  return (
    <>
      <div className="w-60 border-b px-2 py-1.5">
        <div className="relative flex items-center gap-1.5">
          <CalendarClock className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
          <input
            autoFocus
            type="text"
            autoComplete="off"
            aria-label={common(($) => $.date_input.placeholder)}
            aria-invalid={showError}
            value={query}
            onChange={(event) => {
              const next = event.target.value;
              setQuery(next);
              setNavState({ query: next, index: 0 });
            }}
            onKeyDown={(event) => {
              if (isImeComposing(event)) return;
              if (event.key === "ArrowDown" && candidates.length > 0) {
                event.preventDefault();
                setNavState({ query, index: (activeIndex + 1) % candidates.length });
                return;
              }
              if (event.key === "ArrowUp" && candidates.length > 0) {
                event.preventDefault();
                setNavState({
                  query,
                  index: (activeIndex - 1 + candidates.length) % candidates.length,
                });
                return;
              }
              if (event.key === "Enter" && activeCandidate) {
                event.preventDefault();
                onSelect(activeCandidate.dateOnly);
              }
            }}
            placeholder={common(($) => $.date_input.placeholder)}
            className="h-7 min-w-0 flex-1 bg-transparent pr-5 text-body outline-none placeholder:text-muted-foreground"
          />
          {query && (
            <button
              type="button"
              aria-label={common(($) => $.cancel)}
              onClick={() => {
                setQuery("");
                setNavState({ query: "", index: 0 });
              }}
              className="absolute right-0 rounded-xs p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
            >
              <X className="size-3" />
            </button>
          )}
        </div>
        {candidates.length > 0 && (
          <div className="mt-1 flex flex-col gap-0.5">
            {candidates.map((candidate, index) => {
              const isActive = index === activeIndex;
              const note =
                candidate.disambiguation === "tomorrow_monday"
                  ? inbox(($) => $.snooze.disambiguate_tomorrow_monday)
                  : candidate.disambiguation === "following_monday"
                    ? inbox(($) => $.snooze.disambiguate_following_monday)
                    : undefined;
              return (
                <button
                  key={candidate.dateOnly}
                  type="button"
                  onMouseEnter={(event) => {
                    lastPointerRef.current = { x: event.clientX, y: event.clientY };
                    setNavState({ query, index });
                  }}
                  onMouseMove={(event) => {
                    const last = lastPointerRef.current;
                    if (last && last.x === event.clientX && last.y === event.clientY) return;
                    lastPointerRef.current = { x: event.clientX, y: event.clientY };
                    if (activeIndex !== index) setNavState({ query, index });
                  }}
                  onClick={() => onSelect(candidate.dateOnly)}
                  className={`flex w-full flex-col rounded-md px-2 py-1 text-left text-body transition-colors ${
                    isActive ? "bg-accent text-accent-foreground" : ""
                  }`}
                >
                  <span className="flex w-full items-center gap-2">
                    <span className="min-w-0 flex-1 truncate font-medium">
                      {formatCandidate(candidate.dateOnly, candidate.date)}
                    </span>
                    <span className="shrink-0 text-caption text-muted-foreground tabular-nums">
                      {candidate.dateOnly}
                    </span>
                  </span>
                  {note && (
                    <span className="block w-full truncate text-caption text-muted-foreground">
                      {note}
                    </span>
                  )}
                </button>
              );
            })}
          </div>
        )}
        {showError && (
          <p role="status" className="mt-1 px-1 text-caption text-muted-foreground">
            {common(($) => $.date_input.invalid)}
          </p>
        )}
      </div>
      {/* Empty value above the calendar — the same position every list-backed
          picker puts it in, so clearing a field is always selectable and
          carries the checkmark when the field is empty. */}
      <button
        type="button"
        onClick={onClear}
        className="flex w-full items-center gap-3 border-b px-3 py-2 text-left text-body transition-colors hover:bg-accent"
      >
        <span className="min-w-0 flex-1 truncate text-muted-foreground">
          {emptyLabel}
        </span>
        <Check className={`h-3.5 w-3.5 shrink-0 text-muted-foreground ${date ? "invisible" : ""}`} />
      </button>
      <LazyCalendar
        mode="single"
        selected={date}
        month={month}
        onMonthChange={setMonth}
        defaultMonth={date}
        onSelect={(d: Date | undefined) => {
          if (d) onSelect(toDateOnly(d));
          else onClear();
        }}
      />
    </>
  );
}

/** Default trigger content, kept identical to what the Impl renders. */
function DateTriggerContent({
  value,
  icon,
  placeholder,
  highlightOverdue = false,
}: Pick<DateOnlyPickerProps, "value" | "icon" | "placeholder" | "highlightOverdue">) {
  const locale = useLocale();
  const date = dateOnlyToLocalDate(value);
  const overdue = highlightOverdue && isPastDateOnly(value);
  return (
    <>
      {icon}
      {date ? (
        <span className={overdue ? "text-destructive" : ""}>
          {formatDateOnly(value, { month: "short", day: "numeric" }, locale)}
        </span>
      ) : (
        <span className="text-muted-foreground">{placeholder}</span>
      )}
    </>
  );
}

function DateOnlyPickerImpl({
  value,
  onChange,
  icon,
  placeholder,
  emptyLabel,
  highlightOverdue = false,
  trigger: customTrigger,
  triggerRender,
  tooltip,
  open: controlledOpen,
  onOpenChange: controlledOnOpenChange,
  align = "start",
  defaultOpen = false,
}: DateOnlyPickerProps) {
  const [internalOpen, setInternalOpen] = useState(defaultOpen);
  const open = controlledOpen ?? internalOpen;
  const setOpen = controlledOnOpenChange ?? setInternalOpen;

  const popoverTrigger = (
    <PopoverTrigger
      className={triggerRender ? undefined : DATE_TRIGGER_CLASS}
      render={triggerRender}
    >
      {customTrigger ?? (
        <DateTriggerContent
          value={value}
          icon={icon}
          placeholder={placeholder}
          highlightOverdue={highlightOverdue}
        />
      )}
    </PopoverTrigger>
  );

  return (
    <Popover open={open} onOpenChange={setOpen}>
      {tooltip == null ? (
        popoverTrigger
      ) : (
        <DeferredTooltip trigger={popoverTrigger} content={tooltip} />
      )}
      {/* Keep DateOnlyPopoverBody mounted through the Popover exit animation
          so the popup never collapses to 0 height before fading out (motion.md). */}
      <PopoverContent className="w-auto gap-0 p-0" align={align}>
        <DateOnlyPopoverBody
          value={value}
          emptyLabel={emptyLabel}
          onSelect={(next) => {
            onChange(next);
            setOpen(false);
          }}
          onClear={() => {
            onChange(null);
            setOpen(false);
          }}
        />
      </PopoverContent>
    </Popover>
  );
}
