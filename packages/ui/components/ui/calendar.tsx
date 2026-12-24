"use client"

import * as React from "react"
import {
  DayPicker,
  getDefaultClassNames,
  type DayButton,
  type Locale,
} from "react-day-picker"

import { cn } from "@multica/ui/lib/utils"
import { Button, buttonVariants } from "@multica/ui/components/ui/button"
import { ChevronLeftIcon, ChevronRightIcon, ChevronDownIcon } from "@multica/ui/icons"

function Calendar({
  className,
  classNames,
  showOutsideDays = true,
  captionLayout = "label",
  buttonVariant = "ghost",
  locale,
  formatters,
  components,
  ...props
}: React.ComponentProps<typeof DayPicker> & {
  buttonVariant?: React.ComponentProps<typeof Button>["variant"]
}) {
  const defaultClassNames = getDefaultClassNames()

  return (
    <DayPicker
      showOutsideDays={showOutsideDays}
      className={cn(
        "group/calendar bg-background p-2 [--cell-radius:var(--radius-md)] [--cell-size:--spacing(7)] in-data-[slot=card-content]:bg-transparent in-data-[slot=dropdown-menu-content]:bg-transparent in-data-[slot=dropdown-menu-sub-content]:bg-transparent in-data-[slot=popover-content]:bg-transparent",
        String.raw`rtl:**:[.rdp-button\_next>svg]:rotate-180`,
        String.raw`rtl:**:[.rdp-button\_previous>svg]:rotate-180`,
        className
      )}
      captionLayout={captionLayout}
      locale={locale}
      formatters={{
        formatMonthDropdown: (date) =>
          date.toLocaleString(locale?.code, { month: "short" }),
        ...formatters,
      }}
      classNames={{
        root: cn("w-full", defaultClassNames.root),
        months: cn(
          "relative flex flex-col gap-4 md:flex-row",
          defaultClassNames.months
        ),
        month: cn("flex w-full flex-col gap-4", defaultClassNames.month),
        nav: cn(
          "absolute inset-x-0 top-0 flex w-full items-center justify-between gap-1",
          defaultClassNames.nav
        ),
        button_previous: cn(
          buttonVariants({ variant: buttonVariant }),
          "size-(--cell-size) p-0 select-none aria-disabled:opacity-50",
          defaultClassNames.button_previous
        ),
        button_next: cn(
          buttonVariants({ variant: buttonVariant }),
          "size-(--cell-size) p-0 select-none aria-disabled:opacity-50",
          defaultClassNames.button_next
        ),
        month_caption: cn(
          "flex h-(--cell-size) w-full items-center justify-center px-(--cell-size)",
          defaultClassNames.month_caption
        ),
        dropdowns: cn(
          "flex h-(--cell-size) w-full items-center justify-center gap-1.5 text-body font-medium",
          defaultClassNames.dropdowns
        ),
        dropdown_root: cn(
          "relative rounded-(--cell-radius)",
          defaultClassNames.dropdown_root
        ),
        dropdown: cn(
          "absolute inset-0 bg-popover opacity-0",
          defaultClassNames.dropdown
        ),
        caption_label: cn(
          "font-medium select-none",
          captionLayout === "label"
            ? "text-body"
            : "flex items-center gap-1 rounded-(--cell-radius) text-body [&>svg]:size-3.5 [&>svg]:text-muted-foreground",
          defaultClassNames.caption_label
        ),
        month_grid: cn("w-full border-collapse", defaultClassNames.month_grid),
        weekdays: cn("flex w-full", defaultClassNames.weekdays),
        weekday: cn(
          "min-w-[calc(var(--cell-size)+0.25rem)] flex-1 rounded-(--cell-radius) text-center text-caption font-normal text-muted-foreground select-none",
          defaultClassNames.weekday
        ),
        week: cn("mt-2 flex w-full", defaultClassNames.week),
        week_number_header: cn(
          "w-(--cell-size) select-none",
          defaultClassNames.week_number_header
        ),
        week_number: cn(
          "text-caption text-muted-foreground select-none",
          defaultClassNames.week_number
        ),
        day: cn(
          "group/day relative flex h-(--cell-size) min-w-[calc(var(--cell-size)+0.25rem)] flex-1 items-center justify-center p-0 text-center select-none",
          defaultClassNames.day
        ),
        range_start: cn(
          String.raw`relative isolate z-0 [&:not(.rdp-range\_end):not(:last-child)]:after:absolute [&:not(.rdp-range\_end):not(:last-child)]:after:inset-y-0 [&:not(.rdp-range\_end):not(:last-child)]:after:start-1/2 [&:not(.rdp-range\_end):not(:last-child)]:after:end-0 [&:not(.rdp-range\_end):not(:last-child)]:after:bg-muted`,
          defaultClassNames.range_start
        ),
        range_middle: cn(
          "rounded-none bg-muted last:rounded-e-(--cell-radius)",
          props.showWeekNumber
            ? "[&:nth-child(2)]:rounded-s-(--cell-radius)"
            : "first:rounded-s-(--cell-radius)",
          defaultClassNames.range_middle
        ),
        range_end: cn(
          "relative isolate z-0",
          props.showWeekNumber
            ? String.raw`[&:not(.rdp-range\_start):not(:nth-child(2))]:before:absolute [&:not(.rdp-range\_start):not(:nth-child(2))]:before:inset-y-0 [&:not(.rdp-range\_start):not(:nth-child(2))]:before:start-0 [&:not(.rdp-range\_start):not(:nth-child(2))]:before:end-1/2 [&:not(.rdp-range\_start):not(:nth-child(2))]:before:bg-muted`
            : String.raw`[&:not(.rdp-range\_start):not(:first-child)]:before:absolute [&:not(.rdp-range\_start):not(:first-child)]:before:inset-y-0 [&:not(.rdp-range\_start):not(:first-child)]:before:start-0 [&:not(.rdp-range\_start):not(:first-child)]:before:end-1/2 [&:not(.rdp-range\_start):not(:first-child)]:before:bg-muted`,
          defaultClassNames.range_end
        ),
        today: cn(defaultClassNames.today),
        outside: cn(
          "text-muted-foreground aria-selected:text-muted-foreground",
          defaultClassNames.outside
        ),
        disabled: cn(
          "text-muted-foreground opacity-50",
          defaultClassNames.disabled
        ),
        hidden: cn("invisible", defaultClassNames.hidden),
        ...classNames,
      }}
      components={{
        Root: ({ className, rootRef, ...props }) => {
          return (
            <div
              data-slot="calendar"
              ref={rootRef}
              className={cn(className)}
              {...props}
            />
          )
        },
        Chevron: ({ className, orientation, ...props }) => {
          if (orientation === "left") {
            return (
              <ChevronLeftIcon className={cn("size-4", className)} {...props} />
            )
          }

          if (orientation === "right") {
            return (
              <ChevronRightIcon className={cn("size-4", className)} {...props} />
            )
          }

          return (
            <ChevronDownIcon className={cn("size-4", className)} {...props} />
          )
        },
        DayButton: ({ ...props }) => (
          <CalendarDayButton locale={locale} {...props} />
        ),
        WeekNumber: ({ children, ...props }) => {
          return (
            <td {...props}>
              <div className="flex size-(--cell-size) items-center justify-center text-center">
                {children}
              </div>
            </td>
          )
        },
        ...components,
      }}
      {...props}
    />
  )
}

