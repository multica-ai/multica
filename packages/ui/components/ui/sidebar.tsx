"use client"

import * as React from "react"
import { mergeProps } from "@base-ui/react/merge-props"
import { useRender } from "@base-ui/react/use-render"
import { cva, type VariantProps } from "class-variance-authority"
import { useTranslation } from "react-i18next"

import { useIsCompact } from "@multica/ui/hooks/use-mobile"
import { cn } from "@multica/ui/lib/utils"
import { IconButton } from "@multica/ui/components/common/icon-button"
import { Input } from "@multica/ui/components/ui/input"
import { Separator } from "@multica/ui/components/ui/separator"
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@multica/ui/components/ui/sheet"
import { Skeleton } from "@multica/ui/components/ui/skeleton"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip"
import { ICON_STROKE_WIDTH } from "@multica/ui/icons"

const SIDEBAR_WIDTH_DEFAULT = 280
const SIDEBAR_WIDTH_MIN = 200
const SIDEBAR_WIDTH_MAX = 320
const SIDEBAR_WIDTH_STORAGE_KEY = "sidebar_width"
// Until the person drags the edge, a theme picks the width (docs/theming.md).
// Keep the bounds and default in step with the three constants above.
const SIDEBAR_WIDTH_THEMED = "clamp(200px, var(--sidebar-panel-width, 280px), 320px)"
// List columns (Inbox, Chat) hold two-line rows with an avatar, so they get
// their own width instead of the nav's: one shared value is either too narrow
// for the rows or too wide for the nav's short labels.
const LIST_COLUMN_WIDTH_DEFAULT = 320
const LIST_COLUMN_WIDTH_MIN = 280
const LIST_COLUMN_WIDTH_MAX = 480
const LIST_COLUMN_WIDTH_STORAGE_KEY = "list_column_width"
// Docs tree column (Multica 1.0) keeps its own width so resizing it never
// resizes the outer left sidebar or Inbox/Chat list columns.
const DOCS_TREE_WIDTH_DEFAULT = 248
const DOCS_TREE_WIDTH_MIN = 200
const DOCS_TREE_WIDTH_MAX = 360
const DOCS_TREE_WIDTH_STORAGE_KEY = "docs_tree_width"
// Chat thread list column keeps its own width independent of Inbox.
const CHAT_LIST_WIDTH_STORAGE_KEY = "chat_list_width"
const SIDEBAR_WIDTH_MOBILE = "18rem"
const SIDEBAR_WIDTH_ICON = "3rem"
const SIDEBAR_DRAG_THRESHOLD = 2
// Tailwind `md`–`lg`: wide enough to keep a two-pane list/detail surface, too
// narrow to also spend the panel's width on the nav by default. The nav starts
// collapsed here and the header's trigger docks it back.
const SIDEBAR_AUTO_COLLAPSE_QUERY = "(min-width: 768px) and (max-width: 1023px)"

/**
 * Paints an element with whatever the sidebar wrapper is currently filled with.
 *
 * A descendant that has to lay down an opaque layer over the wrapper — rather
 * than over its own parent — must match the wrapper's fill exactly, and that
 * fill is conditional: `bg-sidebar` while an inset-variant sidebar is mounted,
 * the consumer's own background otherwise. Naming a token at the descendant
 * reproduces that condition in a second place, which then drifts (#6874). Use
 * this class instead: the wrapper publishes its fill as `--sidebar-wrapper-fill`
 * under the same `:has()` condition that paints it, so the two cannot disagree.
 *
 * Consumers that give the wrapper a background must declare the matching
 * non-inset half, e.g. `bg-app-shell [--sidebar-wrapper-fill:var(--app-shell)]`.
 */
const SIDEBAR_WRAPPER_FILL_CLASS = "bg-(--sidebar-wrapper-fill)"

function clampSidebarWidth(width: number) {
  return Math.max(SIDEBAR_WIDTH_MIN, Math.min(SIDEBAR_WIDTH_MAX, width))
}

function clampListColumnWidth(width: number) {
  return Math.max(LIST_COLUMN_WIDTH_MIN, Math.min(LIST_COLUMN_WIDTH_MAX, width))
}

function clampDocsTreeWidth(width: number) {
  return Math.max(DOCS_TREE_WIDTH_MIN, Math.min(DOCS_TREE_WIDTH_MAX, width))
}

function useStoredWidth(
  storageKey: string,
  defaultWidth: number,
  clamp: (width: number) => number
) {
  // The dashboard mounts after auth. Read once here so restoring a width
  // cannot trigger the same transition as dragging the divider.
  const [width, setWidth] = React.useState(() => {
    try {
      const raw = localStorage.getItem(storageKey)
      return raw && Number.isFinite(Number(raw)) ? clamp(Number(raw)) : null
    } catch {
      return null
    }
  })
  const commit = React.useCallback(
    (w: number) => {
      const clamped = clamp(w)
      setWidth(clamped)
      localStorage.setItem(storageKey, String(clamped))
    },
    [storageKey, clamp]
  )
  return [width ?? defaultWidth, commit, width !== null] as const
}

