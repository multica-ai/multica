"use client";

import { useEffect, useRef } from "react";
import {
  registerSystemNotificationClickHandler,
  systemNotificationPath,
  startBrowserPush,
} from "@multica/core/platform";
import { useAuthStore } from "@multica/core/auth";
import { useNavigation } from "@multica/views/navigation";

/**
 * Routes browser notification clicks to the source workspace's inbox or chat.
 * The web counterpart of the desktop `DesktopInboxBridge`:
 * desktop receives the click via Electron IPC, web listens to the service
 * worker and the Notification API's fallback `onclick`.
 *
 * The route uses the `slug` the notification was emitted with — the SOURCE
 * workspace — not the active one, so a click always opens the right target even
 * after the user switches workspaces (#3766). An empty slug (unresolved
 * source) is ignored. The destination handles its own mark-read behavior.
 */
export function WebNotificationBridge() {
  const user = useAuthStore((s) => s.user?.id);
  useEffect(() => user ? startBrowserPush(user) : undefined, [user]);
  const { push } = useNavigation();
  // The adapter identity changes with the current route; the ref keeps the
  // registered click handler stable while always calling the latest push.
  const pushRef = useRef(push);
  useEffect(() => {
    pushRef.current = push;
  }, [push]);

  useEffect(() => {
    if (!user || !navigator.serviceWorker) return;
    function onMessage(event: MessageEvent) {
      if (event.origin !== window.location.origin) return;
      if (event.data?.type === "notification-ready") {
        event.ports[0]?.postMessage(true);
        return;
      }
      if (event.data?.type !== "notification-open") return;
      const { path } = event.data;
      if (typeof path === "string" && path.startsWith("/") && !path.startsWith("//") &&
          new URL(path, window.location.origin).origin === window.location.origin) {
        pushRef.current(path);
      }
    }
    navigator.serviceWorker.addEventListener("message", onMessage);
    return () => navigator.serviceWorker.removeEventListener("message", onMessage);
  }, [user]);

  useEffect(() => {
    registerSystemNotificationClickHandler(
      (payload) => {
        const path = systemNotificationPath(payload);
        if (path) pushRef.current(path);
      },
    );
    return () => registerSystemNotificationClickHandler(null);
  }, []);

  return null;
}
