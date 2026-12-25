// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { configStore } from "../config";
import { setCurrentWorkspace } from "../platform/workspace-storage";
import { bindBulkRouteLookup, createQueryClient } from "../query-client";
import { workspaceKeys } from "../workspace/queries";
import { BULK_ROUTE_SUSPEND_MS, BULK_ROUTE_TIMEOUT_MS } from "./bulk-route";
import { ApiClient } from "./client";
import { setApiRequestObserver } from "./request-observer";
import { WSClient } from "./ws-client";

const NORMAL = "https://api.example.test";
const BULK = "https://bulk.example.test";

let unbind: () => void;
let clock = Date.UTC(2026, 0, 1);

beforeEach(() => {
  // Start each test past any suspension the previous one left behind.
  clock += 2 * BULK_ROUTE_SUSPEND_MS;
  vi.useFakeTimers({ now: clock });
  const qc = createQueryClient();
  qc.setQueryData(workspaceKeys.list(), [
    { id: "ws-on", slug: "on", feature_flags: { bulk_api_route: true } },
    { id: "ws-off", slug: "off", feature_flags: { bulk_api_route: false } },
  ]);
  unbind = bindBulkRouteLookup(qc);
  setCurrentWorkspace("on", "ws-on");
  configStore.getState().setBulkApiUrl(BULK);
});