type SidebarContextProps = {
  state: "expanded" | "collapsed"
  open: boolean
  setOpen: (open: boolean) => void
  openMobile: boolean
  setOpenMobile: (open: boolean) => void
  /**
   * The sidebar is an overlay sheet rather than a column in the main flow.
   * True below the compact breakpoint (`md`).
   */
  isCompact: boolean
  toggleSidebar: () => void
  /**
   * The app shell keeps a `SidebarTrigger` of its own on screen, outside the
   * page chrome — the desktop window toolbar does, beside the traffic lights.
   *
   * Surfaces that would otherwise supply a fallback trigger read this and
   * supply nothing: the shell's own is always reachable, so a second one is
   * duplicate chrome rather than a way back to a nav that had none (MUL-6218).
   * It describes the shell, not the current viewport, so it does not track
   * whether that trigger happens to be mounted this render.
   */
  hasExternalTrigger: boolean
}

type SidebarResizeContextProps = {
  commitWidth: (width: number) => void
  commitListWidth: (width: number) => void
  commitDocsTreeWidth: (width: number) => void
  commitChatListWidth: (width: number) => void
}

const SidebarContext = React.createContext<SidebarContextProps | null>(null)
// Width previews are written directly to the layout shells and opt-in chrome
// consumers during drag. This context only exposes the one committed state
// transition on pointer-up.
const SidebarResizeContext = React.createContext<SidebarResizeContextProps | null>(null)

function useSidebar() {
  const context = React.use(SidebarContext)
  if (!context) {
    throw new Error("useSidebar must be used within a SidebarProvider.")
  }

  return context
}

function useSidebarSafe() {
  return React.use(SidebarContext)
}

function useSidebarResize() {
  const context = React.use(SidebarResizeContext)
  if (!context) {
    throw new Error("useSidebarResize must be used within a SidebarProvider.")
  }

  return context
}

