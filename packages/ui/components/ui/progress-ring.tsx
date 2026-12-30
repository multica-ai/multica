"use client"

import { cn } from "@multica/ui/lib/utils"

interface ProgressRingProps {
  done: number
  total: number
  size?: number
  strokeWidth?: number
  /** Set false while initial/refetch data is still reconciling so mount-time cache updates snap silently. */
  animated?: boolean
  className?: string
  completeClassName?: string
  activeClassName?: string
}

/**
 * Compact circular progress ring. Transitions stroke-dashoffset smoothly
 * (`motion.md`: 200ms ease-ui-out) and shifts tint on completion.
 */
function ProgressRing({
  done,
  total,
  size = 12,
  strokeWidth = 1.5,
  animated = true,
  className,
  completeClassName = "text-info",
  activeClassName = "text-primary",
}: ProgressRingProps) {
  const radius = (size - strokeWidth) / 2
  const circumference = 2 * Math.PI * radius
  const ratio = total > 0 ? Math.min(Math.max(done / total, 0), 1) : 0
  const offset = circumference * (1 - ratio)
  const isComplete = total > 0 && done >= total

  return (
    <svg
      data-slot="progress-ring"
      width={size}
      height={size}
      viewBox={`0 0 ${size} ${size}`}
      className={cn(
        "shrink-0",
        animated && "transition-colors duration-200 ease-ui-out motion-reduce:transition-none",
        isComplete ? completeClassName : activeClassName,
        className,
      )}
      aria-hidden="true"
    >
      <circle
        cx={size / 2}
        cy={size / 2}
        r={radius}
        fill="none"
        stroke="currentColor"
        strokeOpacity="0.25"
        strokeWidth={strokeWidth}
      />
      <circle
        cx={size / 2}
        cy={size / 2}
        r={radius}
        fill="none"
        stroke="currentColor"
        strokeWidth={strokeWidth}
        strokeDasharray={circumference}
        strokeDashoffset={offset}
        strokeLinecap="round"
        transform={`rotate(-90 ${size / 2} ${size / 2})`}
        className={
          animated
            ? "transition-[stroke-dashoffset] duration-200 ease-ui-out motion-reduce:transition-none"
            : undefined
        }
      />
    </svg>
  )
}

export { ProgressRing, type ProgressRingProps }
