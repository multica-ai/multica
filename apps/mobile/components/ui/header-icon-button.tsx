import { cn } from "@/lib/utils";
import { IconButton, type IconButtonProps } from "@/components/ui/icon-button";

/**
 * Translucent "glass" surface shared by every circular header action.
 */
const HEADER_ICON_BUTTON_SURFACE =
  "size-10 rounded-full border border-border/60 bg-card/95 shadow-sm shadow-black/5";

/**
 * Circular header action used on tab roots and the chat title bar.
 * Keeps the 44pt iOS target while the visible surface stays at 40pt.
 */
export function HeaderIconButton({
  className,
  hitSlop = 4,
  ...props
}: Omit<IconButtonProps, "hitSlop"> & { hitSlop?: number }) {
  return (
    <IconButton
      hitSlop={hitSlop}
      className={cn(HEADER_ICON_BUTTON_SURFACE, "active:bg-secondary", className)}
      {...props}
    />
  );
}
