"use client"

import { useLayoutEffect, useRef, type ComponentProps, type ReactNode } from "react"
import { animate } from "motion/react"

import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion"
import { useUIReducedMotion } from "@multica/ui/lib/reduced-motion"

type AnimatedHeightProps = {
  children: ReactNode
  className?: string
  contentClassName?: string
  duration?: number
} & Omit<ComponentProps<"div">, "children" | "className">

function readLayoutHeight(el: HTMLElement, entry?: ResizeObserverEntry): number {
  const borderBox = entry?.borderBoxSize?.[0]?.blockSize
  if (typeof borderBox === "number" && Number.isFinite(borderBox) && borderBox > 0) {
    return borderBox
  }
  return el.offsetHeight
}

/**
 * Smoothly eases container height as its contents grow or shrink (multi-step
 * dialogs, async banners, inline validation). Keeps `height: auto` on initial
 * mount and at rest so scale-in popovers/dialogs never mis-measure `"auto"` and
 * sub-pixel rounding never triggers phantom scrollbars on scrollable ancestors.
 * Clips only while resizing so focus rings stay whole at rest, and skips
 * animation under reduced motion.
 */
function AnimatedHeight({
  children,
  className,
  contentClassName,
  duration = UI_MOTION_DURATION.standard,
  ...props
}: AnimatedHeightProps) {
  const reduceMotion = useUIReducedMotion()
  const outerRef = useRef<HTMLDivElement>(null)
  const innerRef = useRef<HTMLDivElement>(null)
  const lastHeightRef = useRef<number | null>(null)
  const currentHeightRef = useRef<number | null>(null)
  const animRef = useRef<{ stop: () => void } | null>(null)

  useLayoutEffect(() => {
    const outer = outerRef.current
    const inner = innerRef.current
    if (reduceMotion || !outer || !inner || typeof ResizeObserver === "undefined") {
      if (outer) {
        outer.style.height = ""
        outer.style.overflow = ""
      }
      lastHeightRef.current = null
      currentHeightRef.current = null
      return
    }

    const observer = new ResizeObserver((entries) => {
      const next = readLayoutHeight(inner, entries[0])
      const prev = lastHeightRef.current
      if (prev === null) {
        // Initial mount observation: stay at `height: auto` with no spurious
        // height animation (especially important inside scale-in Popovers/Dialogs).
        lastHeightRef.current = next
        return
      }
      if (Math.abs(next - prev) < 0.5) {
        lastHeightRef.current = next
        return
      }

      const from = currentHeightRef.current ?? prev
      animRef.current?.stop()
      lastHeightRef.current = next
      currentHeightRef.current = from

      outer.style.overflow = "hidden"
      outer.style.height = `${from}px`

      const controls = animate(from, next, {
        duration,
        ease: UI_EASE_OUT,
        onUpdate: (latest) => {
          currentHeightRef.current = latest
          outer.style.height = `${latest}px`
        },
        onComplete: () => {
          if (animRef.current !== controls) return
          animRef.current = null
          currentHeightRef.current = null
          outer.style.height = ""
          outer.style.overflow = ""
        },
      })
      animRef.current = controls
    })

    observer.observe(inner)
    return () => {
      observer.disconnect()
      animRef.current?.stop()
      animRef.current = null
      currentHeightRef.current = null
      outer.style.height = ""
      outer.style.overflow = ""
    }
  }, [duration, reduceMotion])

  return (
    <div ref={outerRef} data-slot="animated-height" className={className} {...props}>
      <div ref={innerRef} className={contentClassName}>
        {children}
      </div>
    </div>
  )
}

export { AnimatedHeight, type AnimatedHeightProps }
