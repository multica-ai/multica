// @vitest-environment jsdom

import { act, cleanup, render } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createAuthStore, registerAuthStore } from "../auth";
import { createChatStore, registerChatStore } from "../chat";
import { defaultStorage } from "../platform/storage";
import { setCurrentWorkspace } from "../platform/workspace-storage";
import { issueKeys } from "../issues/queries";
import { workspaceWorkingAgentsKeys } from "../agents/queries";
import { inboxKeys } from "../inbox/queries";
import { configStore } from "../config";
import { bindBulkRouteLookup } from "../query-client";
import { workspaceKeys } from "../workspace/queries";
import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import {
  DISCONNECTED_WORKSPACE_REFRESH_MS,
  WSProvider,
} from "./provider";

class FakeWebSocket {
  static OPEN = 1;
  static CLOSED = 3;
  static instances: FakeWebSocket[] = [];
  readyState = 0;
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  send = vi.fn();
  close = vi.fn(() => {
    this.readyState = FakeWebSocket.CLOSED;
  });
  constructor(public url: string) {
    FakeWebSocket.instances.push(this);
  }
}

vi.mock("../permissions/use-current-member", () => ({
  useIsGuest: () => false,
}));

const searchIndex = vi.hoisted(() => ({
  attach: vi.fn(),
  detach: vi.fn(),
  prune: vi.fn(),
  poke: vi.fn(),
  setPageState: vi.fn(),
}));
vi.mock("../search-index/instance", () => ({ getLocalSearchIndex: () => searchIndex }));

const listWorkspaces = vi.fn();

const WS_ID = "ws-fallback-1";
const WS_SLUG = "acme-fallback";

function ActiveWorkspaceViews({
  issuesFn,
  workingFn,
  inboxFn,
  erroredFn,
}: {
  issuesFn: () => Promise<unknown>;
  workingFn: () => Promise<unknown>;
  inboxFn: () => Promise<unknown>;
  erroredFn: () => Promise<unknown>;
}) {
  useQuery({ queryKey: issueKeys.list(WS_ID), queryFn: issuesFn });
  useQuery({ queryKey: workspaceWorkingAgentsKeys.list(WS_ID), queryFn: workingFn });
  useQuery({ queryKey: inboxKeys.list(WS_ID), queryFn: inboxFn });
  useQuery({ queryKey: issueKeys.detail(WS_ID, "broken-id"), queryFn: erroredFn });
  return null;
}

