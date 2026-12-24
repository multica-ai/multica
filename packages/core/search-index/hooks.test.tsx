// @vitest-environment jsdom
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { WSClient, WSConnectionStatus } from "../api/ws-client";
import type { Workspace } from "../types";
import { workspaceKeys } from "../workspace/queries";
import { useLocalSearchIndexSync } from "./hooks";

const index = vi.hoisted(() => ({
  attach: vi.fn(),
  detach: vi.fn(),
  prune: vi.fn(),
  poke: vi.fn(),
  setPageState: vi.fn(),
}));
vi.mock("./instance", () => ({ getLocalSearchIndex: () => index }));

const workspace = (issue_prefix: string) => [{ id: "ws", slug: "acme", issue_prefix } as Workspace];
const attached = { userId: "user", workspaceId: "ws", workspaceSlug: "acme" };

function fakeWs() {
  const handlers = new Map<string, (payload: unknown) => void>();
  let status: WSConnectionStatus = "connecting";
  let onStatus = () => {};
  let onReconnect = () => {};
  const client = {
    on: (event: string, handler: (payload: unknown) => void) => {
      handlers.set(event, handler);
      return () => handlers.delete(event);
    },
    onReconnect: (callback: () => void) => {
      onReconnect = callback;
      return () => {};
    },
    getStatus: () => status,
    onStatusChange: (listener: () => void) => {
      onStatus = listener;
      return () => {};
    },
  } as unknown as WSClient;
  return {
    client,
    emit: (event: string, payload: unknown = {}) => handlers.get(event)?.(payload),
    reconnect: () => onReconnect(),
    setStatus: (next: WSConnectionStatus) => {
      status = next;
      onStatus();
    },
  };
}

function setVisibility(value: DocumentVisibilityState): void {
  Object.defineProperty(document, "visibilityState", { configurable: true, value });
  document.dispatchEvent(new Event("visibilitychange"));
}

function render(initial: { ws?: WSClient; isGuest?: boolean } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  qc.setQueryData(workspaceKeys.list(), workspace("LRO"));
  const view = renderHook(
    ({ ws, isGuest }: { ws?: WSClient; isGuest?: boolean }) =>
      useLocalSearchIndexSync(ws ?? null, "user", "ws", "acme", isGuest ?? false),
    {
      initialProps: initial,
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={qc}>{children}</QueryClientProvider>
      ),
    },
  );
  return { qc, ...view };
}

beforeEach(() => {
  setVisibility("visible");
  vi.clearAllMocks();
});

afterEach(() => {
  setVisibility("visible");
});

it("reattaches with the new issue prefix when the workspace list changes it", async () => {
  const { qc } = render();
  expect(index.attach.mock.calls).toEqual([[{ ...attached, issuePrefix: "LRO" }]]);

  act(() => {
    qc.setQueryData(workspaceKeys.list(), workspace("AIWORK"));
  });
  await waitFor(() => expect(index.attach).toHaveBeenCalledTimes(2));
  expect(index.attach).toHaveBeenLastCalledWith({ ...attached, issuePrefix: "AIWORK" });
});

it("tells the worker whether the page is visible and realtime is connected", () => {
  const ws = fakeWs();
  render({ ws: ws.client });
  expect(index.setPageState).toHaveBeenLastCalledWith({ visible: true, live: false });

  ws.setStatus("connected");
  expect(index.setPageState).toHaveBeenLastCalledWith({ visible: true, live: true });

  setVisibility("hidden");
  expect(index.setPageState).toHaveBeenLastCalledWith({ visible: false, live: true });

  ws.setStatus("reconnecting");
  expect(index.setPageState).toHaveBeenLastCalledWith({ visible: false, live: false });
});

it("reports no realtime connection for a guest, who has no client", () => {
  render({ isGuest: true });
  setVisibility("hidden");
  expect(index.setPageState).toHaveBeenLastCalledWith({ visible: false, live: false });
});

it("catches up at once when the page is shown, not when it is hidden", () => {
  render();
  setVisibility("hidden");
  expect(index.poke).not.toHaveBeenCalled();
  setVisibility("visible");
  expect(index.poke.mock.calls).toEqual([[{ now: true }]]);
});

it("pokes for content events and reconnects, and at once only for this user's own membership", () => {
  const ws = fakeWs();
  render({ ws: ws.client });
  ws.emit("issue:updated");
  ws.emit("project:members_changed");
  ws.emit("project:access_revoked");
  ws.reconnect();
  expect(index.poke.mock.calls).toEqual([[], [], [], []]);

  index.poke.mockClear();
  ws.emit("member:updated", { member: { user_id: "someone-else" } });
  expect(index.poke).not.toHaveBeenCalled();
  ws.emit("member:updated", { member: { user_id: "user" } });
  expect(index.poke.mock.calls).toEqual([[{ now: true }]]);
});

it("reattaches, which catches up, when the user becomes a guest or a member", () => {
  const { rerender } = render({ isGuest: true });
  expect(index.attach).toHaveBeenCalledTimes(1);
  rerender({ isGuest: false });
  expect(index.detach).toHaveBeenCalledTimes(1);
  expect(index.attach).toHaveBeenCalledTimes(2);
});
