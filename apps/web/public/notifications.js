/* global self, URL, MessageChannel, setTimeout, clearTimeout */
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

// Login pages and older tabs may not have a router listening. Probe in
// parallel, then send the destination only to the first ready dashboard.
async function findDashboard(windows) {
  if (!windows.length) return null;
  const ports = [];
  let timeout;
  try {
    return await new Promise((resolve) => {
      timeout = setTimeout(() => resolve(null), 350);
      for (const tab of windows) {
        const { port1, port2 } = new MessageChannel();
        ports.push(port1);
        port1.onmessage = () => resolve(tab);
        try {
          tab.postMessage({ type: "notification-ready" }, [port2]);
        } catch { /* tab closed */ }
      }
    });
  } finally {
    clearTimeout(timeout);
    for (const port of ports) port.close();
  }
}

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const data = event.notification.data;
  if (!data || typeof data.path !== "string") return;
  if (!data.path.startsWith("/") || data.path.startsWith("//")) return;
  const target = new URL(data.path, self.location.origin);
  if (target.origin !== self.location.origin ||
      !/^\/[^/]+\/(inbox|chat|projects\/[^/]+)$/.test(target.pathname)) return;
  event.waitUntil((async () => {
    const clients = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
    const windows = clients.filter((tab) => tab.frameType !== "nested");
    const exact = windows.find((tab) => tab.url === target.href);
    const tab = exact ?? await findDashboard(windows);
    if (tab) {
      try {
        await tab.focus();
        if (!exact) tab.postMessage({ type: "notification-open", path: data.path });
        return;
      } catch { /* tab closed before focus */ }
    }
    // A cold navigation passes through the usual session and access checks.
    return self.clients.openWindow(target.href);
  })());
});
