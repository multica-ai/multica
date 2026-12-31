"use client";

import { defaultStorage } from "./storage";
import { paths } from "../paths/paths";

// Native system notification bridge for the WEB app.
//
// The desktop app renders OS banners through its Electron main process
// (`window.desktopAPI.showNotification`); the web app has no such bridge, so it
// uses the browser Notification API here. Realtime sync checks source-workspace
// preferences and browser focus; native main owns desktop focus and dedupe.
//
// Lives in `packages/core` (not `packages/views`) because the caller
// (`handleInboxNew`) lives in core and `views` cannot be imported from core
// (dependency direction is views → core). The click-routing decision, which
// needs the app router, is injected by the host app via
// `registerSystemNotificationClickHandler` instead — core stays headless.

export interface SystemNotificationPayload {
  /**
   * Source workspace slug. Empty when it couldn't be resolved — the click is
   * then a no-op rather than routing to the wrong workspace (#3766).
   */
  slug: string;
  /** Stable delivery ID: an inbox row ID or a chat reply's message ID. */
  itemId: string;
  /** `?issue=<…>` selector for the inbox page (issue id, else the item id). */
  issueKey?: string;
  /** Chat alerts open Chat directly, without an inbox item. */
  chatSessionId?: string;
  projectId?: string;
  title: string;
  body: string;
}

export function systemNotificationPath(
  { slug, issueKey, chatSessionId, projectId, itemId }: Pick<SystemNotificationPayload, "slug" | "issueKey" | "chatSessionId" | "projectId"> & { itemId?: string },
): string | null {
  if (!slug) return null;
  if (projectId) {
    if (!chatSessionId) return null;
    const params = new URLSearchParams({ chat: chatSessionId, alert: itemId ?? "" });
    return `${paths.workspace(slug).projectDetail(projectId)}?${params}`;
  }
  if (chatSessionId) return `${paths.workspace(slug).chat()}?session=${encodeURIComponent(chatSessionId)}`;
  return issueKey ? `${paths.workspace(slug).inbox()}?issue=${encodeURIComponent(issueKey)}` : null;
}

function getNativeNotificationAPI() {
  return (globalThis as unknown as {
    desktopAPI?: { showNotification?: (value: SystemNotificationPayload) => void };
  }).desktopAPI;
}

/** Native main owns app-wide focus; Electron's DOM focus can remain stale. */
export function systemNotificationSuppressedByFocus(): boolean {
  return !getNativeNotificationAPI()?.showNotification &&
    typeof document !== "undefined" && document.hasFocus();
}

// A shared Web Lock lasts only while a user has a foreground tab. A crashed
// tab automatically releases it. Desktop has the equivalent gate in main.
export function holdProjectNotificationFocus(userId: string) {
  if (getNativeNotificationAPI()?.showNotification || !navigator.locks) return;
  let release!: () => void;
  const focused = new Promise<void>(resolve => { release = resolve; });
  void navigator.locks.request(`project-focus:${userId}`, { mode: "shared" }, () => focused).catch(() => {});
  return release;
}

// Consume a signal even when suppressed so a late socket cannot replay it.
// Only message IDs are stored. Browsers without locks still coalesce by tag.
export async function claimProjectNotification(userId: string, id: string): Promise<boolean> {
  if (getNativeNotificationAPI()?.showNotification) return true;
  const key = `multica:project-alerts:${userId}`;
  const claim = async () => {
    try {
      const ids = (defaultStorage.getItem(key) ?? "").split(",");
      if (ids.includes(id)) return false;
      defaultStorage.setItem(key, [...ids.slice(-199), id].join(","));
    } catch {
      // Storage is optional in private browsing.
    }
    if (systemNotificationSuppressedByFocus()) return false;
    if (!navigator.locks) return true;
    return navigator.locks.request(`project-focus:${userId}`, { ifAvailable: true }, lock => !!lock);
  };
  return navigator.locks ? navigator.locks.request(key, claim) : claim();
}

type WebDelivery = (payload: SystemNotificationPayload) => void;
let deliver: WebDelivery | null = null;

export function registerWebDelivery(handler: WebDelivery | null) {
  deliver = handler;
}

export function showSystemNotification(payload: SystemNotificationPayload): void {
  const desktopAPI = getNativeNotificationAPI();
  if (desktopAPI?.showNotification) desktopAPI.showNotification(payload);
  else (deliver ?? showWebNotification)(payload);
}

type ClickHandler = (payload: SystemNotificationPayload) => void;

// Module-level singleton — mirrors how the desktop preload registers its
// behavior once at boot. The web shell registers a router-aware handler; while
// unregistered (SSR, tests, pre-mount) a click is a silent no-op.
let clickHandler: ClickHandler | null = null;

/**
 * Register how a clicked web notification routes (focus + navigate to the
 * source workspace's inbox or chat). Called once by the web app
 * shell; pass `null` to unregister. Desktop does NOT use this — it routes
 * through its own Electron IPC bridge (`onInboxOpen`).
 */
export function registerSystemNotificationClickHandler(
  handler: ClickHandler | null,
): void {
  clickHandler = handler;
}

// Read the Notification constructor off `window` (rather than the bare global)
// so it's both SSR-safe and injectable from the core Node test environment,
// where `window`/`Notification` don't exist by default.
function getNotificationCtor(): typeof Notification | null {
  if (typeof window === "undefined") return null;
  const ctor = (window as { Notification?: typeof Notification }).Notification;
  return typeof ctor === "function" ? ctor : null;
}

/** True when the browser exposes the Notification API (false on SSR / old engines). */
export function isWebNotificationSupported(): boolean {
  return getNotificationCtor() !== null;
}

export type WebNotificationPermission = NotificationPermission | "unsupported";

/** Current permission, or "unsupported" when the API is unavailable. */
export function getWebNotificationPermission(): WebNotificationPermission {
  const ctor = getNotificationCtor();
  return ctor ? ctor.permission : "unsupported";
}

/**
 * Prompt for notification permission. Resolves to the resulting permission, or
 * "unsupported". Only "default" triggers the browser prompt — an
 * already-decided permission (granted/denied) is returned as-is.
 */
export async function requestWebNotificationPermission(): Promise<WebNotificationPermission> {
  const ctor = getNotificationCtor();
  if (!ctor) return "unsupported";
  if (ctor.permission !== "default") return ctor.permission;
  try {
    return await ctor.requestPermission();
  } catch {
    // Older Safari used a callback signature and can reject the promise form.
    return ctor.permission;
  }
}

/**
 * Show a native browser notification. No-op unless the
 * Notification API is supported AND permission is "granted" — the caller
 * owns focus and mute checks; this owns only the
 * rendering. Clicking the banner focuses the tab and routes via the registered
 * click handler.
 */
export function showWebNotification(payload: SystemNotificationPayload): void {
  const ctor = getNotificationCtor();
  if (!ctor || ctor.permission !== "granted") return;
  let notification: Notification;
  try {
    notification = new ctor(payload.title, {
      body: payload.body,
      // Collapse repeated delivery of the same inbox item or chat reply.
      tag: payload.itemId,
    });
  } catch {
    // Some engines require an active ServiceWorkerRegistration to construct a
    // Notification (notably Chrome on Android). Degrade silently — the in-app
    // inbox and unread badge still surface the new item.
    return;
  }
  notification.onclick = () => {
    try {
      window.focus();
    } catch {
      // Best-effort; some browsers disallow programmatic focus.
    }
    notification.close();
    clickHandler?.(payload);
  };
}
