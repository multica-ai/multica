import { useEffect, useSyncExternalStore } from "react";
import {
  isMobileViewport,
  isTouchWeb,
  useIsTouchWeb,
  useMobileBreakpoint,
} from "@multica/ui/hooks/use-mobile";

const chatFabSuppressors = new Set<symbol>();
const chatFabListeners = new Set<() => void>();

function notifyChatFabListeners() {
  for (const listener of chatFabListeners) listener();
}

function subscribeChatFabSuppression(listener: () => void) {
  chatFabListeners.add(listener);
  return () => {
    chatFabListeners.delete(listener);
  };
}

function getChatFabSuppressedSnapshot(): boolean {
  return chatFabSuppressors.size > 0;
}

/**
 * Suppresses the narrow-screen corner ChatFab while an embedded full-screen
 * chat composer (such as ProjectWorkbenchChat on mobile) occupies the
 * bottom-right corner.
 */
export function useSuppressChatFab(active: boolean): void {
  useEffect(() => {
    if (!active) return;
    const token = Symbol("chat-fab-suppress");
    chatFabSuppressors.add(token);
    notifyChatFabListeners();
    return () => {
      chatFabSuppressors.delete(token);
      notifyChatFabListeners();
    };
  }, [active]);
}

export function useIsChatFabSuppressed(): boolean {
  return useSyncExternalStore(
    subscribeChatFabSuppression,
    getChatFabSuppressedSnapshot,
    () => false,
  );
}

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
 * Wide touch **web** viewports (`>= md` with `pointer: coarse`, outside the
 * Electron Desktop app: unfolded foldables, landscape phones, tablets, mobile
 * browsers in desktop-site mode) hide the desktop bottom bar without adding
 * the narrow-screen corner FAB, because the permanent left rail already
 * surfaces the full-page Chat tab.
 *
 * With neither a bottom-bar dock nor a corner launcher on screen, the floating
 * chat overlay is suppressed too so triggers cannot open an orphan window that
 * disappears with no way back when minimised.
 */
export function isFloatingChatSurfaceSuppressed(
  isMobile: boolean,
  touchWeb: boolean,
): boolean {
  return !isMobile && touchWeb;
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
  if (isFloatingChatSurfaceSuppressed(isMobileViewport(), isTouchWeb())) {
    return false;
  }
  return true;
}

/**
 * Reactive counterpart to `canUseFloatingChatSurface` for UI hints such as the
 * command-palette shortcut keycap. Returns `true` during SSR hydration (when
 * viewport width is `undefined`) unless the preference or route already
 * disables floating chat.
 */
export function useCanUseFloatingChatSurface(
  floatingChatEnabled: boolean,
  pathname: string,
  chatPath: string,
): boolean {
  const isMobile = useMobileBreakpoint();
  const touchWeb = useIsTouchWeb();
  if (!floatingChatEnabled) return false;
  if (isFloatingChatRouteSuppressed(pathname, chatPath)) return false;
  if (isMobile !== undefined && isFloatingChatSurfaceSuppressed(isMobile, touchWeb)) {
    return false;
  }
  return true;
}
