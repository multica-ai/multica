// @vitest-environment node
import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";
import { expect, it, vi } from "vitest";

const script = readFileSync(new URL("../public/notifications.js", import.meta.url), "utf8");

function load(origin: string) {
  const handlers = new Map<string, (e: unknown) => void>();
  const openWindow = vi.fn();
  const showNotification = vi.fn();
  runInNewContext(script, { URL, self: {
    location: new URL(origin),
    addEventListener: handlers.set.bind(handlers),
    registration: { showNotification },
    clients: { matchAll: async () => [], openWindow },
  } });
  async function emit(type: string, event: object) {
    let done: Promise<unknown> | undefined;
    handlers.get(type)!({ ...event, waitUntil: (p: Promise<unknown>) => { done = p; } });
    await done;
  }
  const click = (path: string) => emit("notificationclick", { notification: { close: vi.fn(), data: { path } } });
  return { emit, click, openWindow, showNotification };
}

it.each(["https://one.example.org", "https://two.example.org:444"])("opens only the source site %s after a cold push", async (origin) => {
  const { emit, click, openWindow, showNotification } = load(origin);
  const path = "/acme/inbox?issue=1";
  await emit("push", { data: { json: () => ({ path, tag: "id", body: "private" }) } });
  expect(showNotification).toHaveBeenCalledOnce();
  expect(showNotification.mock.calls[0]?.[0]).toContain(new URL(origin).host);
  expect(showNotification.mock.calls[0]?.[1]).not.toHaveProperty("body");
  await click("//other.example.org/acme/inbox");
  await click("/auth/logout");
  expect(openWindow).not.toHaveBeenCalled();
  await click(path);
  expect(openWindow).toHaveBeenCalledWith(origin + path);
  await click("/acme/chat?session=2");
  await click("/acme/projects/3?chat=2&alert=project%3A4");
  expect(openWindow).toHaveBeenCalledTimes(3);
});
