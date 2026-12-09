import { cn } from "@multica/ui/lib/utils"
import { Loader2Icon } from "@multica/ui/icons"

type SpinnerProps = Omit<React.ComponentProps<"span">, "children"> & {
  icon?: React.ComponentType<{ className?: string; strokeWidth?: number; "aria-hidden"?: boolean }>
  strokeWidth?: number
}

/**
 * A spinning icon. The rotation runs on an HTML wrapper rather than on the
 * `<svg>`: Chromium does not hand transform animations on SVG elements to the
 * compositor, so a spinning `<svg>` restyles and repaints on the main thread
 * every frame for as long as it is on screen. Sizing, color and animation
 * classes go on the wrapper; the glyph fills it and inherits `currentColor`.
 */
function Spinner({ icon: Icon = Loader2Icon, strokeWidth, className, ...props }: SpinnerProps) {
  return (
    <span
      role="status"
      aria-label="Loading"
      data-slot="spinner"
      className={cn("inline-flex size-4 shrink-0 animate-spin motion-reduce:animate-none", className)}
      {...props}
    >
      <Icon className="size-full" strokeWidth={strokeWidth} aria-hidden />
    </span>
  )
}

export { Spinner }
