import { mergeProps } from "@base-ui/react/merge-props"
import { useRender } from "@base-ui/react/use-render"
import { cva, type VariantProps } from "class-variance-authority"

import { cn } from "@multica/ui/lib/utils"

const badgeVariants = cva(
  "group/badge inline-flex w-fit shrink-0 items-center justify-center gap-1.5 overflow-hidden rounded-sm border border-transparent font-medium whitespace-nowrap tabular-nums transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring has-data-[icon=inline-end]:pr-1 has-data-[icon=inline-start]:pl-1 aria-invalid:border-destructive aria-invalid:ring-1 aria-invalid:ring-destructive/40 [&>svg]:pointer-events-none [&>svg]:size-3!",
  {
    variants: {
      variant: {
        default: "bg-primary text-primary-foreground [a]:hover:bg-primary/80",
        secondary:
          "bg-secondary text-secondary-foreground [a]:hover:bg-secondary/80",
        neutral:
          "bg-muted text-muted-foreground [a]:hover:bg-muted/80",
        info:
          "bg-info-soft text-info [a]:hover:bg-info/20",
        success:
          "bg-success-soft text-success [a]:hover:bg-success/20",
        warning:
          "bg-warning-soft text-warning [a]:hover:bg-warning/20",
        destructive:
          "bg-destructive-soft text-destructive focus-visible:outline-destructive [a]:hover:bg-destructive/20",
        category:
          "bg-category-soft text-category [a]:hover:bg-category/20",
        outline:
          "border-border text-foreground [a]:hover:bg-muted [a]:hover:text-muted-foreground",
        ghost:
          "hover:bg-muted hover:text-muted-foreground dark:hover:bg-muted/50",
        link: "text-primary underline-offset-4 hover:underline",
      },
      size: {
        sm: "h-4.5 px-1.5 text-micro leading-none",
        md: "h-5 px-2 text-caption leading-none",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "md",
    },
  }
)

function formatBadgeCount(count: number, max: number): string {
  const n = Math.max(0, Math.floor(count))
  const top = Math.max(0, Math.floor(Number.isFinite(max) ? max : 99))
  const fmt = (v: number) => new Intl.NumberFormat().format(v)
  return n > top ? `${fmt(top)}+` : fmt(n)
}

type BadgeProps = useRender.ComponentProps<"span"> &
  VariantProps<typeof badgeVariants> & {
    /** Leading 6px status dot inheriting the badge's semantic foreground color. */
    dot?: boolean
    /** Animated halo around the status dot for live / running states. */
    live?: boolean
    /** Renders a compact round count pill ("99+" above max). */
    count?: number
    /** Maximum count displayed before clamping to "<max>+". Defaults to 99. */
    max?: number
  }

function Badge({
  className,
  variant = "default",
  size = "md",
  dot = false,
  live = false,
  count,
  max = 99,
  render,
  children,
  ...props
}: BadgeProps) {
  const isCount = typeof count === "number" && Number.isFinite(count)
  const showDot = !isCount && (dot || live)

  const content = isCount ? (
    formatBadgeCount(count, max)
  ) : (
    <>
      {showDot ? (
        <span
          aria-hidden="true"
          data-slot="badge-dot"
          data-live={live ? "" : undefined}
          className="relative inline-flex size-1.5 shrink-0 items-center justify-center"
        >
          {live ? (
            <span className="animate-badge-live absolute inset-0 rounded-full bg-current" />
          ) : null}
          <span className="size-1.5 rounded-full bg-current" />
        </span>
      ) : null}
      {children}
    </>
  )

  return useRender({
    defaultTagName: "span",
    props: mergeProps<"span">(
      {
        className: cn(
          badgeVariants({ variant, size }),
          isCount && "min-w-5 rounded-full px-1.5",
          showDot && "pl-1.5",
          className
        ),
        children: content,
      },
      props
    ),
    render,
    state: {
      slot: "badge",
      variant,
      size,
      ...(isCount ? { count: true } : {}),
      ...(live ? { live: true } : {}),
    },
  })
}

export { Badge, badgeVariants, type BadgeProps }
