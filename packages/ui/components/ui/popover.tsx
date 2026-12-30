"use client"

import * as React from "react"
import { Popover as PopoverPrimitive } from "@base-ui/react/popover"

import { cn } from "@multica/ui/lib/utils"
import {
  ContextMenuOwnerProvider,
  useContextMenuOwner,
  useContextMenuOwnerRef,
} from "@multica/ui/hooks/use-context-menu-owner"

// Lets triggers elsewhere in the tree open one popover.
const createPopoverHandle = PopoverPrimitive.createHandle
type PopoverHandle<Payload> = PopoverPrimitive.Handle<Payload>

function Popover<Payload>({ onOpenChange, ...props }: PopoverPrimitive.Root.Props<Payload>) {
  const owner = useContextMenuOwner(onOpenChange)
  return (
    <ContextMenuOwnerProvider value={owner.register}>
      <PopoverPrimitive.Root
        data-slot="popover"
        onOpenChange={owner.onOpenChange}
        {...props}
      />
    </ContextMenuOwnerProvider>
  )
}

function PopoverTrigger<Payload>({ ...props }: PopoverPrimitive.Trigger.Props<Payload>) {
  return (
    <PopoverPrimitive.Trigger
      data-slot="popover-trigger"
      data-trigger="popover"
      {...props}
    />
  )
}

function PopoverContent({
  className,
  align = "center",
  alignOffset = 0,
  side = "bottom",
  sideOffset = 4,
  anchor,
  collisionAvoidance,
  collisionPadding,
  keepMounted,
  ...props
}: PopoverPrimitive.Popup.Props &
  Pick<
    PopoverPrimitive.Positioner.Props,
    "align" | "alignOffset" | "side" | "sideOffset" | "anchor" | "collisionAvoidance" | "collisionPadding"
  > &
  // Keep the popup in the DOM while closed. Needed when the content hosts a
  // modal (confirm dialog / transcript) that opens on click: without it the
  // popup unmounts the moment focus leaves for the dialog, tearing the dialog
  // down with it.
  Pick<PopoverPrimitive.Portal.Props, "keepMounted">) {
  const ownerRef = useContextMenuOwnerRef()
  return (
    <PopoverPrimitive.Portal keepMounted={keepMounted}>
      <PopoverPrimitive.Positioner
        ref={ownerRef}
        align={align}
        alignOffset={alignOffset}
        side={side}
        sideOffset={sideOffset}
        anchor={anchor}
        collisionAvoidance={collisionAvoidance}
        collisionPadding={collisionPadding}
        className="isolate z-50"
      >
        <PopoverPrimitive.Popup
          data-slot="popover-content"
          className={cn(
            "z-50 flex w-72 origin-(--transform-origin) flex-col gap-2 rounded-popover bg-surface-raised p-3 text-body text-popover-foreground shadow-menu ring-1 ring-floating-border outline-hidden transition-[opacity,scale,translate] duration-150 ease-ui-out data-ending-style:duration-100 data-ending-style:ease-ui-in motion-reduce:transition-none data-starting-style:opacity-0 data-starting-style:scale-95 data-ending-style:opacity-0 data-ending-style:scale-95 data-[side=bottom]:data-starting-style:-translate-y-1 data-[side=bottom]:data-ending-style:-translate-y-1 data-[side=top]:data-starting-style:translate-y-1 data-[side=top]:data-ending-style:translate-y-1 data-[side=left]:data-starting-style:translate-x-1 data-[side=left]:data-ending-style:translate-x-1 data-[side=right]:data-starting-style:-translate-x-1 data-[side=right]:data-ending-style:-translate-x-1 data-[side=inline-start]:data-starting-style:translate-x-1 data-[side=inline-start]:data-ending-style:translate-x-1 data-[side=inline-end]:data-starting-style:-translate-x-1 data-[side=inline-end]:data-ending-style:-translate-x-1",
            className
          )}
          {...props}
        />
      </PopoverPrimitive.Positioner>
    </PopoverPrimitive.Portal>
  )
}

function PopoverHeader({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="popover-header"
      className={cn("flex flex-col gap-0.5 text-body", className)}
      {...props}
    />
  )
}

function PopoverTitle({ className, ...props }: PopoverPrimitive.Title.Props) {
  return (
    <PopoverPrimitive.Title
      data-slot="popover-title"
      className={cn("font-heading font-medium", className)}
      {...props}
    />
  )
}

function PopoverDescription({
  className,
  ...props
}: PopoverPrimitive.Description.Props) {
  return (
    <PopoverPrimitive.Description
      data-slot="popover-description"
      className={cn("text-muted-foreground", className)}
      {...props}
    />
  )
}

export {
  createPopoverHandle,
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
  type PopoverHandle,
}
