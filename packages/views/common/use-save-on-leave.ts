"use client";

import { useEffect, useRef } from "react";

/**
 * Runs `save` when the page a field is on goes away: closed, reloaded, or left
 * with the browser's back and forward buttons. A field that saves on blur needs
 * it, because a reload and a back do not blur the field first.
 *
 * Only for fields that edit something that already exists. One that creates
 * something would create it from a half-typed name.
 */
export function useSaveOnLeave(save: (event: Event) => void) {
  const saveRef = useRef(save);
  saveRef.current = save;

  useEffect(() => {
    let composing: EventTarget | null = null;
    const onCompositionStart = (event: Event) => {
      composing = event.target;
    };
    const onCompositionEnd = () => {
      composing = null;
    };
    const onLeave = (event: Event) => {
      // Text an input method has not confirmed is not what the person wrote. The
      // focus check is for a field removed before its composition ended.
      if (composing && composing === document.activeElement) return;
      saveRef.current(event);
    };
    // Captured, to run before the web router's own `popstate` listener takes the
    // field off the page, whichever of the two was added first.
    const capture = { capture: true };
    window.addEventListener("compositionstart", onCompositionStart, capture);
    window.addEventListener("compositionend", onCompositionEnd, capture);
    window.addEventListener("pagehide", onLeave, capture);
    window.addEventListener("popstate", onLeave, capture);
    return () => {
      window.removeEventListener("compositionstart", onCompositionStart, capture);
      window.removeEventListener("compositionend", onCompositionEnd, capture);
      window.removeEventListener("pagehide", onLeave, capture);
      window.removeEventListener("popstate", onLeave, capture);
    };
  }, []);
}
