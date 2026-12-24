import * as React from "react"

const MOBILE_BREAKPOINT = 768
// Tailwind `md`. Below it the nav is a sheet and list/detail surfaces fold to
// one column. From here up to `lg` the nav stays a docked column but starts
// collapsed (see SIDEBAR_AUTO_COLLAPSE_QUERY), which leaves a foldable's inner
// screen or a tablet enough reading width for both panes.
const COMPACT_BREAKPOINT = 768
// Primary pointer is coarse (touchscreens: phones, foldables, tablets —
// including iPadOS and mobile browsers in desktop-site mode). Touchscreen
// laptops with a mouse or trackpad report `pointer: fine`, so they stay false.
const COARSE_POINTER_QUERY = "(pointer: coarse)"

function useIsBelow(breakpoint: number) {
  const [isBelow, setIsBelow] = React.useState<boolean | undefined>(undefined)

  React.useEffect(() => {
    if (typeof window.matchMedia !== "function") {
      setIsBelow(window.innerWidth < breakpoint)
      return
    }
    const mql = window.matchMedia(`(max-width: ${breakpoint - 1}px)`)
    const onChange = () => {
      setIsBelow(window.innerWidth < breakpoint)
    }
    mql.addEventListener("change", onChange)
    setIsBelow(window.innerWidth < breakpoint)
    return () => mql.removeEventListener("change", onChange)
  }, [breakpoint])

  return !!isBelow
}

function subscribeToMobileBreakpoint(onChange: () => void) {
  const mql = window.matchMedia(`(max-width: ${MOBILE_BREAKPOINT - 1}px)`)
  mql.addEventListener("change", onChange)
  return () => mql.removeEventListener("change", onChange)
}

/** Whether the viewport is below the mobile breakpoint, read during render on
 *  the client. `undefined` only while hydrating server HTML, so the first
 *  client render matches the server. Do not mount a desktop-only layout while
 *  it is `undefined`; `useIsMobile()` is `false` in that window. */
export function useMobileBreakpoint(): boolean | undefined {
  return React.useSyncExternalStore(
    subscribeToMobileBreakpoint,
    () => window.innerWidth < MOBILE_BREAKPOINT,
    () => undefined,
  )
}

function subscribeToCoarsePointer(onChange: () => void) {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return () => {}
  }
  const mql = window.matchMedia(COARSE_POINTER_QUERY)
  mql.addEventListener("change", onChange)
  return () => mql.removeEventListener("change", onChange)
}

/**
 * Whether the app is running inside the Electron Desktop renderer (which
 * exposes the preload `desktopAPI` bridge, or legacy `electron` global).
 * Always `false` during Web SSR and in regular/PWA browsers.
 */
export function isDesktopApp(): boolean {
  if (typeof window === "undefined") return false
  const w = window as unknown as { electron?: unknown; desktopAPI?: unknown }
  return Boolean(w.desktopAPI || w.electron)
}

/** Imperative viewport check matching `useIsMobile()`. SSR-safe (`false`). */
export function isMobileViewport(): boolean {
  if (typeof window === "undefined") return false
  return window.innerWidth < MOBILE_BREAKPOINT
}

/**
 * Imperative check for touch-primary devices (`(pointer: coarse)`). Covers
 * phones (portrait and landscape), foldables, tablets, and mobile browsers
 * requesting desktop websites without matching mouse/trackpad laptops.
 */
export function isCoarsePointer(): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return false
  }
  return window.matchMedia(COARSE_POINTER_QUERY).matches
}

/**
 * Imperative check for touch-primary **web** sessions (`(pointer: coarse)`
 * outside the Electron Desktop app). Always `false` in Desktop so touch-first
 * Windows tablets running the Desktop app keep desktop shell chrome and menu
 * shortcuts unchanged.
 */
export function isTouchWeb(): boolean {
  return !isDesktopApp() && isCoarsePointer()
}

/**
 * Reactive `(pointer: coarse)` check. Server snapshot is `false` so SSR
 * matches the default desktop markup; pair with CSS `pointer-coarse:*` rules
 * whenever first-paint layout must not shift during hydration.
 */
export function useIsCoarsePointer(): boolean {
  return React.useSyncExternalStore(
    subscribeToCoarsePointer,
    isCoarsePointer,
    () => false,
  )
}

/**
 * Reactive `isTouchWeb()` check. Server snapshot is `false` so Web SSR matches
 * the default desktop markup; pair with Web-only CSS `pointer-coarse:*` rules
 * so first paint never shifts on mobile web while Desktop keeps its chrome.
 */
export function useIsTouchWeb(): boolean {
  return React.useSyncExternalStore(
    subscribeToCoarsePointer,
    isTouchWeb,
    () => false,
  )
}

export function useIsMobile() {
  return useIsBelow(MOBILE_BREAKPOINT)
}

export function useIsCompact(breakpoint: number = COMPACT_BREAKPOINT) {
  return useIsBelow(breakpoint)
}
