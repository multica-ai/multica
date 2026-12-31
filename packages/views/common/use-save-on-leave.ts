"use client";

import { useEffect, useRef } from "react";

/**
 * A save that got no answer: the network is down, or the page is closing, which
 * Safari tells the request before it tells the page. The server may have it.
 */
export const isUnanswered = (error: unknown) => error instanceof TypeError;

/** The page itself goes away, rather than the app showing another one. */
export const isClosing = (event: Event) =>
  event.type === "beforeunload" || event.type === "pagehide";

/**
 * Runs `save` when the page a field is on goes away: closed, reloaded, or left
 * with the browser's back and forward buttons. A field that saves on blur needs
 * it, because a reload and a back do not blur the field first.
 *
 * A close can run it twice, on `beforeunload` and on `pagehide`: closing one of
 * several tabs in Safari fires only the first, a phone only the second.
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
    // The web router takes the field off the page in its own `popstate` listener.
    // Capture puts this one first in Firefox and Safari. Chromium goes by which
    // was added first, so there it is `navigate`, which comes before `popstate`.
    // A back that leaves the whole page is left to the two events of a close:
    // only requests started from then on outlive the page.
    const onNavigate = (event: NavigateEvent) => {
      if (event.navigationType === "traverse" && event.destination.sameDocument) onLeave(event);
    };
    const navigation: Navigation | undefined = window.navigation;
    const capture = { capture: true };
    window.addEventListener("compositionstart", onCompositionStart, capture);
    window.addEventListener("compositionend", onCompositionEnd, capture);
    window.addEventListener("beforeunload", onLeave, capture);
    window.addEventListener("pagehide", onLeave, capture);
    window.addEventListener("popstate", onLeave, capture);
    navigation?.addEventListener("navigate", onNavigate);
    return () => {
      window.removeEventListener("compositionstart", onCompositionStart, capture);
      window.removeEventListener("compositionend", onCompositionEnd, capture);
      window.removeEventListener("beforeunload", onLeave, capture);
      window.removeEventListener("pagehide", onLeave, capture);
      window.removeEventListener("popstate", onLeave, capture);
      navigation?.removeEventListener("navigate", onNavigate);
    };
  }, []);
}