function SidebarProvider({
  defaultOpen = true,
  open: openProp,
  onOpenChange: setOpenProp,
  hasExternalTrigger = false,
  compactBreakpoint,
  listColumnDefaultWidth = LIST_COLUMN_WIDTH_DEFAULT,
  className,
  style,
  children,
  ...props
}: React.ComponentProps<"div"> & {
  defaultOpen?: boolean
  open?: boolean
  onOpenChange?: (open: boolean) => void
  /**
   * Declare that this shell keeps its own always-reachable `SidebarTrigger`
   * outside the page chrome. See `SidebarContextProps.hasExternalTrigger`.
   *
   * Defaults to false, and the default is the safe one: a shell that forgets
   * to opt out shows one redundant icon, while a shell that has to opt in and
   * forgets leaves a collapsed nav with no way back.
   */
  hasExternalTrigger?: boolean
  /**
   * Optional viewport width (exclusive) below which the sidebar renders as a
   * compact overlay drawer. Defaults to the standard `md` (768px) breakpoint.
   */
  compactBreakpoint?: number
  /** List column width until the user drags it. */
  listColumnDefaultWidth?: number
}) {
  const isCompact = useIsCompact(compactBreakpoint)
  const [openMobile, setOpenMobile] = React.useState(false)

  const [width, commitWidth, widthStored] = useStoredWidth(
    SIDEBAR_WIDTH_STORAGE_KEY,
    SIDEBAR_WIDTH_DEFAULT,
    clampSidebarWidth
  )
  const [listWidth, commitListWidth] = useStoredWidth(
    LIST_COLUMN_WIDTH_STORAGE_KEY,
    listColumnDefaultWidth,
    clampListColumnWidth
  )
  const [docsTreeWidth, commitDocsTreeWidth] = useStoredWidth(
    DOCS_TREE_WIDTH_STORAGE_KEY,
    DOCS_TREE_WIDTH_DEFAULT,
    clampDocsTreeWidth
  )
  const [chatListWidth, commitChatListWidth] = useStoredWidth(
    CHAT_LIST_WIDTH_STORAGE_KEY,
    LIST_COLUMN_WIDTH_DEFAULT,
    clampListColumnWidth
  )

  // This is the internal state of the sidebar.
  // We use openProp and setOpenProp for control from outside the component.
  //
  // Deliberately not persisted. Upstream shadcn writes a `sidebar_state` cookie
  // here and seeds `defaultOpen` from it on the server; we dropped the write
  // because nothing ever read it, and restoring the pair would be a bug rather
  // than a feature: the auto-collapse below drives `setOpen(false)` from the
  // viewport, so persisting its result would carry a collapse the user never
  // asked for out of the `md`–`lg` band and into their next session on a wider
  // display. Persisting this needs a source that distinguishes a user toggle
  // from an automated one — not a cookie on this callback.
  const autoCollapseQuery =
    compactBreakpoint && compactBreakpoint > 768 && compactBreakpoint < 1024
      ? `(min-width: ${compactBreakpoint}px) and (max-width: 1023px)`
      : SIDEBAR_AUTO_COLLAPSE_QUERY
  // Park the original preference before the first paint as well as on
  // later crossings. Controlled callers still own their initial state.
  const [startCollapsed] = React.useState(() =>
    openProp === undefined && typeof window !== "undefined" &&
    window.matchMedia?.(autoCollapseQuery).matches
  )
  const parkedOpenRef = React.useRef<boolean | null>(startCollapsed ? defaultOpen : null)
  const [_open, _setOpen] = React.useState(startCollapsed ? false : defaultOpen)
  const open = openProp ?? _open
  const setOpen = React.useCallback(
    (value: boolean | ((value: boolean) => boolean)) => {
      const openState = typeof value === "function" ? value(open) : value
      if (setOpenProp) {
        setOpenProp(openState)
      } else {
        _setOpen(openState)
      }
    },
    [setOpenProp, open]
  )

  // Auto-collapse across the `md`–`lg` band. Only the two crossings are
  // automated: entering it parks the state we came in with and closes the nav,
  // leaving it restores that state. Anything the user does in between — most
  // of all re-opening the nav — is left alone until the next crossing.
  //
  // `setOpen`'s identity changes with `open`, so the listener reads both
  // through a ref instead of resubscribing on every toggle. The ref is seeded
  // at first render and refreshed after each commit — declared above the
  // listener so on mount it is already current when that effect first runs.
  const latest = React.useRef({ open, setOpen })
  React.useEffect(() => {
    latest.current = { open, setOpen }
  })
  React.useEffect(() => {
    const mql = window.matchMedia(autoCollapseQuery)
    const apply = (matches: boolean) => {
      if (matches) {
        if (parkedOpenRef.current !== null) return
        parkedOpenRef.current = latest.current.open
        latest.current.setOpen(false)
      } else if (parkedOpenRef.current !== null) {
        latest.current.setOpen(parkedOpenRef.current)
        parkedOpenRef.current = null
      }
    }
    apply(mql.matches)
    const onChange = (e: MediaQueryListEvent) => apply(e.matches)
    mql.addEventListener("change", onChange)
    return () => mql.removeEventListener("change", onChange)
  }, [autoCollapseQuery])

  // Helper to toggle the sidebar.
  const toggleSidebar = React.useCallback(() => {
    return isCompact ? setOpenMobile((open) => !open) : setOpen((open) => !open)
  }, [isCompact, setOpen, setOpenMobile])

  // We add a state so that we can do data-state="expanded" or "collapsed".
  // This makes it easier to style the sidebar with Tailwind classes.
  const state = open ? "expanded" : "collapsed"

  const contextValue = React.useMemo<SidebarContextProps>(
    () => ({
      state,
      open,
      setOpen,
      isCompact,
      openMobile,
      setOpenMobile,
      toggleSidebar,
      hasExternalTrigger,
    }),
    [
      state,
      open,
      setOpen,
      isCompact,
      openMobile,
      setOpenMobile,
      toggleSidebar,
      hasExternalTrigger,
    ]
  )
  const resizeContextValue = React.useMemo<SidebarResizeContextProps>(
    () => ({
      commitWidth,
      commitListWidth,
      commitDocsTreeWidth,
      commitChatListWidth,
    }),
    [commitWidth, commitListWidth, commitDocsTreeWidth, commitChatListWidth]
  )

  return (
    <SidebarContext.Provider value={contextValue}>
      <SidebarResizeContext.Provider value={resizeContextValue}>
        <div
          data-slot="sidebar-wrapper"
          style={
            {
              "--sidebar-width": widthStored ? `${width}px` : SIDEBAR_WIDTH_THEMED,
              "--list-column-width": `${listWidth}px`,
              "--docs-tree-width": `${docsTreeWidth}px`,
              "--chat-list-width": `${chatListWidth}px`,
              "--sidebar-width-icon": SIDEBAR_WIDTH_ICON,
              ...style,
            } as React.CSSProperties
          }
          className={cn(
            "group/sidebar-wrapper flex min-h-svh w-full",
            // Both halves of the inset branch carry the identical :has()
            // condition, so SIDEBAR_WRAPPER_FILL_CLASS can never name a colour
            // this element is not actually painted with. The non-inset fill is
            // the consumer's (this component paints nothing then), so the
            // consumer declares that half of the variable next to its own
            // background class.
            "has-data-[variant=inset]:bg-sidebar has-data-[variant=inset]:[--sidebar-wrapper-fill:var(--sidebar)]",
            className
          )}
          {...props}
        >
          {children}
        </div>
      </SidebarResizeContext.Provider>
    </SidebarContext.Provider>
  )
}

