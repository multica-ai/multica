"use client";

import { useEffect } from "react";

/**
 * Lets fields that save on blur keep an edit when the page they are on goes
 * away. Closing a window or clicking a link blurs the focused field; reloading
 * or going back does not.
 *
 * Mount it at the app root, outside anything that loads later: the web router
 * takes the field off the page on `popstate`, and Chromium runs window listeners
 * in the order they were added, so this one has to be added first.
 */
export function FieldSaveOnLeave() {
  useEffect(() => {
    const onLeave = () => {
      const field = document.activeElement;
      if (field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement) field.blur();
    };
    window.addEventListener("pagehide", onLeave);
    window.addEventListener("popstate", onLeave);
    return () => {
      window.removeEventListener("pagehide", onLeave);
      window.removeEventListener("popstate", onLeave);
    };
  }, []);
  return null;
}
