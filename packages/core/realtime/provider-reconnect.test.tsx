/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { StoreApi, UseBoundStore } from "zustand";
import type { AuthState } from "../auth/store";
import type { StorageAdapter } from "../types";
import { issueKeys } from "../issues/queries";
import { WSProvider } from "./provider";
import { useWSReconnect } from "./hooks";

const workspaceState = {
  slug: "ws-slug-1" as string | null,
  wsId: "ws-1" as string | null,
  listeners: new Set<() => void>(),
};

vi.mock("../platform/workspace-storage", () => ({
  getCurrentSlug: () => workspaceState.slug,
  getCurrentWsId: () => workspaceState.wsId,
  subscribeToCurrentSlug: (listener: () => void) => {
    workspaceState.listeners.add(listener);
    return () => workspaceState.listeners.delete(listener);
  },
  createWorkspaceAwareStorage: (adapter: unknown) => adapter,
  registerForWorkspaceRehydration: () => {},
}));

vi.mock("../permissions/use-current-member", () => ({
  useIsGuest: () => false,
}));

vi.mock("../search-index/hooks", () => ({
  useLocalSearchIndexSync: () => {},
}));

vi.mock("../search-index/instance", () => ({
  forgetLocalSearchIndex: vi.fn(async () => undefined),
}));

vi.mock("../paths", () => ({
  useHasOnboarded: () => true,
  resolvePostAuthDestination: () => "/",
}));

class FakeWebSocket {
  static instances: FakeWebSocket[] = [];
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;

  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  readyState = FakeWebSocket.CONNECTING;
  sent: string[] = [];

  constructor(public readonly url: string) {
    FakeWebSocket.instances.push(this);
  }

  static latest(): FakeWebSocket {
    const inst = FakeWebSocket.instances[FakeWebSocket.instances.length - 1];
    if (!inst) throw new Error("No FakeWebSocket created");
    return inst;
  }

  openAndAuth() {
    this.readyState = FakeWebSocket.OPEN;
    this.onopen?.();
    this.onmessage?.({ data: JSON.stringify({ type: "auth_ack" }) });
  }

  send(frame: string) {
    this.sent.push(frame);
  }

  close() {
    if (this.readyState === FakeWebSocket.CLOSED) return;
    this.readyState = FakeWebSocket.CLOSED;
    this.onclose?.();
  }
}

function createAuthStore(): UseBoundStore<StoreApi<AuthState>> {
  const user = { id: "user-1", email: "dev@example.com", name: "Dev" };
  const state = { user } as unknown as AuthState;
  const hook = ((selector: (s: AuthState) => unknown) => selector(state)) as unknown as UseBoundStore<
    StoreApi<AuthState>
  >;
  hook.getState = () => state;
  hook.subscribe = () => () => {};
  return hook;
}

function createStorage(): StorageAdapter {
  const store = new Map<string, string>([["multica_token", "tok-1"]]);
  return {
    getItem: (key) => store.get(key) ?? null,
    setItem: (key, value) => {
      store.set(key, value);
    },
    removeItem: (key) => {
      store.delete(key);
    },
  };
}

function setVisibilityState(state: DocumentVisibilityState) {
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    value: state,
  });
}

function ReconnectListener({ onReconnect }: { onReconnect: () => void }) {
  useWSReconnect(onReconnect);
  return null;
}

describe("WSProvider visibility-aware reconnect", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.spyOn(Math, "random").mockReturnValue(0);
    FakeWebSocket.instances = [];
    vi.stubGlobal("WebSocket", FakeWebSocket as unknown as typeof WebSocket);
    setVisibilityState("visible");
    workspaceState.slug = "ws-slug-1";
    workspaceState.wsId = "ws-1";
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.useRealTimers();
    vi.unstubAllGlobals();
    setVisibilityState("visible");
  });

  it("defers reconnect invalidation while hidden and flushes once when tab becomes visible", () => {
    const qc = new QueryClient();
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");
    const onReconnect = vi.fn();

    render(
      <QueryClientProvider client={qc}>
        <WSProvider wsUrl="ws://example.test/ws" authStore={createAuthStore()} storage={createStorage()}>
          <ReconnectListener onReconnect={onReconnect} />
        </WSProvider>
      </QueryClientProvider>,
    );

    act(() => {
      FakeWebSocket.latest().openAndAuth();
    });
    invalidateSpy.mockClear();
    onReconnect.mockClear();

    // Hide the tab and drop the socket. Background tier 0 min delay is 10s.
    setVisibilityState("hidden");
    act(() => {
      FakeWebSocket.latest().close();
    });

    // `online` while hidden must not force a reconnect storm.
    act(() => {
      window.dispatchEvent(new Event("online"));
    });
    expect(FakeWebSocket.instances).toHaveLength(1);

    act(() => {
      vi.advanceTimersByTime(9_999);
    });
    expect(FakeWebSocket.instances).toHaveLength(1);

    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(FakeWebSocket.instances).toHaveLength(2);

    act(() => {
      FakeWebSocket.latest().openAndAuth();
    });

    // Connected in the background: no reconnect refetch yet.
    expect(onReconnect).not.toHaveBeenCalled();
    expect(invalidateSpy).not.toHaveBeenCalled();

    // Return to foreground: flushes deferred reconnect callback and invalidates workspace caches once.
    setVisibilityState("visible");
    act(() => {
      document.dispatchEvent(new Event("visibilitychange"));
    });

    expect(onReconnect).toHaveBeenCalledTimes(1);
    expect(invalidateSpy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: issueKeys.all("ws-1") }),
    );
  });
});