function Sidebar({
  side = "left",
  variant = "sidebar",
  collapsible = "offcanvas",
  className,
  children,
  dir,
  ...props
}: React.ComponentProps<"div"> & {
  side?: "left" | "right"
  variant?: "sidebar" | "floating" | "inset"
  collapsible?: "offcanvas" | "icon" | "none"
}) {
  const { isCompact, state, openMobile, setOpenMobile } = useSidebar()

  if (collapsible === "none") {
    return (
      <div
        data-slot="sidebar"
        className={cn(
          "flex h-full w-(--sidebar-width) flex-col bg-sidebar text-sidebar-foreground",
          className
        )}
        {...props}
      >
        {children}
      </div>
    )
  }

  if (isCompact) {
    return (
      <Sheet open={openMobile} onOpenChange={setOpenMobile} {...props}>
        <SheetContent
          dir={dir}
          data-sidebar="sidebar"
          data-slot="sidebar"
          data-mobile="true"
          className="w-(--sidebar-width) bg-sidebar p-0 text-sidebar-foreground [&>button]:hidden"
          style={
            {
              "--sidebar-width": SIDEBAR_WIDTH_MOBILE,
            } as React.CSSProperties
          }
          side={side}
        >
          <SheetHeader className="sr-only">
            <SheetTitle>Sidebar</SheetTitle>
            <SheetDescription>Displays the mobile sidebar.</SheetDescription>
          </SheetHeader>
          {/*
            On a short screen (phone landscape, a foldable's outer display) a
            pinned header and footer leave the nav list only a few rows, so
            the whole sheet scrolls as one column instead.
          */}
          <div className="flex h-full w-full flex-col [@media(max-height:640px)]:overflow-y-auto [@media(max-height:640px)]:[&>[data-slot=sidebar-content]]:flex-none">
            {children}
          </div>
        </SheetContent>
      </Sheet>
    )
  }

  // `md`: this CSS gate has to agree with the `useIsCompact()` gate that
  // chose the in-flow branch over the sheet above. While they disagreed,
  // every load between the two breakpoints painted a 256px sidebar for one
  // frame before the hook resolved and collapsed it into a sheet.
  return (
    <div
      className="group peer hidden text-sidebar-foreground md:block"
      data-state={state}
      data-collapsible={state === "collapsed" ? collapsible : ""}
      data-variant={variant}
      data-side={side}
      data-slot="sidebar"
    >
      {/* This is what handles the sidebar gap on desktop */}
      <div
        data-slot="sidebar-gap"
        className={cn(
          "relative w-(--sidebar-width) bg-transparent transition-[width] duration-200 ease-ui-out motion-reduce:transition-none",
          "group-data-[collapsible=offcanvas]:w-0",
          "group-data-[side=right]:rotate-180",
          variant === "floating" || variant === "inset"
            ? "group-data-[collapsible=icon]:w-[calc(var(--sidebar-width-icon)+(--spacing(4)))]"
            : "group-data-[collapsible=icon]:w-(--sidebar-width-icon)"
        )}
      />
      <div
        data-slot="sidebar-container"
        data-side={side}
        className={cn(
          "fixed inset-y-0 z-10 hidden h-svh w-(--sidebar-width) transition-[left,right,width] duration-200 ease-ui-out motion-reduce:transition-none md:flex",
          "data-[side=left]:left-0 data-[side=left]:group-data-[collapsible=offcanvas]:left-[calc(var(--sidebar-width)*-1)] data-[side=right]:right-0 data-[side=right]:group-data-[collapsible=offcanvas]:right-[calc(var(--sidebar-width)*-1)]",
          // Adjust the padding for floating and inset variants.
          variant === "floating" || variant === "inset"
            ? "p-2 group-data-[collapsible=icon]:w-[calc(var(--sidebar-width-icon)+(--spacing(4))+2px)]"
            : "group-data-[collapsible=icon]:w-(--sidebar-width-icon) group-data-[side=left]:border-r group-data-[side=right]:border-l",
          className
        )}
        {...props}
      >
        <div
          data-sidebar="sidebar"
          data-slot="sidebar-inner"
          className="flex size-full flex-col bg-sidebar group-data-[variant=floating]:rounded-lg group-data-[variant=floating]:shadow-surface group-data-[variant=floating]:ring-1 group-data-[variant=floating]:ring-sidebar-border"
        >
          {children}
        </div>
      </div>
    </div>
  )
}

function SidebarToggleIcon({
  open,
  side = "left",
  className,
}: {
  open: boolean
  side?: "left" | "right"
  className?: string
}) {
  const isRight = side === "right"
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={ICON_STROKE_WIDTH + 0.05}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={cn("size-4", className)}
    >
      {/* Outer squircle frame matching Multica's PanelLeft / PanelRight geometry */}
      <path d="M2.75 9.5 C2.75 6.5 2.75 5.26 3.63 4.38 C4.51 3.5 5.75 3.5 8.75 3.5 L15.25 3.5 C18.25 3.5 19.49 3.5 20.37 4.38 C21.25 5.26 21.25 6.5 21.25 9.5 L21.25 14.5 C21.25 17.5 21.25 18.74 20.37 19.62 C19.49 20.5 18.25 20.5 15.25 20.5 L8.75 20.5 C5.75 20.5 4.51 20.5 3.63 19.62 C2.75 18.74 2.75 17.5 2.75 14.5 Z" />
      {/* Permanent slim rail bar (resting silhouette when collapsed) */}
      <rect
        x={isRight ? 16.75 : 5.5}
        y="6.25"
        width="1.75"
        height="11.5"
        rx="0.875"
        fill="currentColor"
        stroke="none"
      />
      {/* Seamless width extension that expands into a solid sidebar block when open */}
      <rect
        x={isRight ? 14 : 6.25}
        y="6.25"
        width="3.75"
        height="11.5"
        rx="0.9"
        fill="currentColor"
        stroke="none"
        className={cn(
          isRight ? "origin-[17.75px_12px]" : "origin-[6.25px_12px]",
          "transition-[scale,opacity] duration-200 ease-ui-out motion-reduce:transition-none",
          open ? "scale-x-100 opacity-100" : "scale-x-0 opacity-0",
        )}
      />
    </svg>
  )
}