describe("WSProvider disconnected workspace fallback polling", () => {
  const OriginalWebSocket = globalThis.WebSocket;

  beforeEach(() => {
    vi.useFakeTimers();
    FakeWebSocket.instances = [];
    vi.stubGlobal("WebSocket", FakeWebSocket);
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "visible",
    });
    setCurrentWorkspace(WS_SLUG, WS_ID);
    searchIndex.attach.mockClear();
    listWorkspaces.mockReset().mockResolvedValue([{ id: WS_ID, slug: WS_SLUG, issue_prefix: "LRO" }]);
    setApiInstance({ listWorkspaces } as unknown as ApiClient);
  });

  afterEach(() => {
    cleanup();
    setCurrentWorkspace(null, null);
    vi.stubGlobal("WebSocket", OriginalWebSocket);
    vi.useRealTimers();
  });

  it("refreshes active non-errored workspace projections when WS stays disconnected and stops once authenticated", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { staleTime: Infinity, retry: false } },
    });
    const authStore = createAuthStore({
      api: {} as ApiClient,
      storage: defaultStorage,
    });
    registerAuthStore(authStore);
    registerChatStore(createChatStore({ storage: defaultStorage }));
    authStore.setState({
      user: {
        id: "user-1",
        email: "u@example.com",
        name: "User",
        avatar_url: null,
        onboarded_at: "2026-01-01T00:00:00Z",
        onboarding_questionnaire: {},
        language: "en",
        profile_description: "",
        timezone: null,
        created_at: "2026-01-01T00:00:00Z",
        updated_at: "2026-01-01T00:00:00Z",
      },
    });
    const issuesFn = vi.fn().mockResolvedValue([]);
    const workingFn = vi.fn().mockResolvedValue([]);
    const inboxFn = vi.fn().mockResolvedValue([]);
    const erroredFn = vi.fn().mockRejectedValue(new Error("503"));

    render(
      <QueryClientProvider client={qc}>
        <WSProvider
          wsUrl="ws://example.test/ws"
          authStore={authStore}
          storage={defaultStorage}
          cookieAuth
        >
          <ActiveWorkspaceViews
            issuesFn={issuesFn}
            workingFn={workingFn}
            inboxFn={inboxFn}
            erroredFn={erroredFn}
          />
        </WSProvider>
      </QueryClientProvider>,
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(issuesFn).toHaveBeenCalledTimes(1);
    expect(workingFn).toHaveBeenCalledTimes(1);
    expect(inboxFn).toHaveBeenCalledTimes(1);
    expect(erroredFn).toHaveBeenCalledTimes(1);
    expect(searchIndex.attach).toHaveBeenLastCalledWith(expect.objectContaining({ issuePrefix: "LRO" }));

    // Another admin changes the issue prefix; no event can reach this tab.
    listWorkspaces.mockResolvedValue([{ id: WS_ID, slug: WS_SLUG, issue_prefix: "AIWORK" }]);

    // Socket never opens -> fallback poller refreshes after DISCONNECTED_WORKSPACE_REFRESH_MS
    await act(async () => {
      await vi.advanceTimersByTimeAsync(DISCONNECTED_WORKSPACE_REFRESH_MS);
    });
    expect(issuesFn).toHaveBeenCalledTimes(2);
    expect(workingFn).toHaveBeenCalledTimes(2);
    expect(inboxFn).toHaveBeenCalledTimes(2);
    expect(listWorkspaces).toHaveBeenCalledTimes(2);
    // Local search names issues with the new prefix without a reconnect.
    // React Query notifies observers on a timer of its own after the refetch.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(searchIndex.attach).toHaveBeenLastCalledWith(expect.objectContaining({ issuePrefix: "AIWORK" }));
    // Errored queries are never looped.
    expect(erroredFn).toHaveBeenCalledTimes(1);

    // Authenticate the socket -> status becomes connected, fallback polling stops.
    const sock = FakeWebSocket.instances[0]!;
    await act(async () => {
      sock.readyState = FakeWebSocket.OPEN;
      sock.onopen?.();
      await vi.advanceTimersByTimeAsync(0);
    });
    const issuesAfterConnect = issuesFn.mock.calls.length;
    const workingAfterConnect = workingFn.mock.calls.length;

    await act(async () => {
      await vi.advanceTimersByTimeAsync(DISCONNECTED_WORKSPACE_REFRESH_MS * 3);
    });
    expect(issuesFn).toHaveBeenCalledTimes(issuesAfterConnect);
    expect(workingFn).toHaveBeenCalledTimes(workingAfterConnect);
  });
});

describe("WSProvider on the bulk API address", () => {
  afterEach(() => {
    cleanup();
    setCurrentWorkspace(null, null);
    configStore.getState().setBulkApiUrl("");
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it("moves an open socket back once the server stops publishing the address", async () => {
    vi.useFakeTimers();
    FakeWebSocket.instances = [];
    vi.stubGlobal("WebSocket", FakeWebSocket);
    setCurrentWorkspace(WS_SLUG, WS_ID);
    const workspaces = [{ id: WS_ID, slug: WS_SLUG, feature_flags: { bulk_api_route: true } }];
    setApiInstance({ listWorkspaces: async () => workspaces } as unknown as ApiClient);
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
    qc.setQueryData(workspaceKeys.list(), workspaces);
    const unbind = bindBulkRouteLookup(qc);
    configStore.getState().setBulkApiUrl("https://bulk.example.test");
    const authStore = createAuthStore({ api: {} as ApiClient, storage: defaultStorage });
    registerAuthStore(authStore);
    registerChatStore(createChatStore({ storage: defaultStorage }));
    authStore.setState({ user: { id: "user-1" } as never });

    render(
      <QueryClientProvider client={qc}>
        <WSProvider
          wsUrl="wss://api.example.test/ws"
          authStore={authStore}
          storage={defaultStorage}
          cookieAuth
        >
          {null}
        </WSProvider>
      </QueryClientProvider>,
    );
    const socket = FakeWebSocket.instances[0]!;
    expect(new URL(socket.url).host).toBe("bulk.example.test");
    socket.close.mockImplementation(() => socket.onclose?.());

    await act(async () => {
      socket.readyState = FakeWebSocket.OPEN;
      socket.onopen?.();
      configStore.getState().setBulkApiUrl("");
      await vi.advanceTimersByTimeAsync(3_000);
    });
    expect(FakeWebSocket.instances).toHaveLength(2);
    expect(new URL(FakeWebSocket.instances[1]!.url).host).toBe("api.example.test");
    unbind();
  });
});
