"use client"

import * as React from "react"
import { Dialog as DialogPrimitive } from "@base-ui/react/dialog"

import { cn } from "@multica/ui/lib/utils"
import { Button } from "@multica/ui/components/ui/button"
import { XIcon } from "@multica/ui/icons"

function Dialog({ onOpenChange, modal = true, ...props }: DialogPrimitive.Root.Props) {
  const handleOpenChange: NonNullable<DialogPrimitive.Root.Props["onOpenChange"]> = (open, details) => {
    const target = details.event.target
    // Extensions can hide a suggestion during a press, retargeting the click
    // to body/html. A modal's outside click should land on its backdrop.
    if (
      !open && modal && details.reason === "outside-press" &&
      target instanceof Element && target.matches("html, body")
    ) {
      details.cancel()
      return
    }
    onOpenChange?.(open, details)
  }

  return <DialogPrimitive.Root data-slot="dialog" {...props} modal={modal} onOpenChange={handleOpenChange} />
}

function DialogTrigger({ ...props }: DialogPrimitive.Trigger.Props) {
  return (
    <DialogPrimitive.Trigger
      data-slot="dialog-trigger"
      data-trigger="dialog"
      {...props}
    />
  )
}

function DialogPortal({ ...props }: DialogPrimitive.Portal.Props) {
  return <DialogPrimitive.Portal data-slot="dialog-portal" {...props} />
}

function DialogClose({ ...props }: DialogPrimitive.Close.Props) {
  return <DialogPrimitive.Close data-slot="dialog-close" {...props} />
}

function DialogOverlay({
  className,
  ...props
}: DialogPrimitive.Backdrop.Props) {
  return (
    <DialogPrimitive.Backdrop
      data-slot="dialog-overlay"
      className={cn(
        "fixed inset-0 isolate z-50 bg-backdrop-scrim transition-opacity duration-150 ease-ui-out data-ending-style:duration-100 data-ending-style:ease-ui-in data-starting-style:opacity-0 data-ending-style:opacity-0 motion-reduce:transition-none",
        className
      )}
      {...props}
    />
  )
}

/**
 * The box a centred popup is laid out in: the viewport minus its safe-area
 * insets, so no popup reaches under a camera or the home indicator. The
 * transform makes it the containing block of the `fixed` popup inside, which
 * is why popups centre with `top-1/2 left-1/2` and size with `%`, never
 * `vw` or `dvh`: those still measure the whole screen.
 */
function SafeAreaLayer({ children }: { children: React.ReactNode }) {
  return (
    <div
      data-slot="safe-area-layer"
      className="pointer-events-none fixed top-[env(safe-area-inset-top)] right-[env(safe-area-inset-right)] bottom-[env(safe-area-inset-bottom)] left-[env(safe-area-inset-left)] z-50 [transform:translateZ(0)] *:pointer-events-auto"
    >
      {children}
    </div>
  )
}

type DialogContentProps = DialogPrimitive.Popup.Props & {
  showCloseButton?: boolean
  /** Smoothly animate width/max-width/height changes (e.g. expandable composer dialogs). */
  animateSize?: boolean
  overlayClassName?: string
}

function DialogContent({ overlayClassName, ...props }: DialogContentProps) {
  return (
    <DialogPortal>
      {/* Nested dialogs need their own backdrop for outside dismissal. */}
      <DialogOverlay forceRender className={overlayClassName} />
      <SafeAreaLayer>
        <DialogPopup {...props} />
      </SafeAreaLayer>
    </DialogPortal>
  )
}

function DialogPopup({
  className,
  children,
  showCloseButton = true,
  animateSize = false,
  ...props
}: Omit<DialogContentProps, "overlayClassName">) {
  // The portal mounts fresh on each open. Keep the title width stable when
  // a pending action temporarily removes the close button.
  const [openedWithCloseButton] = React.useState(showCloseButton)

  return (
    <DialogPrimitive.Popup
      data-slot="dialog-content"
      className={cn(
        // The popup is centred by transform, so without a height bound it
        // grows in both directions and pushes its own footer past the
        // viewport edge — the save button of a content-driven dialog (a
        // property with many options, say) becomes unclickable. Cap it to
        // the safe area and let it scroll as a last resort; a dialog that
        // fits is unaffected. `overflow-auto` shares tailwind-merge's
        // conflict group with `overflow-hidden`, so a dialog that manages
        // its own scrolling still opts out by passing that.
        "fixed top-1/2 left-1/2 z-50 grid max-h-[calc(100%-2rem)] w-full max-w-[calc(100%-2rem)] -translate-x-1/2 -translate-y-1/2 gap-4 overflow-auto rounded-dialog bg-surface-raised p-4 text-body text-popover-foreground shadow-floating ring-1 ring-floating-border outline-none sm:max-w-sm ease-ui-out data-ending-style:duration-100 data-ending-style:ease-ui-in data-starting-style:opacity-0 data-starting-style:scale-95 data-ending-style:opacity-0 data-ending-style:scale-95 motion-reduce:transition-none",
        // The built-in close button extends 20px into the padded content.
        // Custom headers and titles own their spacing (including truncation).
        (openedWithCloseButton || showCloseButton) && "[&>.dialog-default-header:first-child>.dialog-default-title:first-child]:pr-6",
        animateSize
          ? "transition-[opacity,scale,width,max-width,height] [interpolate-size:allow-keywords] duration-200"
          : "transition-[opacity,scale] duration-150",
        className
      )}
      {...props}
      data-modal-surface=""
    >
      {children}
      {showCloseButton && (
        <DialogPrimitive.Close
          data-slot="dialog-close"
          render={
            <Button
              variant="ghost"
              className="absolute top-2 right-2 rounded-button"
              size="icon-sm"
            />
          }
        >
          <XIcon
          />
          <span className="sr-only">Close</span>
        </DialogPrimitive.Close>
      )}
    </DialogPrimitive.Popup>
  )
}

function DialogHeader({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="dialog-header"
      className={cn("flex flex-col gap-2", !className && "dialog-default-header", className)}
      {...props}
    />
  )
}

function DialogFooter({
  className,
  showCloseButton = false,
  children,
  ...props
}: React.ComponentProps<"div"> & {
  showCloseButton?: boolean
}) {
  return (
    <div
      data-slot="dialog-footer"
      className={cn(
        "-mx-4 -mb-4 flex flex-col-reverse gap-2 rounded-b-dialog border-t border-surface-border bg-surface-hover/70 p-3 sm:flex-row sm:justify-end",
        className
      )}
      {...props}
    >
      {children}
      {showCloseButton && (
        <DialogPrimitive.Close render={<Button variant="outline" />}>
          Close
        </DialogPrimitive.Close>
      )}
    </div>
  )
}

function DialogTitle({ className, ...props }: DialogPrimitive.Title.Props) {
  return (
    <DialogPrimitive.Title
      data-slot="dialog-title"
      className={cn(
        "font-heading text-title-sm font-medium",
        className ? "leading-none" : "dialog-default-title leading-tight text-balance wrap-anywhere",
        className
      )}
      {...props}
    />
  )
}

function DialogDescription({
  className,
  ...props
}: DialogPrimitive.Description.Props) {
  return (
    <DialogPrimitive.Description
      data-slot="dialog-description"
      className={cn(
        "text-body text-muted-foreground text-pretty wrap-anywhere *:[a]:underline *:[a]:underline-offset-3 *:[a]:hover:text-foreground",
        className
      )}
      {...props}
    />
  )
}

export {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogOverlay,
  DialogPortal,
  DialogTitle,
  DialogTrigger,
  SafeAreaLayer,
}
