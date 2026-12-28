"use client";

import { useSyncExternalStore } from "react";
import { api } from "../api";
import { useV1LayoutOverrideStore } from "../navigation/v1-layout-override";
import {
  claimProjectNotification, getWebNotificationPermission, registerWebDelivery,
  requestWebNotificationPermission, showWebNotification, systemNotificationPath,
} from "./system-notification";

type Mode = "loading" | "insecure" | "install" | "unsupported" | "denied" |
  "permission" | "online" | "available" | "active" | "failed";
type State = { mode: Mode; busy?: boolean; toggle?: () => Promise<void> };
const initial: State = { mode: "loading" };
let state = initial;
const listeners = new Set<() => void>();
function subscribe(fn: () => void) {
  listeners.add(fn);
  return () => { listeners.delete(fn); };
}

export function useBrowserPush() {
  return useSyncExternalStore(subscribe, () => state, () => initial);
}

function unavailable(): Mode | undefined {
  if (!window.isSecureContext) return "insecure";
  const ios = /iPhone|iPad|iPod/.test(navigator.userAgent) ||
    (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1);
  if (ios && !window.matchMedia("(display-mode: standalone)").matches) return "install";
  const permission = getWebNotificationPermission();
  if (permission === "unsupported" || permission === "denied") return permission;
  return undefined;
}

const channel = "multica-notifications";
export async function clearBrowserPush() {
  try {
    const registration = await navigator.serviceWorker?.getRegistration("/");
    if (!registration?.active?.scriptURL.endsWith("/notifications.js")) return;
    const sub = await registration.pushManager?.getSubscription();
    await sub?.unsubscribe();
    for (const notification of await registration.getNotifications()) notification.close();
  } catch {
    // Server logout independently revokes delivery for this login.
  }
}

