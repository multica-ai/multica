import * as React from "react"
import { cva, type VariantProps } from "class-variance-authority"

import { cn } from "@multica/ui/lib/utils"

const cardVariants = cva(
  "group/card flex flex-col overflow-hidden rounded-card border border-surface-border bg-surface text-body text-surface-foreground shadow-surface transition-[background-color,border-color,box-shadow] duration-150 ease-ui-out motion-reduce:transition-none has-data-[slot=card-footer]:pb-0 has-[>img:first-child]:pt-0 *:[img:first-child]:rounded-t-xl *:[img:last-child]:rounded-b-xl",
  {
    variants: {
      size: {
        default: "gap-4 py-4",
        sm: "gap-3 rounded-lg py-3 *:[img:first-child]:rounded-t-lg *:[img:last-child]:rounded-b-lg",
      },
      interactive: {
        true: "cursor-pointer [@media(hover:hover)]:hover:border-foreground/15 [@media(hover:hover)]:hover:shadow-menu dark:[@media(hover:hover)]:hover:border-foreground/20",
        false: "",
      },
      selected: {
        true: "border-foreground/18 bg-surface-selected/70 shadow-surface [@media(hover:hover)]:hover:border-foreground/18 [@media(hover:hover)]:hover:shadow-surface dark:border-foreground/22",
        false: "",
      },
    },
    defaultVariants: {
      size: "default",
      interactive: false,
      selected: false,
    },
  }
)

function Card({
  className,
  size = "default",
  interactive = false,
  selected = false,
  ...props
}: React.ComponentProps<"div"> &
  VariantProps<typeof cardVariants> & {
    /** Hover lift and pointer cue for clickable cards; touch screens skip hover lift. */
    interactive?: boolean
    /** Quiet neutral selected fill and firmer border without loud colored rings. */
    selected?: boolean
  }) {
  return (
    <div
      data-slot="card"
      data-size={size}
      data-interactive={interactive ? "" : undefined}
      data-selected={selected ? "" : undefined}
      className={cn(cardVariants({ size, interactive, selected }), className)}
      {...props}
    />
  )
}

function CardHeader({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="card-header"
      className={cn(
        "group/card-header @container/card-header grid auto-rows-min items-start gap-1 rounded-t-xl px-4 group-data-[size=sm]/card:rounded-t-lg group-data-[size=sm]/card:px-3 has-data-[slot=card-action]:grid-cols-[1fr_auto] has-data-[slot=card-description]:grid-rows-[auto_auto] [.border-b]:pb-4 group-data-[size=sm]/card:[.border-b]:pb-3",
        className
      )}
      {...props}
    />
  )
}

function CardTitle({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="card-title"
      className={cn(
        "font-heading text-title-sm leading-snug font-medium group-data-[size=sm]/card:text-body",
        className
      )}
      {...props}
    />
  )
}

function CardDescription({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="card-description"
      className={cn("text-body text-muted-foreground", className)}
      {...props}
    />
  )
}

function CardAction({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="card-action"
      className={cn(
        "col-start-2 row-span-2 row-start-1 self-start justify-self-end",
        className
      )}
      {...props}
    />
  )
}

function CardContent({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="card-content"
      className={cn("px-4 group-data-[size=sm]/card:px-3", className)}
      {...props}
    />
  )
}

function CardFooter({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="card-footer"
      className={cn(
        "flex items-center rounded-b-xl border-t border-surface-border bg-surface-hover/70 p-4 group-data-[size=sm]/card:rounded-b-lg group-data-[size=sm]/card:p-3",
        className
      )}
      {...props}
    />
  )
}

export {
  Card,
  cardVariants,
  CardHeader,
  CardFooter,
  CardTitle,
  CardAction,
  CardDescription,
  CardContent,
}
