"use client"

import * as React from "react"
import { flushSync } from "react-dom"
import { useUIReducedMotion } from "@multica/ui/lib/reduced-motion"
import { cn } from "@multica/ui/lib/utils"

interface HighlightRect {
  x: number
  y: number
  width: number
  height: number
  destructive: boolean
}

const HIGHLIGHTED_SELECTOR = "[data-highlighted]"
const HOST_ATTR = "data-menu-highlight-host"

function findOwnedHighlighted(container: HTMLElement): HTMLElement | null {
  const items = container.querySelectorAll<HTMLElement>(HIGHLIGHTED_SELECTOR)
  for (const item of items) {
    if (item.closest(`[${HOST_ATTR}]`) === container) return item
  }
  return null
}

function measureHighlighted(
  container: HTMLElement,
  item: HTMLElement
): HighlightRect | null {
  const containerRect = container.getBoundingClientRect()
  const itemRect = item.getBoundingClientRect()
  if (itemRect.width === 0 || itemRect.height === 0) return null
  // Normalize out any active CSS scale on the popup (e.g. during 95% -> 100% enter).
  const scaleX =
    container.offsetWidth > 0 ? containerRect.width / container.offsetWidth : 1
  const scaleY =
    container.offsetHeight > 0 ? containerRect.height / container.offsetHeight : 1
  const sx = scaleX > 0.01 ? scaleX : 1
  const sy = scaleY > 0.01 ? scaleY : 1
  return {
    x: (itemRect.left - containerRect.left) / sx + container.scrollLeft,
    y: (itemRect.top - containerRect.top) / sy + container.scrollTop,
    width: itemRect.width / sx,
    height: itemRect.height / sy,
    destructive: item.getAttribute("data-variant") === "destructive",
  }
}

/** Ignores float noise from normalizing the popup's enter scale. */
function hasSameGeometry(a: HighlightRect, b: HighlightRect): boolean {
  return (
    Math.abs(a.x - b.x) < 0.5 &&
    Math.abs(a.y - b.y) < 0.5 &&
    Math.abs(a.width - b.width) < 0.5 &&
    Math.abs(a.height - b.height) < 0.5
  )
}

/**
 * Tracks Base UI's `[data-highlighted]` menu/select item inside its parent
 * container and glides a shared highlight pill smoothly between rows on hover
 * and keyboard navigation. Snaps to the first highlighted item before arming
 * transitions on the next animation frame so the pill never flies in from
 * (0, 0), and disables gliding under reduced motion. When the container or the
 * highlighted row resizes, the pill snaps to the new geometry: popups mount
 * before their anchor width is known, so the first measurement can be stale.
 *
 * Host containers should establish a stacking context (`relative isolate`) so
 * the `-z-10` pill paints above the container surface and strictly behind all
 * sibling rows, labels, and separators — even non-positioned (`static`) ones.
 */
function MenuHighlight() {
  const reducedMotion = useUIReducedMotion()
  const pillRef = React.useRef<HTMLSpanElement | null>(null)
  const [rect, setRect] = React.useState<HighlightRect | null>(null)
  const [visible, setVisible] = React.useState(false)
  const [gliding, setGliding] = React.useState(false)
  const armedRef = React.useRef(false)
  const armRafRef = React.useRef<number | null>(null)

  React.useLayoutEffect(() => {
    const container = pillRef.current?.parentElement ?? null
    if (!container || reducedMotion) {
      armedRef.current = false
      if (armRafRef.current !== null) cancelAnimationFrame(armRafRef.current)
      armRafRef.current = null
      setRect(null)
      setVisible(false)
      setGliding(false)
      container?.removeAttribute(HOST_ATTR)
      container?.removeAttribute("data-menu-gliding")
      return
    }

    container.setAttribute(HOST_ATTR, "")

    let shown: { item: HTMLElement; rect: HighlightRect } | null = null
    let observedItem: HTMLElement | null = null

    const sync = () => {
      const item = findOwnedHighlighted(container)
      if (item !== observedItem) {
        if (observedItem) resizeObserver.unobserve(observedItem)
        if (item) resizeObserver.observe(item)
        observedItem = item
      }
      const next = item && measureHighlighted(container, item)
      if (!item || !next) {
        shown = null
        setVisible(false)
        container.removeAttribute("data-menu-gliding")
        return
      }

      const sameRow = shown?.item === item
      const moved = !shown || !hasSameGeometry(shown.rect, next)
      if (sameRow && !moved && shown?.rect.destructive === next.destructive) return
      // The row did not change, only its layout did: follow it without a glide.
      const snap = sameRow && moved
      shown = { item, rect: next }

      container.setAttribute("data-menu-gliding", "")
      const commit = () => {
        setRect(next)
        setVisible(true)
        if (snap) setGliding(false)
      }
      // Commit a snap before paint. A batched update could land together with
      // the re-armed transition and glide to the new geometry instead.
      if (snap) flushSync(commit)
      else commit()

      if (snap || !armedRef.current) {
        armedRef.current = true
        // Arm CSS transitions one frame AFTER a snapped position commits so
        // the browser already has `transition-property` active before the next
        // highlight move, while the snap itself lands cleanly in place.
        if (armRafRef.current !== null) cancelAnimationFrame(armRafRef.current)
        armRafRef.current = requestAnimationFrame(() => {
          armRafRef.current = null
          setGliding(true)
        })
      }
    }

    // Both observers run the same check, so whichever fires first decides
    // between a snap and a glide, and the other finds nothing left to do.
    const resizeObserver = new ResizeObserver(sync)
    resizeObserver.observe(container)

    sync()

    const observer = new MutationObserver(sync)
    observer.observe(container, {
      subtree: true,
      attributes: true,
      attributeFilter: ["data-highlighted"],
      childList: true,
    })

    return () => {
      observer.disconnect()
      resizeObserver.disconnect()
      if (armRafRef.current !== null) cancelAnimationFrame(armRafRef.current)
      armRafRef.current = null
      armedRef.current = false
      container.removeAttribute(HOST_ATTR)
      container.removeAttribute("data-menu-gliding")
    }
  }, [reducedMotion])

  if (reducedMotion) return null

  return (
    <span
      ref={pillRef}
      aria-hidden="true"
      data-slot="menu-highlight"
      data-visible={visible ? "" : undefined}
      data-gliding={gliding ? "" : undefined}
      data-variant={rect?.destructive ? "destructive" : "default"}
      className={cn(
        "pointer-events-none absolute top-0 left-0 -z-10 rounded-menu-item motion-reduce:transition-none",
        visible ? "opacity-100" : "opacity-0",
        rect?.destructive
          ? "bg-destructive/10 dark:bg-destructive/20"
          : "bg-menu-item-hover",
        gliding &&
          "transition-[translate,width,height,background-color,opacity] duration-150 ease-ui-out"
      )}
      style={
        rect
          ? {
              translate: `${rect.x}px ${rect.y}px`,
              width: `${rect.width}px`,
              height: `${rect.height}px`,
            }
          : { width: 0, height: 0 }
      }
    />
  )
}

export { MenuHighlight }
