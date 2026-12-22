"use client"

import { Tooltip as TooltipPrimitive } from "@base-ui/react/tooltip"

import { useEffect } from "react"

import { cn } from "@multica/ui/lib/utils"

/** Hover time before a tooltip opens, shared by every tooltip in the app. */
const TOOLTIP_OPEN_DELAY = 500

/**
 * After a tooltip closes, hovering another trigger within this window opens it
 * at once, so moving along a toolbar only waits on the first tooltip.
 */
const TOOLTIP_INSTANT_WINDOW = 400

// Tooltip activity across every tooltip popup, including ones Base UI's delay
// group doesn't see (DeferredTooltip drives a controlled Tooltip with no
// Trigger). Updated by the popup itself as it mounts and unmounts.
let openPopups = 0
let lastPopupClosedAt = Number.NEGATIVE_INFINITY

/** True while a tooltip is showing or just closed, i.e. the next one should skip its delay. */
function isTooltipInstantPhase(): boolean {
  return (
    openPopups > 0 ||
    Date.now() - lastPopupClosedAt < TOOLTIP_INSTANT_WINDOW
  )
}

function TooltipActivity() {
  useEffect(() => {
    openPopups += 1
    return () => {
      openPopups -= 1
      lastPopupClosedAt = Date.now()
    }
  }, [])
  return null
}

function TooltipProvider({
  delay = TOOLTIP_OPEN_DELAY,
  timeout = TOOLTIP_INSTANT_WINDOW,
  ...props
}: TooltipPrimitive.Provider.Props) {
  return (
    <TooltipPrimitive.Provider
      data-slot="tooltip-provider"
      delay={delay}
      timeout={timeout}
      {...props}
    />
  )
}

// Tooltips in Multica carry non-interactive labels, shortcuts, and timestamps
// (hover-interactive previews use HoverCard). Disabling the hoverable popup by
// default puts `pointer-events: none` on the positioner and skips Base UI's
// safe-polygon bridge, so moving upward across a dense column of triggers
// (Activity timestamps, sidebar rows, inbox actions) switches to the row above
// instead of getting caught on the previous tooltip's popup. Callers can still
// pass `disableHoverablePopup={false}` when a tooltip needs to stay open while
// hovered.
function Tooltip({
  disableHoverablePopup = true,
  ...props
}: TooltipPrimitive.Root.Props) {
  return (
    <TooltipPrimitive.Root
      data-slot="tooltip"
      disableHoverablePopup={disableHoverablePopup}
      {...props}
    />
  )
}

function TooltipTrigger({ ...props }: TooltipPrimitive.Trigger.Props) {
  return (
    <TooltipPrimitive.Trigger
      data-slot="tooltip-trigger"
      data-trigger="tooltip"
      {...props}
    />
  )
}

function TooltipContent({
  className,
  side = "top",
  sideOffset = 4,
  align = "center",
  alignOffset = 0,
  anchor,
  children,
  ...props
}: TooltipPrimitive.Popup.Props &
  Pick<
    TooltipPrimitive.Positioner.Props,
    "align" | "alignOffset" | "side" | "sideOffset" | "anchor"
  >) {
  // The popup is a `.dark` scope, so the text, status colors, and keycaps
  // inside it take dark-theme values against the dark tooltip surface in both
  // page themes. Its own fill and shadow are resolved on the positioner, which
  // is still in the page theme. A theme's --tooltip-foreground is never
  // declared by `.dark`, so it reaches the text from either mode.
  //
  // Instant phase skips the enter transition (`not-data-ending-style:data-[instant]:duration-0!`)
  // without mutating `transition-duration` on an active exit (`data-ending-style`).
  // Base UI 1.3's `useOpenChangeComplete` passes `treatAbortedAsFinished = false`:
  // zeroing a CSS transition's duration mid-exit aborts the running `CSSTransition`
  // with zero remaining animations, so `forceUnmount()` is never called and the
  // popup stays stuck on screen (MUL-9998). Keeping `data-ending-style` on the
  // scoped 100ms `opacity,scale,translate` transition lets enter/exit stay fully
  // interruptible while guaranteeing every closing popup finishes and unmounts.
  return (
    <TooltipPrimitive.Portal>
      <TooltipPrimitive.Positioner
        align={align}
        alignOffset={alignOffset}
        side={side}
        sideOffset={sideOffset}
        anchor={anchor}
        className="isolate z-50 [--tooltip-fill:var(--tooltip)] [--tooltip-elevation:var(--tooltip-shadow)]"
      >
        <TooltipPrimitive.Popup
          data-slot="tooltip-content"
          className={cn(
            "dark z-50 inline-flex w-fit max-w-xs origin-(--transform-origin) items-center gap-1.5 rounded-tooltip bg-(--tooltip-fill) px-2.5 py-1 text-caption text-tooltip-foreground shadow-(--tooltip-elevation) transition-[opacity,scale,translate] duration-100 ease-ui-out data-ending-style:ease-ui-in has-data-[slot=kbd]:pr-1.5 **:data-[slot=kbd]:relative **:data-[slot=kbd]:isolate **:data-[slot=kbd]:z-50 **:data-[slot=kbd]:rounded-sm data-starting-style:opacity-0 data-starting-style:scale-95 data-ending-style:opacity-0 data-ending-style:scale-95 data-[side=bottom]:data-starting-style:-translate-y-1 data-[side=bottom]:data-ending-style:-translate-y-1 data-[side=top]:data-starting-style:translate-y-1 data-[side=top]:data-ending-style:translate-y-1 data-[side=left]:data-starting-style:translate-x-1 data-[side=left]:data-ending-style:translate-x-1 data-[side=right]:data-starting-style:-translate-x-1 data-[side=right]:data-ending-style:-translate-x-1 data-[side=inline-start]:data-starting-style:translate-x-1 data-[side=inline-start]:data-ending-style:translate-x-1 data-[side=inline-end]:data-starting-style:-translate-x-1 data-[side=inline-end]:data-ending-style:-translate-x-1 not-data-ending-style:data-[instant]:duration-0! motion-reduce:transition-none",
            className
          )}
          {...props}
        >
          <TooltipActivity />
          {children}
        </TooltipPrimitive.Popup>
      </TooltipPrimitive.Positioner>
    </TooltipPrimitive.Portal>
  )
}

export {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
  TooltipProvider,
  TOOLTIP_OPEN_DELAY,
  TOOLTIP_INSTANT_WINDOW,
  isTooltipInstantPhase,
}
