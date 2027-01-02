"use client";

import { useLayoutEffect, useRef, useState } from "react";

/** The window's inset from its container, and its resting place with no anchor. */
export const CHAT_WINDOW_INSET = 8;

/** The quick-chat group in the bottom bar. */
const CHAT_BAR_SELECTOR = '[data-slot="chat-bar"]';
/** The bottom-bar control the open window belongs to. */
const PRESSED_ANCHOR_SELECTOR = '[data-chat-anchor][aria-pressed="true"]';
/** Anything in the bar that opens or switches the window. */
const ANCHOR_TRIGGER_SELECTOR = "[data-chat-anchor], [data-chat-anchor-trigger]";

/** Which edge stays stationary while resizing: `"right"` (left-edge drag) or `"left"` (right-edge drag). */
export type ChatResizeAnchor = "left" | "right";

/**
 * Where the floating chat window sits horizontally, as a `right` offset in its
 * container. The window opens above the bottom-bar control that opened it: its
 * left edge lines up with that control's, pulled back inside the container
 * when there is no room. With no bar (below `md`) it rests in the corner.
 *
 * The window is placed when it opens, when the bar opens another chat in it,
 * and when its container resizes; after that it follows its control if the
 * bar's chips reflow. It stays put otherwise: a chip appearing for the chat
 * just started must not move it under the person typing in it.
 *
 * `width` is the width the window is sized to, not the one it is animating
 * through. A new size (expand, restore) places the window again. While
 * `isResizing`, the dragged edge has to stay under the pointer: `true` /
 * `"right"` holds the right edge (left-edge drag), and `"left"` holds the left
 * edge stationary above its anchor while clamping at the right inset.
 */
export function useChatWindowAnchor(
  windowRef: React.RefObject<HTMLElement | null>,
  isOpen: boolean,
  width: number,
  isResizing: boolean | ChatResizeAnchor = false,
): number {
  const [right, setRight] = useState(CHAT_WINDOW_INSET);
  const widthRef = useRef(width);
  widthRef.current = width;
  const resizeAnchor: ChatResizeAnchor | false =
    isResizing === true ? "right" : isResizing;
  const resizeAnchorRef = useRef<ChatResizeAnchor | false>(resizeAnchor);
  resizeAnchorRef.current = resizeAnchor;
  const placedRightRef = useRef(CHAT_WINDOW_INSET);
  const currentRightRef = useRef(CHAT_WINDOW_INSET);
  const prevWidthRef = useRef(width);
  const leftAnchorRef = useRef<{ right: number; width: number } | null>(null);
  if (resizeAnchor !== "left") {
    leftAnchorRef.current = null;
  }
  const measureRef = useRef<(() => void) | null>(null);

  useLayoutEffect(() => {
    if (!isOpen) return;
    const win = windowRef.current;
    const container = win?.parentElement;
    if (!win || !container) return;

    // The control the window was last placed above.
    let placedAt: string | null = null;
    const pressedAnchor = () => document.querySelector<HTMLElement>(PRESSED_ANCHOR_SELECTOR);

    const measure = () => {
      leftAnchorRef.current = null;
      const anchor = pressedAnchor();
      const anchorBox = anchor?.getBoundingClientRect();
      placedAt = anchor?.dataset.chatAnchor ?? null;
      // No bar, or a bar that is not laid out (display: none).
      if (!anchorBox || anchorBox.width === 0) {
        placedRightRef.current = CHAT_WINDOW_INSET;
        currentRightRef.current = CHAT_WINDOW_INSET;
        setRight(CHAT_WINDOW_INSET);
        return;
      }
      const box = container.getBoundingClientRect();
      const width = widthRef.current;
      const left = Math.min(
        Math.max(anchorBox.left, box.left + CHAT_WINDOW_INSET),
        box.right - CHAT_WINDOW_INSET - width,
      );
      placedRightRef.current = Math.max(CHAT_WINDOW_INSET, Math.round(box.right - left - width));
      currentRightRef.current = placedRightRef.current;
      setRight(placedRightRef.current);
    };

    measureRef.current = measure;
    measure();

    // The click handler's state update has not rendered yet when this runs,
    // so measure on the next frame, once the pressed control has moved.
    let frame = 0;
    const onClick = (event: MouseEvent) => {
      if (!(event.target instanceof Element) || !event.target.closest(ANCHOR_TRIGGER_SELECTOR)) return;
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(measure);
    };
    document.addEventListener("click", onClick);

    if (typeof ResizeObserver === "undefined") {
      return () => {
        measureRef.current = null;
        cancelAnimationFrame(frame);
        document.removeEventListener("click", onClick);
      };
    }
    const observer = new ResizeObserver(measure);
    observer.observe(container);
    // A chip leaving the bar (its chat was read) shifts the ones beside it.
    // Follow the control the window is above, but not a change of control.
    const barObserver = new ResizeObserver(() => {
      if (pressedAnchor()?.dataset.chatAnchor === placedAt) measure();
    });
    const bar = document.querySelector(CHAT_BAR_SELECTOR);
    if (bar) barObserver.observe(bar);

    return () => {
      measureRef.current = null;
      cancelAnimationFrame(frame);
      document.removeEventListener("click", onClick);
      observer.disconnect();
      barObserver.disconnect();
    };
  }, [windowRef, isOpen]);

  useLayoutEffect(() => {
    if (!isOpen) return;
    const mode = resizeAnchorRef.current;
    if (!mode) {
      measureRef.current?.();
      prevWidthRef.current = width;
      return;
    }
    if (mode === "left") {
      if (!leftAnchorRef.current) {
        leftAnchorRef.current = {
          right: currentRightRef.current,
          width: prevWidthRef.current,
        };
      }
      const nextRight = Math.max(
        CHAT_WINDOW_INSET,
        leftAnchorRef.current.right - (width - leftAnchorRef.current.width),
      );
      placedRightRef.current = nextRight;
      currentRightRef.current = nextRight;
      setRight(nextRight);
      prevWidthRef.current = width;
      return;
    }
    const container = windowRef.current?.parentElement;
    if (!container) return;
    const room = Math.round(container.getBoundingClientRect().width) - CHAT_WINDOW_INSET - width;
    const nextRight = Math.max(CHAT_WINDOW_INSET, Math.min(placedRightRef.current, room));
    currentRightRef.current = nextRight;
    setRight(nextRight);
    prevWidthRef.current = width;
  }, [windowRef, isOpen, width]);

  return right;
}
