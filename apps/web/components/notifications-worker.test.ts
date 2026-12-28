// @vitest-environment node
import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";
import { expect, it, vi } from "vitest";

const script = readFileSync(new URL("../public/notifications.js", import.meta.url), "utf8");

function load(origin: string, windows: object[] = []) {
  const handlers = new Map<string, (e: unknown) => void>();
  const openWindow = vi.fn();
  const showNotification = vi.fn();
  runInNewContext(script, { URL, MessageChannel, setTimeout, clearTimeout, self: {
    location: new URL(origin),
    addEventListener: handlers.set.bind(handlers),
    registration: { showNotification },
    clients: { matchAll: async () => windows, openWindow },
  } });
  async function emit(type: string, event: object) {
    let done: Promise<unknown> | undefined;
    handlers.get(type)!({ ...event, waitUntil: (p: Promise<unknown>) => { done = p; } });
    await done;
  }
  const click = (path: string) => emit("notificationclick", { notification: { close: vi.fn(), data: { path } } });
  return { emit, click, openWindow, showNotification };
}

it("routes through one open workspace without reloading it or opening another tab", async () => {
  const origin = "https://one.example.org";
  const login = { url: origin + "/login", focus: vi.fn(), postMessage: vi.fn() };
  const workspace = () => ({
    url: origin + "/dev/issues", focus: vi.fn(), navigate: vi.fn(),
    postMessage: vi.fn((message, ports?: MessagePort[]) => {
      if (message.type === "notification-ready") ports?.[0]?.postMessage(true);
    }),
  });
  const tabs = [workspace(), workspace()];
  const { click, openWindow } = load(origin, [login, ...tabs]);
  const path = "/dev/inbox?issue=1";
  await click(path);
  expect(openWindow).not.toHaveBeenCalled();
  expect(login.focus).not.toHaveBeenCalled();
  const focused = tabs.filter((tab) => tab.focus.mock.calls.length);
  expect(focused).toHaveLength(1);
  expect(focused[0]?.postMessage).toHaveBeenCalledWith({ type: "notification-open", path });
  expect(tabs.flatMap((tab) => tab.postMessage.mock.calls).filter(([m]) => m.path)).toHaveLength(1);
  for (const tab of tabs) expect(tab.navigate).not.toHaveBeenCalled();
});

it("falls back to a new window if no page has a notification bridge", async () => {
  const origin = "https://one.example.org";
  const login = { url: origin + "/login", focus: vi.fn(), postMessage: vi.fn() };
  const { click, openWindow } = load(origin, [login]);
  await click("/dev/chat?session=2");
  expect(login.focus).not.toHaveBeenCalled();
  expect(openWindow).toHaveBeenCalledWith(origin + "/dev/chat?session=2");
});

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
