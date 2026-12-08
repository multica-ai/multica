"use client"

import { PreviewCard as PreviewCardPrimitive } from "@base-ui/react/preview-card"

import { cn } from "@multica/ui/lib/utils"

function HoverCard({ ...props }: PreviewCardPrimitive.Root.Props) {
  return <PreviewCardPrimitive.Root data-slot="hover-card" {...props} />
}

function HoverCardTrigger({ ...props }: PreviewCardPrimitive.Trigger.Props) {
  return (
    <PreviewCardPrimitive.Trigger
      data-slot="hover-card-trigger"
      data-trigger="hover-card"
      {...props}
    />
  )
}

function HoverCardContent({
  className,
  side = "bottom",
  sideOffset = 4,
  align = "center",
  alignOffset = 4,
  onClick,
  onContextMenu,
  onAuxClick,
  onDoubleClick,
  ...props
}: PreviewCardPrimitive.Popup.Props &
  Pick<
    PreviewCardPrimitive.Positioner.Props,
    "align" | "alignOffset" | "side" | "sideOffset"
  >) {
  // Stop interaction events from bubbling out of the popup. Base UI portals
  // the popup to <body> so the DOM is detached, but React's synthetic event
  // system still bubbles through the React component tree — without this,
  // events on the popup would also fire on any ancestor of the trigger
  // (e.g. a clickable issue list row, a wrapping <a>).
  //
  // We stop the safe set: click / contextmenu / auxclick / dblclick.
  // We deliberately do NOT stop pointerdown / mousedown — Base UI's
  // outside-click dismiss listens to pointerdown on document and uses an
  // "inside React tree" check to decide whether to close. Stopping
  // pointerdown inside the popup would make the dismiss handler wrongly
  // think the click happened outside, requiring two clicks to close
  // (mirrors radix-ui/primitives#2782).
  const stop = <E extends React.SyntheticEvent>(forwarded?: (e: E) => void) =>
    (e: E) => {
      e.stopPropagation()
      forwarded?.(e)
    }
  return (
    <PreviewCardPrimitive.Portal data-slot="hover-card-portal">
      <PreviewCardPrimitive.Positioner
        align={align}
        alignOffset={alignOffset}
        side={side}
        sideOffset={sideOffset}
        className="isolate z-50"
      >
        <PreviewCardPrimitive.Popup
          data-slot="hover-card-content"
          onClick={stop(onClick)}
          onContextMenu={stop(onContextMenu)}
          onAuxClick={stop(onAuxClick)}
          onDoubleClick={stop(onDoubleClick)}
          className={cn(
            "z-50 w-64 origin-(--transform-origin) rounded-popover bg-surface-raised p-2.5 text-body text-popover-foreground shadow-[var(--menu-shadow)] ring-1 ring-floating-border outline-hidden transition-[opacity,scale,translate] duration-150 ease-[cubic-bezier(0.23,1,0.32,1)] data-ending-style:duration-100 data-ending-style:ease-[cubic-bezier(0.4,0,1,1)] motion-reduce:transition-none data-starting-style:opacity-0 data-starting-style:scale-95 data-ending-style:opacity-0 data-ending-style:scale-95 data-[side=bottom]:data-starting-style:-translate-y-1 data-[side=bottom]:data-ending-style:-translate-y-1 data-[side=top]:data-starting-style:translate-y-1 data-[side=top]:data-ending-style:translate-y-1 data-[side=left]:data-starting-style:translate-x-1 data-[side=left]:data-ending-style:translate-x-1 data-[side=right]:data-starting-style:-translate-x-1 data-[side=right]:data-ending-style:-translate-x-1 data-[side=inline-start]:data-starting-style:translate-x-1 data-[side=inline-start]:data-ending-style:translate-x-1 data-[side=inline-end]:data-starting-style:-translate-x-1 data-[side=inline-end]:data-ending-style:-translate-x-1",
            className
          )}
          {...props}
        />
      </PreviewCardPrimitive.Positioner>
    </PreviewCardPrimitive.Portal>
  )
}

export { HoverCard, HoverCardTrigger, HoverCardContent }