function SidebarTrigger({
  className,
  onClick,
  shortcut,
  ...props
}: Omit<React.ComponentProps<typeof IconButton>, "label">) {
  const { open, openMobile, isCompact, toggleSidebar } = useSidebar()
  const { t } = useTranslation("ui")
  const isOpen = isCompact ? openMobile : open

  return (
    <IconButton
      data-sidebar="trigger"
      data-sidebar-open={isOpen ? "true" : "false"}
      label={t(($) => $.toggle_sidebar)}
      shortcut={shortcut}
      tooltipSide="bottom"
      className={cn(className)}
      onClick={(event) => {
        onClick?.(event)
        // A host that routes the toggle elsewhere prevents the default.
        if (!event.defaultPrevented) toggleSidebar()
      }}
      {...props}
    >
      <SidebarToggleIcon open={isOpen} />
    </IconButton>
  )
}

function SidebarRail({ className, ...props }: React.ComponentProps<"button">) {
  const { toggleSidebar } = useSidebar()
  const { commitWidth } = useSidebarResize()
  const { t } = useTranslation("ui")
  const toggleLabel = t(($) => $.toggle_sidebar)
  const didDragRef = React.useRef(false)
  const dragRef = React.useRef<{
    pointerId: number
    startX: number
    startWidth: number
    latestWidth: number
    direction: 1 | -1
    wrapperEl: HTMLElement
    gapEl: HTMLElement
    containerEl: HTMLElement
    liveWidthConsumers: HTMLElement[]
  } | null>(null)
  const cancelActiveDragRef = React.useRef<(() => void) | null>(null)

  React.useEffect(() => () => cancelActiveDragRef.current?.(), [])

  const onPointerDown = React.useCallback(
    (e: React.PointerEvent<HTMLButtonElement>) => {
      if (e.button !== 0 || e.isPrimary === false) return
      e.preventDefault()
      cancelActiveDragRef.current?.()
      didDragRef.current = false
      const railEl = e.currentTarget
      const sidebarEl = railEl.closest<HTMLElement>("[data-slot='sidebar']")
      const wrapperEl = railEl.closest<HTMLElement>("[data-slot='sidebar-wrapper']")
      const gapEl = sidebarEl?.querySelector<HTMLElement>("[data-slot='sidebar-gap']")
      const containerEl = sidebarEl?.querySelector<HTMLElement>("[data-slot='sidebar-container']")
      if (!sidebarEl || !wrapperEl || !gapEl || !containerEl) return
      const liveWidthConsumers = Array.from(
        wrapperEl.querySelectorAll<HTMLElement>("[data-sidebar-resize-consumer]")
      )

      const startWidth = clampSidebarWidth(containerEl.getBoundingClientRect().width)
      dragRef.current = {
        pointerId: e.pointerId,
        startX: e.clientX,
        startWidth,
        latestWidth: startWidth,
        direction: sidebarEl.dataset.side === "right" ? -1 : 1,
        wrapperEl,
        gapEl,
        containerEl,
        liveWidthConsumers,
      }

      wrapperEl.setAttribute("data-sidebar-resizing", "true")
      document.documentElement.setAttribute("data-sidebar-resizing", "true")

      let finished = false
      const finishDrag = (mode: "commit" | "cancel") => {
        if (finished) return
        finished = true

        document.removeEventListener("pointermove", onPointerMove)
        document.removeEventListener("pointerup", onPointerUp)
        document.removeEventListener("pointercancel", onPointerCancel)
        window.removeEventListener("blur", onWindowBlur)
        railEl.removeEventListener("lostpointercapture", onLostPointerCapture)

        const drag = dragRef.current
        if (drag) {
          if (mode === "commit" && didDragRef.current) {
            drag.wrapperEl.style.setProperty(
              "--sidebar-width",
              `${drag.latestWidth}px`
            )
            commitWidth(drag.latestWidth)
          }
          drag.gapEl.style.removeProperty("width")
          drag.containerEl.style.removeProperty("width")
          for (const consumer of drag.liveWidthConsumers) {
            consumer.style.removeProperty("--sidebar-live-width")
          }
          drag.wrapperEl.removeAttribute("data-sidebar-resizing")
        }

        dragRef.current = null
        cancelActiveDragRef.current = null
        document.documentElement.removeAttribute("data-sidebar-resizing")

        if (railEl.hasPointerCapture?.(e.pointerId)) {
          railEl.releasePointerCapture?.(e.pointerId)
        }
      }

      const onPointerMove = (event: PointerEvent) => {
        const drag = dragRef.current
        if (!drag || event.pointerId !== drag.pointerId) return

        const delta = (event.clientX - drag.startX) * drag.direction
        if (!didDragRef.current && Math.abs(delta) < SIDEBAR_DRAG_THRESHOLD) {
          return
        }

        didDragRef.current = true
        const nextWidth = clampSidebarWidth(drag.startWidth + delta)
        if (nextWidth === drag.latestWidth) return

        drag.latestWidth = nextWidth
        // Direct writes let the browser coalesce layout at paint time without
        // a React commit or an inherited custom-property invalidation on the
        // whole app tree. Optional chrome consumers receive the same preview
        // through a local custom property.
        drag.gapEl.style.width = `${nextWidth}px`
        drag.containerEl.style.width = `${nextWidth}px`
        for (const consumer of drag.liveWidthConsumers) {
          consumer.style.setProperty("--sidebar-live-width", `${nextWidth}px`)
        }
      }
      const onPointerUp = (event: PointerEvent) => {
        if (event.pointerId === e.pointerId) finishDrag("commit")
      }
      const onPointerCancel = (event: PointerEvent) => {
        if (event.pointerId === e.pointerId) finishDrag("cancel")
      }
      const onLostPointerCapture = (event: PointerEvent) => {
        if (event.pointerId === e.pointerId) finishDrag("cancel")
      }
      const onWindowBlur = () => finishDrag("cancel")

      document.addEventListener("pointermove", onPointerMove)
      document.addEventListener("pointerup", onPointerUp)
      document.addEventListener("pointercancel", onPointerCancel)
      window.addEventListener("blur", onWindowBlur)
      railEl.addEventListener("lostpointercapture", onLostPointerCapture)
      cancelActiveDragRef.current = () => finishDrag("cancel")
      railEl.setPointerCapture?.(e.pointerId)
    },
    [commitWidth]
  )

  const handleClick = React.useCallback(() => {
    if (!didDragRef.current) toggleSidebar()
  }, [toggleSidebar])

  return (
    <button
      type="button"
      data-sidebar="rail"
      data-slot="sidebar-rail"
      aria-label={toggleLabel}
      tabIndex={-1}
      onClick={handleClick}
      onPointerDown={onPointerDown}
      title={toggleLabel}
      className={cn(
        "absolute inset-y-0 z-20 hidden w-4 touch-none cursor-ew-resize transition-[translate,background-color] ease-linear group-data-[side=left]:-right-4 group-data-[side=right]:left-0 after:absolute after:inset-y-0 after:start-1/2 after:w-[2px] hover:after:bg-sidebar-border sm:flex ltr:-translate-x-1/2 rtl:-translate-x-1/2",
        "group-data-[collapsible=offcanvas]:translate-x-0 group-data-[collapsible=offcanvas]:after:left-full hover:group-data-[collapsible=offcanvas]:bg-sidebar",
        "[[data-side=left][data-collapsible=offcanvas]_&]:-right-2",
        "[[data-side=right][data-collapsible=offcanvas]_&]:-left-2",
        className
      )}
      {...props}
    />
  )
}

