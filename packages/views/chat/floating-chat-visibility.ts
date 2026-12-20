import { isCoarsePointer, isMobileViewport } from "@multica/ui/hooks/use-mobile";

/**
 * Route gate for the floating chat overlay, shared by the overlay itself and by
 * the `toggleChat` keyboard shortcut so the two can never disagree.
 *
 * On the Chat tab the full-page surface already owns the same `activeSessionId`,
 * so a floating copy would be pure duplication — `FloatingChat` renders nothing
 * there. The shortcut has to honour the same rule: flipping `isOpen` on a route
 * where the overlay cannot mount reads as a dead keypress, and then surprises
 * the user with a window that pops open (or vanishes) on the next navigation.
 */
export function isFloatingChatRouteSuppressed(
  pathname: string,
  chatPath: string,
): boolean {
  return pathname === chatPath || pathname.startsWith(`${chatPath}/`);
}

/**
 * Wide touch viewports (`>= md` with `pointer: coarse`: unfolded foldables,
 * landscape phones, tablets, mobile browsers in desktop-site mode) hide the
 * desktop bottom bar without adding the narrow-screen corner FAB, because the
 * permanent left rail already surfaces the full-page Chat tab.
 *
 * With neither a bottom-bar dock nor a corner launcher on screen, the floating
 * chat overlay is suppressed too so triggers cannot open an orphan window that
 * disappears with no way back when minimised.
 */
export function isFloatingChatSurfaceSuppressed(
  isMobile: boolean,
  coarsePointer: boolean,
): boolean {
  return !isMobile && coarsePointer;
}

/**
 * Single imperative check shared by every entry point that would open the
 * floating chat window (global shortcuts, command palette, Team panel "Chat
 * with …", desktop menu). Returns false whenever the floating window cannot
 * mount, so navigation triggers fall back to the full-page Chat tab and
 * keyboard shortcuts leave the keypress unclaimed.
 */
export function canUseFloatingChatSurface(
  floatingChatEnabled: boolean,
  pathname: string,
  chatPath: string,
): boolean {
  if (!floatingChatEnabled) return false;
  if (isFloatingChatRouteSuppressed(pathname, chatPath)) return false;
  if (isFloatingChatSurfaceSuppressed(isMobileViewport(), isCoarsePointer())) {
    return false;
  }
  return true;
}
