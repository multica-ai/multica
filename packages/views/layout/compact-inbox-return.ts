import { createContext } from "react";

export const CompactInboxReturnContext = createContext<((href: string) => void) | null>(null);

export function rememberCompactInboxReturn(href: string) {
  const { history, location } = window;
  if (new URL(href, location.href).href === location.href) return;
  // The source entry belongs to this browser tab and can be revisited by Back.
  // Keep the router's state when attaching the drawer's return information.
  history.replaceState({ ...history.state, multicaCompactInboxReturn: location.href }, "");
}

export function shouldRestoreCompactInbox() {
  return window.history.state?.multicaCompactInboxReturn === window.location.href;
}

export function forgetCompactInboxReturn() {
  if (shouldRestoreCompactInbox()) {
    window.history.replaceState({ ...window.history.state, multicaCompactInboxReturn: null }, "");
  }
}