// One controller per signed-in web shell. Only the explicit button calls
// subscribe. A permission grant alone never opts the device into Web Push.
export function startBrowserPush(user: string) {
  let stopped = false;
  let worker: ServiceWorkerRegistration | undefined;
  let active: PushSubscription | null = null;
  let key = "";
  let checking = false;
  let pendingRefresh = false;
  const tab = window.crypto.randomUUID?.() ?? "";
  const changes = typeof BroadcastChannel === "function" ? new BroadcastChannel(channel) : null;
  const classic = () => !!useV1LayoutOverrideStore.getState().classicByUserId[user];
  const update = (next: State) => {
    if (stopped) return;
    state = next;
    for (const fn of listeners) fn();
  };

  function showStatus() {
    const blocked = unavailable();
    if (blocked) return update({ mode: blocked });
    if (active) return update({ mode: "active", toggle });
    if (key) return update({ mode: "available", toggle });
    if (getWebNotificationPermission() === "granted") return update({ mode: "online" });
    update({ mode: "permission", toggle });
  }

  async function refresh() {
    if (stopped || state.busy) return;
    if (checking) { pendingRefresh = true; return; }
    const blocked = unavailable();
    if (blocked) {
      active = null;
      update({ mode: blocked });
      return;
    }
    checking = true;
    try {
      if (!navigator.serviceWorker) return showStatus();
      if (!worker) {
        await navigator.serviceWorker.register("/notifications.js");
        worker = await navigator.serviceWorker.ready;
      }
      if (!worker.pushManager) return showStatus();
      const sub = await worker.pushManager.getSubscription();
      if (stopped) return;
      const result = await api.browserPush({ action: "check", user_id: user,
        subscription: sub ? { endpoint: sub.endpoint } : undefined });
      if (stopped) return;
      key = result.public_key;
      active = result.active ? sub : null;
      // An old login, expired subscription, or changed application key must
      // not keep receiving messages or prevent a new subscription.
      if (sub && !active) await sub.unsubscribe();
      showStatus();
      if (document.hasFocus() && document.visibilityState === "visible") reportFocus(true);
    } catch {
      if (!active) update({ mode: "failed", toggle: refresh });
    } finally {
      checking = false;
      if (pendingRefresh) { pendingRefresh = false; void refresh(); }
    }
  }

  async function toggle() {
    if (stopped || state.busy || checking) return;
    update({ ...state, busy: true });
    try {
      if (active) {
        const sub = active;
        await api.browserPush({ action: "unsubscribe", user_id: user, subscription: { endpoint: sub.endpoint } });
        active = null;
        await sub.unsubscribe();
      } else if (worker && key) {
        // Safari requires the subscription call inside this user gesture.
        const sub = await worker.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
        try {
          if (stopped) return;
          const result = await api.browserPush({ action: "subscribe", user_id: user,
            subscription: sub.toJSON(), application_key: key, classic: classic() });
          if (!result.active) throw new Error("Subscription was not saved");
          active = sub;
          if (document.hasFocus() && document.visibilityState === "visible") reportFocus(true);
        } finally {
          if (!active) await sub.unsubscribe();
        }
      } else {
        await requestWebNotificationPermission();
      }
      changes?.postMessage("changed");
      showStatus();
    } catch (error) {
      // Dismissing the permission prompt leaves the site undecided.
      if (error instanceof DOMException && error.name === "NotAllowedError" &&
          getWebNotificationPermission() === "default") return showStatus();
      const blocked = unavailable();
      update(blocked ? { mode: blocked } : { mode: "failed", toggle: refresh });
    }
  }

  // A focused tab renews a short lease. Closing or suspending the browser
  // cannot leave notifications muted indefinitely, even if pagehide is lost.
  function reportFocus(focused: boolean) {
    if (!active || !tab) return;
    const sub = active;
    void api.browserPush({ action: focused ? "focus" : "blur", user_id: user,
      subscription: { endpoint: sub.endpoint }, tab, classic: classic() })
      .then((result) => { if (!stopped && focused && active === sub && !result.active) void refresh(); })
      .catch(() => { /* the lease expires on its own */ });
  }
  const onFocus = () => {
    if (document.visibilityState === "hidden" || !document.hasFocus()) return;
    if (active && getWebNotificationPermission() === "granted") {
      reportFocus(true);
    } else if (state.mode === "failed" || state.mode === "loading") {
      void refresh();
    } else {
      // Reading site permissions is local. Switching tabs should not make
      // a server request for every account that never enabled push.
      if (active || state.mode === "denied") void refresh();
      else if (!state.busy) showStatus();
    }
  };
  const onBlur = () => reportFocus(false);
  const onVisibility = () => document.visibilityState === "hidden" ? onBlur() : onFocus();
  const timer = window.setInterval(() => {
    if (active && document.hasFocus() && document.visibilityState === "visible") reportFocus(true);
  }, 25_000);
  window.addEventListener("focus", onFocus);
  window.addEventListener("blur", onBlur);
  window.addEventListener("pagehide", onBlur);
  document.addEventListener("visibilitychange", onVisibility);
  if (changes) changes.onmessage = refresh;
  registerWebDelivery(async (payload) => {
    if (active || getWebNotificationPermission() !== "granted") return;
    // Project alerts already claim the message before resolving its target.
    if (!payload.projectId && !await claimProjectNotification(user, payload.itemId)) return;
    if (stopped || active) return;
    if (worker?.showNotification) {
      try {
        await worker.showNotification(payload.title, {
          body: payload.body, tag: payload.itemId, data: { path: systemNotificationPath(payload) },
        });
        return;
      } catch { /* retain the desktop browser fallback */ }
    }
    showWebNotification(payload);
  });
  void refresh();
  return () => {
    stopped = true;
    reportFocus(false);
    window.clearInterval(timer);
    changes?.close();
    window.removeEventListener("focus", onFocus);
    window.removeEventListener("blur", onBlur);
    window.removeEventListener("pagehide", onBlur);
    document.removeEventListener("visibilitychange", onVisibility);
    registerWebDelivery(null);
    state = initial;
  };
}
