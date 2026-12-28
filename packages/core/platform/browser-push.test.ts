// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { startBrowserPush, useBrowserPush } from "./browser-push";
import { showSystemNotification } from "./system-notification";

const { request } = vi.hoisted(() => ({ request: vi.fn() }));
vi.mock("../api", () => ({ api: { browserPush: request } }));
vi.mock("../navigation/v1-layout-override", () => ({
  useV1LayoutOverrideStore: { getState: () => ({ classicByUserId: {} }) },
}));

const unsubscribe = vi.fn();
const sub = { endpoint: "https://web.push.apple.com/test", unsubscribe, toJSON: () => ({ endpoint: "test" }) };
const worker = {
  pushManager: { getSubscription: vi.fn(), subscribe: vi.fn(async () => sub) },
  showNotification: vi.fn(),
};
const alert = { slug: "source", itemId: "message", title: "Title", body: "Body", chatSessionId: "session" };
let stop: (() => void) | undefined;

beforeEach(() => {
  vi.stubGlobal("isSecureContext", true);
  vi.stubGlobal("Notification", class { static permission = "granted"; });
  vi.stubGlobal("navigator", { userAgent: "Browser", serviceWorker: { register: vi.fn(), ready: Promise.resolve(worker) } });
  vi.spyOn(document, "hasFocus").mockReturnValue(false);
  request.mockImplementation(async ({ action }) => ({ public_key: "key", active: action === "subscribe" }));
  worker.pushManager.getSubscription.mockResolvedValue(null);
});

afterEach(() => {
  stop?.();
  cleanup();
  vi.restoreAllMocks();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

it("does not auto-subscribe, and only suppresses live banners after registration", async () => {
  stop = startBrowserPush("member");
  const { result } = renderHook(useBrowserPush);
  await waitFor(() => expect(result.current.mode).toBe("available"));
  expect(worker.pushManager.subscribe).not.toHaveBeenCalled();
  await act(async () => { await result.current.toggle?.(); });
  expect(result.current.mode).toBe("active");
  showSystemNotification(alert);
  expect(worker.showNotification).not.toHaveBeenCalled();
  await act(async () => { await result.current.toggle?.(); });
  expect(unsubscribe).toHaveBeenCalledOnce();
  expect(result.current.mode).toBe("available");
  showSystemNotification(alert);
  showSystemNotification(alert);
  await waitFor(() => expect(worker.showNotification).toHaveBeenCalledOnce());
  expect(worker.showNotification).toHaveBeenCalledWith("Title", expect.objectContaining({
    data: expect.objectContaining({ path: "/source/chat?session=session" }),
  }));
});

it("removes a subscription which does not belong to this login", async () => {
  worker.pushManager.getSubscription.mockResolvedValue(sub);
  stop = startBrowserPush("other");
  await waitFor(() => expect(unsubscribe).toHaveBeenCalledOnce());
  expect(worker.pushManager.subscribe).not.toHaveBeenCalled();
});

it("rolls back a provider subscription after server rejection and offers retry", async () => {
  stop = startBrowserPush("member");
  const { result } = renderHook(useBrowserPush);
  await waitFor(() => expect(result.current.mode).toBe("available"));
  request.mockRejectedValueOnce(new Error("failed"));
  await act(async () => { await result.current.toggle?.(); });
  expect(unsubscribe).toHaveBeenCalledOnce();
  expect(result.current.mode).toBe("failed");
  await act(async () => { await result.current.toggle?.(); });
  expect(result.current.mode).toBe("available");
});

it("allows retry after dismissing the permission prompt without showing a network error", async () => {
  vi.stubGlobal("Notification", class { static permission = "default"; });
  worker.pushManager.subscribe.mockRejectedValueOnce(new DOMException("Dismissed", "NotAllowedError"));
  stop = startBrowserPush("member");
  const { result } = renderHook(useBrowserPush);
  await waitFor(() => expect(result.current.mode).toBe("available"));
  await act(async () => { await result.current.toggle?.(); });
  expect(result.current.mode).toBe("available");
  expect(result.current.busy).toBeFalsy();
  expect(request).toHaveBeenCalledTimes(1);
  expect(request).toHaveBeenCalledWith(expect.objectContaining({ action: "check" }));
});

it("keeps online banners when push is not configured", async () => {
  request.mockResolvedValue({ public_key: "", active: false });
  stop = startBrowserPush("member");
  const { result } = renderHook(useBrowserPush);
  await waitFor(() => expect(result.current.mode).toBe("online"));
  expect(result.current.toggle).toBeUndefined();
});

it("gives installation guidance outside the iPhone home screen", () => {
  vi.stubGlobal("navigator", { userAgent: "iPhone" });
  vi.stubGlobal("matchMedia", () => ({ matches: false }));
  stop = startBrowserPush("member");
  expect(renderHook(useBrowserPush).result.current.mode).toBe("install");
  expect(request).not.toHaveBeenCalled();
});
