"use client";

import { useCallback, useRef } from "react";
import { useOptionalNavigation } from "../navigation/context";

/**
 * Restores focus to the element that was active before a store-driven dialog
 * opened, unless the dialog closed due to route navigation, another modal
 * taking over, or the original element left the DOM.
 *
 * Designed for Base UI `<DialogContent finalFocus={finalFocus} />`: avoids
 * both blind `finalFocus={false}` (which drops keyboard flow onto `body`) and
 * restoring onto an unmounted or stale trigger after navigation.
 */
export function useDialogReturnFocus(
  open: boolean,
  options?: {
    /** Return true to skip focus restoration (e.g. a new dialog or route took over). */
    suppress?: () => boolean;
  },
) {
  const pathname = useOptionalNavigation()?.pathname ?? "";
  const pathnameRef = useRef(pathname);
  pathnameRef.current = pathname;

  const suppressRef = useRef(options?.suppress);
  suppressRef.current = options?.suppress;

  const prevOpenRef = useRef(false);
  const openPathnameRef = useRef(pathname);
  const returnFocusRef = useRef<HTMLElement | null>(null);

  if (open && !prevOpenRef.current) {
    openPathnameRef.current = pathname;
    const active = typeof document !== "undefined" ? document.activeElement : null;
    const restorable =
      active instanceof HTMLElement &&
      active !== document.body &&
      active !== document.documentElement &&
      !active.closest('[data-mc="command-palette"]') &&
      !active.closest("[data-closed]");
    returnFocusRef.current = restorable ? active : null;
  }
  prevOpenRef.current = open;

  return useCallback((): HTMLElement | false => {
    if (suppressRef.current?.()) return false;
    if (pathnameRef.current !== openPathnameRef.current) return false;
    const target = returnFocusRef.current;
    return target && target.isConnected ? target : false;
  }, []);
}
