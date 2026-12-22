"use client"

import * as React from "react"
import { Accordion as AccordionPrimitive } from "@base-ui/react/accordion"

import { cn } from "@multica/ui/lib/utils"

function Accordion({ ...props }: AccordionPrimitive.Root.Props) {
  return <AccordionPrimitive.Root data-slot="accordion" {...props} />
}

function AccordionItem({ className, ...props }: AccordionPrimitive.Item.Props) {
  return (
    <AccordionPrimitive.Item
      data-slot="accordion-item"
      className={className}
      {...props}
    />
  )
}

function AccordionHeader({ className, ...props }: AccordionPrimitive.Header.Props) {
  return (
    <AccordionPrimitive.Header
      data-slot="accordion-header"
      className={className}
      {...props}
    />
  )
}

function AccordionTrigger({ className, ...props }: AccordionPrimitive.Trigger.Props) {
  return (
    <AccordionPrimitive.Trigger
      data-slot="accordion-trigger"
      data-trigger="accordion"
      className={className}
      {...props}
    />
  )
}

/**
 * Base UI keeps `--accordion-panel-height` in px while the panel animates and
 * sets it to `auto` once it rests open. `data-settled` mirrors that so the
 * panel clips only while its height moves and focus rings stay whole at rest.
 */
function observeSettled(panel: HTMLDivElement) {
  const update = () =>
    panel.toggleAttribute(
      "data-settled",
      panel.style.getPropertyValue("--accordion-panel-height") === "auto"
    )
  update()
  const observer = new MutationObserver(update)
  observer.observe(panel, { attributes: true, attributeFilter: ["style"] })
  return () => observer.disconnect()
}

function AccordionPanel({
  className,
  animated = true,
  ref,
  render,
  ...props
}: AccordionPrimitive.Panel.Props & {
  /** Disable height animation for virtualized lists (see `motion.md`). */
  animated?: boolean
}) {
  const panelRef = React.useCallback(
    (panel: HTMLDivElement | null) => {
      if (typeof ref === "function") ref(panel)
      else if (ref) ref.current = panel
      if (!panel || !animated) return
      const disconnect = observeSettled(panel)
      return () => {
        disconnect()
        if (typeof ref === "function") ref(null)
        else if (ref) ref.current = null
      }
    },
    [ref, animated]
  )
  return (
    <AccordionPrimitive.Panel
      ref={panelRef}
      data-slot="accordion-panel"
      className={cn(
        animated &&
          "flow-root h-(--accordion-panel-height) overflow-hidden transition-[height,opacity] duration-200 ease-ui-out data-settled:overflow-visible data-starting-style:h-0 data-starting-style:opacity-0 data-ending-style:h-0 data-ending-style:opacity-0 data-ending-style:duration-150 motion-reduce:transition-none",
        className
      )}
      render={
        render ??
        (animated
          ? (panelProps, state) => (
              <div
                {...panelProps}
                inert={panelProps.inert || state.transitionStatus === "ending"}
              />
            )
          : undefined)
      }
      {...props}
    />
  )
}

export {
  Accordion,
  AccordionItem,
  AccordionHeader,
  AccordionTrigger,
  AccordionPanel,
}
