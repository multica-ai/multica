/* global self, URL */
// Notifications only. Never intercept or cache requests, including auth.
self.addEventListener("install", (event) => event.waitUntil(self.skipWaiting()));
self.addEventListener("activate", (event) => event.waitUntil(self.clients.claim()));

self.addEventListener("push", (event) => {
  // A push must be visible even when a tab gained focus in transit.
  let data = {};
  try { data = event.data.json() ?? {}; } catch { /* show a generic alert */ }
  event.waitUntil(self.registration.showNotification("Multica · " + self.location.host, {
    tag: data.tag,
    icon: "/icons/icon-192.png",
    data: { path: data.path },
  }));
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const data = event.notification.data;
  if (!data || typeof data.path !== "string") return;
  if (!data.path.startsWith("/") || data.path.startsWith("//")) return;
  const target = new URL(data.path, self.location.origin);
  if (target.origin !== self.location.origin ||
      !/^\/[^/]+\/(inbox|chat|projects\/[^/]+)$/.test(target.pathname)) return;
  event.waitUntil((async () => {
    const windows = await self.clients.matchAll({type: "window", includeUncontrolled: true});
    const existing = windows.find((tab) => tab.url === target.href);
    if (existing) return existing.focus();
    // A cold navigation passes through the usual session and access checks.
    return self.clients.openWindow(target.href);
  })());
});