function SidebarInset({ className, ...props }: React.ComponentProps<"main">) {
  return (
    <main
      data-slot="sidebar-inset"
      className={cn(
        "relative flex w-full flex-1 flex-col bg-page-canvas md:peer-data-[variant=inset]:m-2 md:peer-data-[variant=inset]:ml-0 md:peer-data-[variant=inset]:rounded-xl md:peer-data-[variant=inset]:ring-1 md:peer-data-[variant=inset]:ring-surface-border md:peer-data-[variant=inset]:shadow-surface md:peer-data-[variant=inset]:peer-data-[state=collapsed]:ml-2",
        className
      )}
      {...props}
    />
  )
}

function SidebarInput({
  className,
  ...props
}: React.ComponentProps<typeof Input>) {
  return (
    <Input
      data-slot="sidebar-input"
      data-sidebar="input"
      className={cn("h-8 w-full bg-background shadow-none", className)}
      {...props}
    />
  )
}

function SidebarHeader({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="sidebar-header"
      data-sidebar="header"
      className={cn("flex flex-col gap-2 p-2", className)}
      {...props}
    />
  )
}

function SidebarFooter({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="sidebar-footer"
      data-sidebar="footer"
      className={cn("flex flex-col gap-2 p-2", className)}
      {...props}
    />
  )
}

function SidebarSeparator({
  className,
  ...props
}: React.ComponentProps<typeof Separator>) {
  return (
    <Separator
      data-slot="sidebar-separator"
      data-sidebar="separator"
      className={cn("mx-2 w-auto bg-sidebar-border", className)}
      {...props}
    />
  )
}

function SidebarContent({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="sidebar-content"
      data-sidebar="content"
      className={cn(
        "no-scrollbar flex min-h-0 flex-1 flex-col gap-0 overflow-auto group-data-[collapsible=icon]:overflow-hidden",
        className
      )}
      {...props}
    />
  )
}

function SidebarGroup({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="sidebar-group"
      data-sidebar="group"
      className={cn("relative flex w-full min-w-0 flex-col p-2", className)}
      {...props}
    />
  )
}

function SidebarGroupLabel({
  className,
  render,
  ...props
}: useRender.ComponentProps<"div"> & React.ComponentProps<"div">) {
  return useRender({
    defaultTagName: "div",
    props: mergeProps<"div">(
      {
        className: cn(
          "flex h-8 shrink-0 items-center rounded-md px-2 text-caption text-muted-foreground ring-sidebar-ring outline-hidden transition-[margin,opacity] duration-200 ease-linear group-data-[collapsible=icon]:-mt-8 group-data-[collapsible=icon]:opacity-0 focus-visible:ring-2 [&>svg]:size-4 [&>svg]:shrink-0",
          className
        ),
      },
      props
    ),
    render,
    state: {
      slot: "sidebar-group-label",
      sidebar: "group-label",
    },
  })
}