function CalendarDayButton({
  className,
  day,
  modifiers,
  locale,
  ...props
}: React.ComponentProps<typeof DayButton> & { locale?: Partial<Locale> }) {
  const ref = React.useRef<HTMLButtonElement>(null)
  React.useEffect(() => {
    if (modifiers.focused) ref.current?.focus()
  }, [modifiers.focused])

  const isSelectedSingle =
    Boolean(modifiers.selected) &&
    !modifiers.range_start &&
    !modifiers.range_end &&
    !modifiers.range_middle
  const isSelectedEndpoint =
    isSelectedSingle || Boolean(modifiers.range_start) || Boolean(modifiers.range_end)

  return (
    <Button
      ref={ref}
      variant={isSelectedEndpoint ? "default" : "ghost"}
      size="icon"
      data-day={day.date.toLocaleDateString(locale?.code)}
      data-selected-single={isSelectedSingle}
      data-range-start={modifiers.range_start}
      data-range-end={modifiers.range_end}
      data-range-middle={modifiers.range_middle}
      className={cn(
        "relative isolate z-10 flex size-(--cell-size) flex-col gap-1 rounded-(--cell-radius) border-0 leading-none font-normal focus-visible:z-20 [&>span]:text-caption [&>span]:opacity-70",
        modifiers.today && !modifiers.selected && "bg-muted text-foreground",
        modifiers.range_middle &&
          "w-full rounded-none bg-transparent text-foreground group-first/day:rounded-s-(--cell-radius) group-last/day:rounded-e-(--cell-radius)",
        className
      )}
      {...props}
    />
  )
}

export { Calendar, CalendarDayButton }
