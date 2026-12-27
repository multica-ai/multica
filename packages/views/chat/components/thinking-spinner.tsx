"use client";

import { cn } from "@multica/ui/lib/utils";

/**
 * Unbranded thin rotating arc spinner for Chat thinking & active work states.
 * Uses a subtle track ring + rotating 90-degree arc and stops spinning cleanly
 * under `prefers-reduced-motion`.
 */
export function ThinkingSpinner({
  size = 14,
  className,
}: {
  size?: number;
  className?: string;
}) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 16 16"
      fill="none"
      aria-hidden="true"
      data-slot="thinking-spinner"
      className={cn(
        "shrink-0 text-muted-foreground animate-spin motion-reduce:animate-none",
        className,
      )}
    >
      <circle
        cx="8"
        cy="8"
        r="5.75"
        stroke="currentColor"
        strokeWidth="1.75"
        strokeOpacity="0.2"
      />
      <path
        d="M8 2.25A5.75 5.75 0 0 1 13.75 8"
        stroke="currentColor"
        strokeWidth="1.75"
        strokeLinecap="round"
      />
    </svg>
  );
}