function SidebarGroupAction({
  className,
  render,
  ...props
}: useRender.ComponentProps<"button"> & React.ComponentProps<"button">) {
  return useRender({
    defaultTagName: "button",
    props: mergeProps<"button">(
      {
        className: cn(
          "absolute top-3.5 right-3 flex aspect-square w-5 items-center justify-center rounded-md p-0 text-sidebar-foreground ring-sidebar-ring outline-hidden transition-transform group-data-[collapsible=icon]:hidden after:absolute after:-inset-2 hover:bg-sidebar-accent hover:text-sidebar-accent-foreground focus-visible:ring-2 md:after:hidden [&>svg]:size-4 [&>svg]:shrink-0",
          className
        ),
      },
      props
    ),
    render,
    state: {
      slot: "sidebar-group-action",
      sidebar: "group-action",
    },
  })
}

function SidebarGroupContent({
  className,
  ...props
}: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="sidebar-group-content"
      data-sidebar="group-content"
      className={cn("w-full text-body", className)}
      {...props}
    />
  )
}

function SidebarMenu({ className, ...props }: React.ComponentProps<"ul">) {
  return (
    <ul
      data-slot="sidebar-menu"
      data-sidebar="menu"
      className={cn("flex w-full min-w-0 flex-col gap-0", className)}
      {...props}
    />
  )
}

function SidebarMenuItem({ className, ...props }: React.ComponentProps<"li">) {
  return (
    <li
      data-slot="sidebar-menu-item"
      data-sidebar="menu-item"
      className={cn("group/menu-item relative", className)}
      {...props}
    />
  )
}

