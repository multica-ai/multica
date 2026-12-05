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
  }, [inline, open, width, maximum, panel]);

  useLayoutEffect(() => {
    pointerResize.current = null;
    keyboardResize.current = null;
  }, [available, open, userId]);

  const remember = useCallback(() => {
    if (!inline || !open) return;
    const size = panel.current?.getSize().inPixels;
    if (size == null) return;
    const next = Math.max(DOC_COMMENTS_MIN_WIDTH, Math.min(maximum, Math.round(size)));
    setPreference({ userId, width: next });
    writeDocCommentsWidth(userId, next);
  }, [inline, open, maximum, panel, userId]);
  useEffect(() => {
    const cancel = () => {
      pointerResize.current = null;
      keyboardResize.current = null;
    };
    const finish = (event: PointerEvent) => {
      if (event.button !== 0) return;
      setDragging(false);
      const gesture = pointerResize.current;
      if (!gesture || event.pointerId !== gesture.pointerId) return;
      pointerResize.current = null;
      // Compare actual primitive sizes: rejected gestures, clicks and a drag
      // returning to its starting size must not save a transient viewport clamp.
      if (container?.clientWidth === gesture.available && panel.current?.getSize().inPixels !== gesture.size) {
        remember();
      }
    };
    const release = (event: PointerEvent) => {
      // A cancelled touch or release outside the window is also completed by
      // the primitive when the next pointer move has no buttons held.
      if (event.buttons === 0) { cancel(); setDragging(false); }
    };
    window.addEventListener("pointerup", finish);
    window.addEventListener("pointercancel", cancel);
    window.addEventListener("pointermove", release);
    window.addEventListener("blur", cancel);
    return () => {
      window.removeEventListener("pointerup", finish);
      window.removeEventListener("pointercancel", cancel);
      window.removeEventListener("pointermove", release);
      window.removeEventListener("blur", cancel);
    };
  }, [container, panel, remember]);

  return (
    <ResizablePanelGroup
      orientation="horizontal"
      elementRef={setContainer}
      className="relative min-h-0 flex-1"
      onPointerDownCapture={(event) => {
        const size = panel.current?.getSize().inPixels;
        if (inline && open && event.isPrimary && event.button === 0 && size != null) {
          pointerResize.current = { pointerId: event.pointerId, size, available };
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