afterEach(() => {
  unbind();
  setCurrentWorkspace(null, null);
  configStore.getState().setBulkApiUrl("");
  setApiRequestObserver(null);
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

function stubFetch(handler: (url: string, init: RequestInit) => Promise<Response>) {
  const fetchMock = vi.fn(handler);
  vi.stubGlobal("fetch", fetchMock);
  return { urls: () => fetchMock.mock.calls.map(([url]) => url) };
}

const ok = async () => Response.json([]);
const bulkDown = async (url: string) => {
  if (url.startsWith(BULK)) throw new TypeError("Failed to fetch");
  return Response.json([]);
};

describe("bulk API route for reads", () => {
  it.each([
    "/api/inbox",
    "/api/inbox?fresh=1",
    "/api/agents?workspace_id=ws-on&include_archived=true",
    "/api/agents/a1/tasks?limit=50",
    "/api/issues/i1/timeline",
    "/api/tasks/t1/messages",
    "/api/agent-task-snapshot",
    "/api/chat/sessions/s1/messages/page?limit=50",
  ])("sends GET %s to the bulk address", async (path) => {
    const { urls } = stubFetch(ok);
    await new ApiClient(NORMAL).request(path);
    expect(urls()).toEqual([`${BULK}${path}`]);
  });

  it.each([
    ["GET", "/api/inbox/unread-summary"],
    ["GET", "/api/inbox/archived/page"],
    ["GET", "/api/agents/a1"],
    ["GET", "/api/issues/i1"],
    ["GET", "/api/chat/sessions/s1/messages"],
    ["GET", "/api/config"],
    ["GET", "/api/me"],
    ["POST", "/api/agents"],
    ["DELETE", "/api/tasks/t1/messages"],
    ["POST", "/auth/logout"],
  ])("keeps %s %s on the normal address", async (method, path) => {
    const { urls } = stubFetch(ok);
    await new ApiClient(NORMAL).request(path, { method });
    expect(urls()).toEqual([`${NORMAL}${path}`]);
  });

  it("uses the normal address without the setting, the flag or a workspace", async () => {
    const { urls } = stubFetch(ok);
    const client = new ApiClient(NORMAL);
    setCurrentWorkspace("off", "ws-off");
    await client.listInbox();
    setCurrentWorkspace(null, null);
    await client.listInbox();
    setCurrentWorkspace("on", "ws-on");
    configStore.getState().setBulkApiUrl(undefined);
    await client.listInbox();
    expect(urls()).toEqual(Array(3).fill(`${NORMAL}/api/inbox`));
  });

  it("falls back on a network failure and leaves the bulk address alone for a while", async () => {
    const { urls } = stubFetch(bulkDown);
    const onEnd = vi.fn();
    setApiRequestObserver({ onStart: vi.fn(), onEnd });
    const client = new ApiClient(NORMAL);

    await expect(client.listInbox()).resolves.toEqual([]);
    expect(urls()).toEqual([`${BULK}/api/inbox`, `${NORMAL}/api/inbox`]);
    expect(onEnd).toHaveBeenCalledTimes(1);
    expect(onEnd).toHaveBeenCalledWith(expect.objectContaining({ status: 200, error: null }));

    await client.listInbox();
    expect(urls()).toHaveLength(3);
    expect(urls()[2]).toBe(`${NORMAL}/api/inbox`);

    vi.setSystemTime(Date.now() + BULK_ROUTE_SUSPEND_MS);
    await client.listInbox();
    expect(urls()[3]).toBe(`${BULK}/api/inbox`);
  });

  it("falls back when the bulk address never answers", async () => {
    const { urls } = stubFetch((url, init) =>
      url.startsWith(NORMAL)
        ? ok()
        : new Promise((_, reject) => {
            init.signal!.addEventListener("abort", () => reject(init.signal!.reason));
          }),
    );
    const result = new ApiClient(NORMAL).listInbox();
    await vi.advanceTimersByTimeAsync(BULK_ROUTE_TIMEOUT_MS);
    await expect(result).resolves.toEqual([]);
    expect(urls()).toEqual([`${BULK}/api/inbox`, `${NORMAL}/api/inbox`]);
  });

  it("keeps using the bulk address when the whole network was down", async () => {
    const { urls } = stubFetch(async () => {
      throw new TypeError("Failed to fetch");
    });
    const client = new ApiClient(NORMAL);
    await expect(client.listInbox()).rejects.toThrow("Failed to fetch");
    await expect(client.listInbox()).rejects.toThrow("Failed to fetch");
    expect(urls()[2]).toBe(`${BULK}/api/inbox`);
  });

  it.each([401, 404, 429, 500, 503])("does not retry HTTP %i", async (status) => {
    const { urls } = stubFetch(async () => Response.json({ error: "no" }, { status }));
    const onUnauthorized = vi.fn();
    const client = new ApiClient(NORMAL, { onUnauthorized });
    await expect(client.listInbox()).rejects.toMatchObject({ status });
    expect(urls()).toEqual([`${BULK}/api/inbox`]);
    expect(onUnauthorized).toHaveBeenCalledTimes(status === 401 ? 1 : 0);
  });

  it("does not retry a request its caller cancelled", async () => {
    const { urls } = stubFetch(
      (_url, init) =>
        new Promise((_, reject) => {
          init.signal!.addEventListener("abort", () => reject(init.signal!.reason));
        }),
    );
    const controller = new AbortController();
    const result = new ApiClient(NORMAL).listInbox(controller.signal);
    controller.abort();
    await expect(result).rejects.toMatchObject({ name: "AbortError" });
    expect(urls()).toEqual([`${BULK}/api/inbox`]);
  });
});

describe("bulk API route for the realtime socket", () => {
  class FakeWebSocket {
    static OPEN = 1;
    static all: FakeWebSocket[] = [];
    readyState = 0;
    onopen: (() => void) | null = null;
    onmessage: ((event: { data: string }) => void) | null = null;
    onclose: (() => void) | null = null;
    onerror: (() => void) | null = null;
    send = vi.fn();
    constructor(public url: string) {
      FakeWebSocket.all.push(this);
    }
    open() {
      this.readyState = 1;
      this.onopen?.();
    }
    close() {
      this.readyState = 3;
      this.onclose?.();
    }
  }

  const hosts = () => FakeWebSocket.all.map(({ url }) => new URL(url).host);
  const latest = () => FakeWebSocket.all.at(-1)!;
  const connect = () => {
    const client = new WSClient("wss://api.example.test/ws", { cookieAuth: true });
    client.setAuth(null, "on");
    client.connect();
    return client;
  };
  // Past the first two backoff delays, short of the handshake limit.
  const nextAttempt = () => vi.advanceTimersByTime(3_000);

  beforeEach(() => {
    FakeWebSocket.all = [];
    vi.stubGlobal("WebSocket", FakeWebSocket);
  });

  it("connects to /ws on the bulk address, and again after a drop", () => {
    const client = connect();
    const url = new URL(latest().url);
    expect(`${url.origin}${url.pathname}`).toBe("wss://bulk.example.test/ws");
    expect(url.searchParams.get("workspace_slug")).toBe("on");

    latest().open();
    client.drop();
    nextAttempt();
    expect(hosts()).toEqual(["bulk.example.test", "bulk.example.test"]);
    client.disconnect();
  });

  it("uses the normal address without the setting", () => {
    configStore.getState().setBulkApiUrl("");
    connect().disconnect();
    expect(hosts()).toEqual(["api.example.test"]);
  });

  it("reconnects to the normal address after a failed handshake and stays there", () => {
    const client = connect();
    latest().close();
    nextAttempt();
    expect(hosts()).toEqual(["bulk.example.test", "api.example.test"]);

    latest().open();
    expect(client.getStatus()).toBe("connected");
    client.drop();
    nextAttempt();
    expect(hosts()[2]).toBe("api.example.test");
    client.disconnect();
  });

  it("gives up on a handshake that never finishes", () => {
    const client = connect();
    vi.advanceTimersByTime(BULK_ROUTE_TIMEOUT_MS + 2_000);
    expect(hosts()).toEqual(["bulk.example.test", "api.example.test"]);
    client.disconnect();
  });

  it("returns to the bulk address when both failed because the network was down", () => {
    const client = connect();
    latest().close();
    nextAttempt();
    latest().close();
    nextAttempt();
    expect(hosts()).toEqual(["bulk.example.test", "api.example.test", "bulk.example.test"]);
    client.disconnect();
  });

  it("moves an open socket back when the address is removed", () => {
    const client = connect();
    latest().open();
    configStore.getState().setBulkApiUrl("");
    client.leaveBulkRoute();
    nextAttempt();
    expect(hosts()).toEqual(["bulk.example.test", "api.example.test"]);

    latest().open();
    client.leaveBulkRoute();
    nextAttempt();
    expect(hosts()).toHaveLength(2);
    client.disconnect();
  });
});
