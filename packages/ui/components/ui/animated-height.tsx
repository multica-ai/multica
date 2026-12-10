"use client"

import { useLayoutEffect, useRef, useState, type ComponentProps, type ReactNode } from "react"
import { motion } from "motion/react"

import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion"
import { useUIReducedMotion } from "@multica/ui/lib/reduced-motion"
import { cn } from "@multica/ui/lib/utils"

type AnimatedHeightProps = {
  children: ReactNode
  className?: string
  contentClassName?: string
  duration?: number
} & Omit<ComponentProps<"div">, "children" | "className">

/**
 * Smoothly eases container height as its contents grow or shrink (multi-step
 * dialogs, async banners, inline validation). Clips only while resizing so
 * focus rings stay whole at rest, and skips animation under reduced motion.
 */
function AnimatedHeight({
  children,
  className,
  contentClassName,
  duration = UI_MOTION_DURATION.standard,
  ...props
}: AnimatedHeightProps) {
  const reduceMotion = useUIReducedMotion()
  const innerRef = useRef<HTMLDivElement>(null)
  const [height, setHeight] = useState<number | "auto">("auto")
  const [resizing, setResizing] = useState(false)

  useLayoutEffect(() => {
    if (reduceMotion) return
    const inner = innerRef.current
    if (!inner || typeof ResizeObserver === "undefined") return
    const observer = new ResizeObserver(() => setHeight(inner.offsetHeight))
    observer.observe(inner)
    return () => observer.disconnect()
  }, [reduceMotion])

  if (reduceMotion) {
    return (
      <div data-slot="animated-height" className={className} {...props}>
        <div className={contentClassName}>{children}</div>
      </div>
    )
  }

  return (
    <motion.div
      data-slot="animated-height"
      initial={false}
      animate={{ height }}
      transition={{ duration, ease: UI_EASE_OUT }}
      onAnimationStart={() => setResizing(true)}
      onAnimationComplete={() => setResizing(false)}
      className={cn(resizing && "overflow-hidden", className)}
      {...(props as Record<string, unknown>)}
    >
      <div ref={innerRef} className={contentClassName}>
        {children}
      </div>
    </motion.div>
  )
}

export { AnimatedHeight, type AnimatedHeightProps }
