import { cn } from "@/lib/utils";
import { GlassSurface } from "@/components/ui/glass-surface";
import { IconButton, type IconButtonProps } from "@/components/ui/icon-button";

/**
 * Circular header action used on tab roots and the chat title bar, rendered on
 * the same `GlassSurface` as the composer. Keeps the 44pt iOS target while the
 * visible surface stays at 40pt.
 */
export function HeaderIconButton({
  className,
  hitSlop = 4,
  ...props
}: Omit<IconButtonProps, "hitSlop"> & { hitSlop?: number }) {
  return (
    <GlassSurface
      radius={20}
      className={cn("size-10", className)}
      fallbackClassName="rounded-full border border-border/60 bg-card/95 shadow-sm shadow-black/5"
    >
      <IconButton
        hitSlop={hitSlop}
        className="size-10 rounded-full bg-transparent active:bg-secondary/40"
        {...props}
      />
    </GlassSurface>
  );
}