const sidebarMenuButtonVariants = cva(
  "peer/menu-button group/menu-button flex w-full items-center gap-2 overflow-hidden rounded-md p-2 text-left text-body ring-sidebar-ring outline-hidden transition-[width,height,padding] group-has-data-[sidebar=menu-action]/menu-item:pr-8 group-data-[collapsible=icon]:size-8! group-data-[collapsible=icon]:p-2! hover:bg-sidebar-accent hover:text-sidebar-accent-foreground focus-visible:ring-2 active:bg-sidebar-accent active:text-sidebar-accent-foreground disabled:pointer-events-none disabled:opacity-50 aria-disabled:pointer-events-none aria-disabled:opacity-50 data-open:hover:bg-sidebar-accent data-open:hover:text-sidebar-accent-foreground data-active:bg-sidebar-accent data-active:font-medium data-active:text-sidebar-accent-foreground data-active:hover:bg-sidebar-accent data-active:[&_svg_.icon-body]:fill-current [&_svg]:size-4.5 [&_svg]:shrink-0 [&>span:last-child]:truncate",
  {
    variants: {
      variant: {
        default: "hover:bg-sidebar-accent hover:text-sidebar-accent-foreground",
        outline:
          "bg-background shadow-[0_0_0_1px_var(--color-sidebar-border)] hover:bg-sidebar-accent hover:text-sidebar-accent-foreground hover:shadow-[0_0_0_1px_var(--color-sidebar-accent)]",
      },
      size: {
        default: "h-[34px] text-body",
        sm: "h-7 text-caption",
        lg: "h-12 text-body group-data-[collapsible=icon]:p-0!",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  }
)

function SidebarMenuButton({
  render,
  isActive = false,
  variant = "default",
  size = "default",
  tooltip,
  className,
  ...props
}: useRender.ComponentProps<"button"> &
  React.ComponentProps<"button"> & {
    isActive?: boolean
    tooltip?: string | React.ComponentProps<typeof TooltipContent>
  } & VariantProps<typeof sidebarMenuButtonVariants>) {
  const { isCompact, state } = useSidebar()
  const comp = useRender({
    defaultTagName: "button",
    props: mergeProps<"button">(
      {
        className: cn(sidebarMenuButtonVariants({ variant, size }), className),
      },
      props
    ),
    render: !tooltip ? render : <TooltipTrigger render={render} />,
    state: {
      slot: "sidebar-menu-button",
      sidebar: "menu-button",
      size,
      active: isActive,
    },
  })

  if (!tooltip) {
    return comp
  }

  if (typeof tooltip === "string") {
    tooltip = {
      children: tooltip,
    }
  }

  return (
    <Tooltip>
      {comp}
      <TooltipContent
        side="right"
        align="center"
        hidden={state !== "collapsed" || isCompact}
        {...tooltip}
      />
    </Tooltip>
  )
}

function SidebarMenuAction({
  className,
  render,
  showOnHover = false,
  ...props
}: useRender.ComponentProps<"button"> &
  React.ComponentProps<"button"> & {
    showOnHover?: boolean
  }) {
  return useRender({
    defaultTagName: "button",
    props: mergeProps<"button">(
      {
        className: cn(
          "absolute top-1.5 right-1 flex aspect-square w-5 items-center justify-center rounded-md p-0 text-sidebar-foreground ring-sidebar-ring outline-hidden transition-transform group-data-[collapsible=icon]:hidden peer-hover/menu-button:text-sidebar-accent-foreground peer-data-[size=default]/menu-button:top-1.5 peer-data-[size=lg]/menu-button:top-2.5 peer-data-[size=sm]/menu-button:top-1 after:absolute after:-inset-2 hover:bg-sidebar-accent hover:text-sidebar-accent-foreground focus-visible:ring-2 md:after:hidden [&>svg]:size-4 [&>svg]:shrink-0",
          showOnHover &&
            "group-focus-within/menu-item:opacity-100 group-hover/menu-item:opacity-100 peer-data-active/menu-button:text-sidebar-accent-foreground aria-expanded:opacity-100 md:opacity-0",
          className
        ),
      },
      props
    ),
    render,
    state: {
      slot: "sidebar-menu-action",
      sidebar: "menu-action",
    },
  })
}

function SidebarMenuBadge({
  className,
  ...props
}: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="sidebar-menu-badge"
      data-sidebar="menu-badge"
      className={cn(
        "pointer-events-none absolute right-1 flex h-5 min-w-5 items-center justify-center rounded-md px-1 text-caption font-medium text-sidebar-foreground tabular-nums select-none group-data-[collapsible=icon]:hidden peer-hover/menu-button:text-sidebar-accent-foreground peer-data-[size=default]/menu-button:top-1.5 peer-data-[size=lg]/menu-button:top-2.5 peer-data-[size=sm]/menu-button:top-1 peer-data-active/menu-button:text-sidebar-accent-foreground",
        className
      )}
      {...props}
    />
  )
}

function SidebarMenuSkeleton({
  className,
  showIcon = false,
  ...props
}: React.ComponentProps<"div"> & {
  showIcon?: boolean
}) {
  // Random width between 50 to 90%.
  const [width] = React.useState(() => {
    return `${Math.floor(Math.random() * 40) + 50}%`
  })

  return (
    <div
      data-slot="sidebar-menu-skeleton"
      data-sidebar="menu-skeleton"
      className={cn("flex h-8 items-center gap-2 rounded-md px-2", className)}
      {...props}
    >
      {showIcon && (
        <Skeleton
          className="size-4 rounded-md"
          data-sidebar="menu-skeleton-icon"
        />
      )}
      <Skeleton
        className="h-4 max-w-(--skeleton-width) flex-1"
        data-sidebar="menu-skeleton-text"
        style={
          {
            "--skeleton-width": width,
          } as React.CSSProperties
        }
      />
    </div>
  )
}

function SidebarMenuSub({ className, ...props }: React.ComponentProps<"ul">) {
  return (
    <ul
      data-slot="sidebar-menu-sub"
      data-sidebar="menu-sub"
      className={cn(
        "mx-3.5 flex min-w-0 translate-x-px flex-col gap-1 border-l border-sidebar-border px-2.5 py-0.5 group-data-[collapsible=icon]:hidden",
        className
      )}
      {...props}
    />
  )
}

function SidebarMenuSubItem({
  className,
  ...props
}: React.ComponentProps<"li">) {
  return (
    <li
      data-slot="sidebar-menu-sub-item"
      data-sidebar="menu-sub-item"
      className={cn("group/menu-sub-item relative", className)}
      {...props}
    />
  )
}

function SidebarMenuSubButton({
  render,
  size = "md",
  isActive = false,
  className,
  ...props
}: useRender.ComponentProps<"a"> &
  React.ComponentProps<"a"> & {
    size?: "sm" | "md"
    isActive?: boolean
  }) {
  return useRender({
    defaultTagName: "a",
    props: mergeProps<"a">(
      {
        className: cn(
          "flex h-7 min-w-0 -translate-x-px items-center gap-2 overflow-hidden rounded-md px-2 text-sidebar-foreground ring-sidebar-ring outline-hidden group-data-[collapsible=icon]:hidden hover:bg-sidebar-accent hover:text-sidebar-accent-foreground focus-visible:ring-2 active:bg-sidebar-accent active:text-sidebar-accent-foreground disabled:pointer-events-none disabled:opacity-50 aria-disabled:pointer-events-none aria-disabled:opacity-50 data-[size=md]:text-body data-[size=sm]:text-caption data-active:bg-sidebar-accent data-active:text-sidebar-accent-foreground data-active:hover:bg-sidebar-accent [&>span:last-child]:truncate [&>svg]:size-4.5 [&>svg]:shrink-0 [&>svg]:text-sidebar-accent-foreground",
          className
        ),
      },
      props
    ),
    render,
    state: {
      slot: "sidebar-menu-sub-button",
      sidebar: "menu-sub-button",
      size,
      active: isActive,
    },
  })
}

export {
  SIDEBAR_WRAPPER_FILL_CLASS,
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupAction,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarInput,
  SidebarInset,
  SidebarMenu,
  SidebarMenuAction,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSkeleton,
  SidebarMenuSub,
  SidebarMenuSubButton,
  SidebarMenuSubItem,
  SidebarProvider,
  SidebarRail,
  SidebarSeparator,
  SidebarToggleIcon,
  SidebarTrigger,
  clampDocsTreeWidth,
  clampListColumnWidth,
  clampSidebarWidth,
  useSidebar,
  useSidebarResize,
  useSidebarSafe,
}
