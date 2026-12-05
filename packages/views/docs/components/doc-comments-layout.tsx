"use client";

import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { usePanelRef } from "react-resizable-panels";
import { useAuthStore } from "@multica/core/auth";
import { useReducedMotion } from "@multica/core/appearance";
import {
  DOC_COMMENTS_MIN_WIDTH, DOC_COMMENTS_MAX_WIDTH,
  readDocCommentsWidth, writeDocCommentsWidth,
} from "@multica/core/docs";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@multica/ui/components/ui/resizable";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";

// Leave a usable reading column (including its horizontal padding) beside
// the minimum comment panel. Below that, comments overlay the document.
const MIN_DOCUMENT_WIDTH = 480;
const RESIZE_RAIL_WIDTH = 4;

export function DocCommentsLayout({ open, comments, children }: {
  open: boolean;
  comments: ReactNode;
  children: ReactNode;
}) {
  const { t } = useT("docs");
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const [preference, setPreference] = useState(() => ({ userId, width: readDocCommentsWidth(userId) }));
  if (preference.userId !== userId) {
    setPreference({ userId, width: readDocCommentsWidth(userId) });
  }
  const [container, setContainer] = useState<HTMLDivElement | null>(null);
  const [available, setAvailable] = useState(0);
  const panel = usePanelRef();
  const pointerResize = useRef<{ pointerId: number; size: number; available: number } | null>(null);
  const activePointer = useRef<{ pointerId: number; pointerType: string; separator: Element } | null>(null);
  const pointerDown = useRef<PointerEvent | null>(null);
  const [dragging, setDragging] = useState(false);
  const keyboardResize = useRef<number | null>(null);
  const reduceMotion = useReducedMotion();

  useLayoutEffect(() => {
    if (!container) return;
    const measure = () => setAvailable(container.clientWidth);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(container);
    return () => observer.disconnect();
  }, [container]);

  const inline = available >= MIN_DOCUMENT_WIDTH + DOC_COMMENTS_MIN_WIDTH + RESIZE_RAIL_WIDTH;
  const maximum = inline ? Math.min(DOC_COMMENTS_MAX_WIDTH, available - MIN_DOCUMENT_WIDTH - RESIZE_RAIL_WIDTH) : 0;
  const width = inline ? Math.min(preference.width, maximum) : Math.min(preference.width, available || preference.width);
  // Do not re-register the primitive's panels while its document-level drag
  // still refers to them. Apply an overlay/closed constraint after release.
  const constrained = dragging || (inline && open);
  const previousMaximum = useRef(maximum);
  useLayoutEffect(() => {
    if (dragging) return;
    // Viewport changes and open/close only change the displayed layout.
    // They must never overwrite a wider saved preference.
    const resize = () => {
      panel.current?.resize(inline && open ? `${width}px` : 0);
    };
    // An opening panel can take its saved width before paint: the closed
    // panel keeps the same maximum. A changed viewport needs the primitive
    // to register its new constraints first.
    const beforePaint = open && previousMaximum.current === maximum;
    previousMaximum.current = maximum;
    if (beforePaint) { resize(); return; }
    const frame = requestAnimationFrame(resize);
    return () => cancelAnimationFrame(frame);
  }, [inline, open, width, maximum, panel, dragging]);

  const cancelResize = useCallback(() => {
    const pointer = activePointer.current;
    activePointer.current = null;
    pointerResize.current = null;
    keyboardResize.current = null;
    // The primitive has no cancellation API and only ends its document-level
    // interaction on pointerup (or a later buttons-zero move). Complete an
    // accepted gesture through that release path before changing constraints.
    // Clear the save candidate first: this release must never persist a clamp.
    if (pointer) {
      const { separator, pointerId, pointerType } = pointer;
      const doc = separator.ownerDocument;
      const Pointer = doc.defaultView!.PointerEvent;
      doc.dispatchEvent(new Pointer("pointerup", { pointerId, pointerType, button: 0, buttons: 0, bubbles: true }));
      if (separator.hasPointerCapture(pointerId)) separator.releasePointerCapture(pointerId);
    }
    setDragging(false);
  }, []);

  useLayoutEffect(() => {
    cancelResize();
  }, [available, open, userId, cancelResize]);
  useLayoutEffect(() => () => cancelResize(), [container, cancelResize]);

  const remember = useCallback((size = panel.current?.getSize().inPixels) => {
    if (!inline || !open) return;
    if (size == null) return;
    const next = Math.max(DOC_COMMENTS_MIN_WIDTH, Math.min(maximum, Math.round(size)));
    setPreference({ userId, width: next });
    writeDocCommentsWidth(userId, next);
  }, [inline, open, maximum, panel, userId]);
  useEffect(() => {
    const view = container?.ownerDocument.defaultView;
    if (!view) return;
    const matches = (event: PointerEvent) => event.pointerId === activePointer.current?.pointerId
      && event.pointerType === activePointer.current.pointerType;
    const cancel = (event: PointerEvent) => {
      if (matches(event)) cancelResize();
    };
    const finish = (event: PointerEvent) => {
      if (!activePointer.current || (event.pointerType === "mouse" && event.button > 0)) return;
      // The locked primitive ends on any non-secondary-mouse pointerup,
      // regardless of its id. Complete our ownership before that global
      // listener runs; an unrelated release must cancel, never save.
      const gesture = pointerResize.current;
      const save = matches(event) && event.isTrusted && event.button === 0 && !event.defaultPrevented;
      const size = panel.current?.getSize().inPixels;
      cancelResize();
      // Compare actual primitive sizes: rejected gestures, clicks and a drag
      // returning to its starting size must not save a transient viewport clamp.
      if (save && gesture && size != null && container.clientWidth === gesture.available && size !== gesture.size) {
        remember(size);
      }
    };
    const release = (event: PointerEvent) => {
      // It also moves/captures any pointer. Stop a foreign pointer before it
      // can mutate this gesture's layout or take its capture.
      if (activePointer.current && (!matches(event) || event.buttons === 0)) cancelResize();
    };
    const start = (event: PointerEvent) => {
      cancelResize();
      pointerDown.current = event.defaultPrevented || (event.pointerType === "mouse" && event.button > 0) ? null : event;
    };
    // A new press can follow a release outside the window. End the previous
    // gesture before the primitive's document capture listener accepts another.
    view.addEventListener("pointerdown", start, true);
    view.addEventListener("pointerup", finish, true);
    view.addEventListener("pointercancel", cancel, true);
    view.addEventListener("lostpointercapture", cancel, true);
    view.addEventListener("pointermove", release, true);
    view.addEventListener("blur", cancelResize);
    return () => {
      view.removeEventListener("pointerdown", start, true);
      view.removeEventListener("pointerup", finish, true);
      view.removeEventListener("pointercancel", cancel, true);
      view.removeEventListener("lostpointercapture", cancel, true);
      view.removeEventListener("pointermove", release, true);
      view.removeEventListener("blur", cancelResize);
    };
  }, [container, panel, remember, cancelResize]);

  return (
    <ResizablePanelGroup
      orientation="horizontal"
      elementRef={setContainer}
      className="relative min-h-0 flex-1"
      onPointerDown={(event) => {
        const size = panel.current?.getSize().inPixels;
        // The primitive's document capture listener prevents default and
        // focuses this group's separator only when it accepts the hit region,
        // including its enlarged touch target. Content touches are not resizes.
        const focused = container?.ownerDocument.activeElement;
        const accepted = pointerDown.current === event.nativeEvent && event.defaultPrevented
          && focused?.hasAttribute("data-separator") && focused.parentElement === container;
        pointerDown.current = null;
        if (inline && open && accepted && focused && size != null) {
          activePointer.current = { pointerId: event.pointerId, pointerType: event.pointerType, separator: focused };
          // Cleanup follows primitive acceptance, including secondary touches.
          // Only a primary, primary-button gesture may change the preference.
          pointerResize.current = event.isPrimary && event.button === 0 ? { pointerId: event.pointerId, size, available } : null;
          setDragging(true);
        }
      }}
    >
      <ResizablePanel id="doc-body" minSize={constrained ? MIN_DOCUMENT_WIDTH : 0} style={{ overflow: "hidden" }}>
        <div className="flex h-full min-h-0 flex-col" inert={open && !inline}>{children}</div>
      </ResizablePanel>
      <ResizableHandle
        aria-label={t(($) => $.comments.resize)}
        disabled={!inline || !open}
        // Retain the rail's space while closed so hiding it does not cause
        // a second document reflow before the panel releases its width.
        style={{ width: RESIZE_RAIL_WIDTH, display: inline ? undefined : "none", visibility: open ? "visible" : "hidden" }}
        className="z-30 shrink-0 focus-visible:before:bg-ring focus-visible:after:outline-2 focus-visible:after:outline-ring"
        onKeyDownCapture={(event) => {
          if (["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) {
            if (activePointer.current) cancelResize();
            keyboardResize.current ??= panel.current?.getSize().inPixels ?? null;
          }
        }}
        onKeyUp={(event) => {
          if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
          const size = keyboardResize.current;
          keyboardResize.current = null;
          if (size != null && size !== panel.current?.getSize().inPixels) remember();
        }}
        onBlur={() => { keyboardResize.current = null; }}
      />
      <ResizablePanel
        id="doc-comments"
        panelRef={panel}
        defaultSize={0}
        minSize={constrained ? DOC_COMMENTS_MIN_WIDTH : 0}
        // The document minimum already limits the available width. Keep the
        // cap stable so viewport changes do not re-register an active drag.
        maxSize={inline || dragging ? DOC_COMMENTS_MAX_WIDTH : 0}
        groupResizeBehavior="preserve-pixel-size"
        style={{ overflow: "visible" }}
      >
        <AnimatePresence initial={false}>
          {open && <CommentsDrawer key="comments" inline={inline} width={width} reduceMotion={reduceMotion}>{comments}</CommentsDrawer>}
        </AnimatePresence>
      </ResizablePanel>
    </ResizablePanelGroup>
  );
}

function CommentsDrawer({ inline, width, reduceMotion, children }: {
  inline: boolean; width: number; reduceMotion: boolean; children: ReactNode;
}) {
  const isPresent = useIsPresent();
  return (
    <motion.div
      inert={!isPresent}
      initial={reduceMotion ? false : { x: "100%" }}
      animate={{ x: 0, transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT } }}
      exit={{ x: "100%", transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN } }}
      className={cn("z-20 flex h-full", (!inline || !isPresent) && "absolute inset-y-0 right-0")}
      style={{ width: inline && isPresent ? "100%" : width, maxWidth: "100%" }}
    >
      {children}
    </motion.div>
  );
}
