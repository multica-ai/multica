// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import { LocalSearchIndexClient, type SearchIndexApi, type WorkerChannel } from "./client";
import type { TabMessage, WorkerMessage } from "./protocol";
import { deleteSearchIndexDatabases, type SearchIndexDatabaseOwner } from "./store";

vi.mock("./store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./store")>()),
  deleteSearchIndexDatabases: vi.fn(async () => undefined),
}));

/** The owners the last deleteSearchIndexDatabases call would delete. */
function deletedAmong(owners: SearchIndexDatabaseOwner[]): string[] {
  const shouldDelete = vi.mocked(deleteSearchIndexDatabases).mock.calls.at(-1)![0];
  return owners.filter(shouldDelete).map((o) => `${o.userId}:${o.workspaceId}`);
}

const target = { userId: "user", workspaceId: "ws", workspaceSlug: "acme" };

function fakeChannel() {
  const posted: TabMessage[] = [];
  let deliver: (message: WorkerMessage) => void = () => undefined;
  let fail: () => void = () => undefined;
  const channel: WorkerChannel = {
    post: (message) => posted.push(message),
    onMessage: (handler) => {
      deliver = handler;
    },
    onError: (handler) => {
      fail = handler;
    },
  };
  return { channel, posted, deliver: (m: WorkerMessage) => deliver(m), fail: () => fail() };
}

function fakeApi(): SearchIndexApi {
  return {
    getSearchIndexManifest: vi.fn(async () => ({
      cursor: "c1",
      issue_count: 0,
      comment_count: 0,
      project_count: 0,
      text_bytes: 0,
    })),
    getSearchIndexSnapshot: vi.fn(),
    getSearchIndexChanges: vi.fn(async () => {
      throw new ApiError("workspace not found", 404, "Not Found");
    }),
  };
}

afterEach(() => {
  vi.useRealTimers();
  vi.mocked(deleteSearchIndexDatabases).mockClear();
});

describe("LocalSearchIndexClient", () => {
  it("answers null everywhere when no worker can start", async () => {
    const client = new LocalSearchIndexClient(fakeApi, () => null);
    client.attach(target);
    expect(client.isServing()).toBe(false);
    expect(await client.searchIssues({ q: "anything" })).toBeNull();
    await expect(client.wipe()).resolves.toBeUndefined();
  });

  it("searches locally only once the worker reports the workspace is serving", async () => {
    const worker = fakeChannel();
    const client = new LocalSearchIndexClient(fakeApi, () => worker.channel);
    client.attach(target);
    expect(worker.posted[0]).toEqual({ type: "attach", target });
    expect(await client.searchIssues({ q: "early" })).toBeNull();

    worker.deliver({ type: "hello" });
    worker.deliver({ type: "serving", key: "user:ws", serving: true, table: false });
    expect(client.isServing()).toBe(true);

    const pending = client.searchIssues({ q: "needle", limit: 5, include_closed: true });
    const request = worker.posted.at(-1);
    expect(request).toMatchObject({ type: "search", kind: "issues", params: { q: "needle", limit: 5, include_closed: true } });
    worker.deliver({ type: "search-result", id: (request as { id: number }).id, result: { issues: [] } });
    expect(await pending).toEqual({ issues: [] });
  });

  it("gives up on a slow search so the caller can ask the server", async () => {
    vi.useFakeTimers();
    const worker = fakeChannel();
    const client = new LocalSearchIndexClient(fakeApi, () => worker.channel);
    client.attach(target);
    worker.deliver({ type: "hello" });
    worker.deliver({ type: "serving", key: "user:ws", serving: true, table: false });

    const pending = client.searchIssues({ q: "slow" });
    await vi.advanceTimersByTimeAsync(2_000);
    expect(await pending).toBeNull();
  });

  it("ignores serving updates for another workspace and resets on retarget", () => {
    const worker = fakeChannel();
    const client = new LocalSearchIndexClient(fakeApi, () => worker.channel);
    client.attach(target);
    worker.deliver({ type: "hello" });
    worker.deliver({ type: "serving", key: "user:other", serving: true, table: false });
    expect(client.isServing()).toBe(false);

    worker.deliver({ type: "serving", key: "user:ws", serving: true, table: false });
    client.attach({ ...target, workspaceId: "ws2", workspaceSlug: "beta" });
    expect(client.isServing()).toBe(false);
  });

  it("runs the worker's requests through the API with the workspace slug", async () => {
    const api = fakeApi();
    const worker = fakeChannel();
    const client = new LocalSearchIndexClient(() => api, () => worker.channel);
    client.attach(target);

    worker.deliver({ type: "fetch", id: 1, op: "manifest", workspaceSlug: "acme", params: {} });
    worker.deliver({ type: "fetch", id: 2, op: "changes", workspaceSlug: "acme", params: { cursor: "c1", limit: 10 } });
    await vi.waitFor(() => expect(worker.posted.filter((m) => m.type === "fetch-result")).toHaveLength(2));

    expect(api.getSearchIndexManifest).toHaveBeenCalledWith({ workspaceSlug: "acme" });
    expect(api.getSearchIndexChanges).toHaveBeenCalledWith({ workspaceSlug: "acme", cursor: "c1", limit: 10 });
    const results = worker.posted.filter((m) => m.type === "fetch-result");
    expect(results).toContainEqual(expect.objectContaining({ id: 1, ok: true }));
    expect(results).toContainEqual(expect.objectContaining({ id: 2, ok: false, status: 404 }));
  });

  it("stops using a worker that failed", async () => {
    const worker = fakeChannel();
    const client = new LocalSearchIndexClient(fakeApi, () => worker.channel);
    client.attach(target);
    worker.deliver({ type: "hello" });
    worker.deliver({ type: "serving", key: "user:ws", serving: true, table: false });

    worker.fail();
    expect(client.isServing()).toBe(false);
    expect(await client.searchIssues({ q: "after failure" })).toBeNull();
  });

  it("stops treating searches as local when the worker cannot answer", async () => {
    const worker = fakeChannel();
    const client = new LocalSearchIndexClient(fakeApi, () => worker.channel);
    client.attach(target);
    worker.deliver({ type: "hello" });
    worker.deliver({ type: "serving", key: "user:ws", serving: true, table: false });

    const pending = client.searchIssues({ q: "lost" });
    const request = worker.posted.at(-1) as { id: number };
    worker.deliver({ type: "search-result", id: request.id, result: null });
    expect(await pending).toBeNull();
    // Back to the debounced server path until the worker reports serving.
    expect(client.isServing()).toBe(false);
  });

  it("forgets a workspace through the worker and on disk", async () => {
    const worker = fakeChannel();
    const client = new LocalSearchIndexClient(fakeApi, () => worker.channel);
    client.attach(target);
    worker.deliver({ type: "hello" });
    worker.deliver({ type: "serving", key: "user:ws", serving: true, table: false });

    await client.forget("ws");

    expect(worker.posted.at(-1)).toEqual({ type: "forget", workspaceId: "ws" });
    expect(deletedAmong([
      { userId: "user", workspaceId: "ws" },
      { userId: "other", workspaceId: "ws" },
      { userId: "user", workspaceId: "ws2" },
    ])).toEqual(["user:ws", "other:ws"]);
    expect(client.isServing()).toBe(false);
  });

  it("prunes through the worker when it is up, and on disk otherwise", async () => {
    const worker = fakeChannel();
    const client = new LocalSearchIndexClient(fakeApi, () => worker.channel);
    client.attach(target);

    // Before the worker says hello: the tab prunes itself, sparing what it shows.
    await client.prune("user", ["ws2"]);
    expect(deletedAmong([
      { userId: "user", workspaceId: "ws" },
      { userId: "user", workspaceId: "ws2" },
      { userId: "user", workspaceId: "gone" },
      { userId: "other", workspaceId: "ws2" },
    ])).toEqual(["user:gone", "other:ws2"]);

    worker.deliver({ type: "hello" });
    vi.mocked(deleteSearchIndexDatabases).mockClear();
    await client.prune("user", ["ws", "ws2"]);
    expect(worker.posted.at(-1)).toEqual({ type: "prune", userId: "user", workspaceIds: ["ws", "ws2"] });
    expect(deleteSearchIndexDatabases).not.toHaveBeenCalled();
  });

  describe("issue table", () => {
    function servingTable() {
      const worker = fakeChannel();
      const client = new LocalSearchIndexClient(fakeApi, () => worker.channel);
      client.attach(target);
      worker.deliver({ type: "hello" });
      worker.deliver({ type: "serving", key: "user:ws", serving: true, table: true });
      return { worker, client };
    }

    it("catches up only when a table query needs it, and stays behind until a catch-up lands", async () => {
      const { worker, client } = servingTable();
      expect(client.isTableServing("ws")).toBe(true);
      expect(client.isTableServing("other-ws")).toBe(false);
      // Attaching counts as behind: another tab's worker may have kept the copy.
      const first = client.awaitFresh();
      const sync = worker.posted.at(-1) as { type: string; id: number };
      expect(sync.type).toBe("sync");
      worker.deliver({ type: "synced", id: sync.id, key: "user:ws", table: true });
      await expect(first).resolves.toBe(true);
      await expect(client.awaitFresh()).resolves.toBe(true);
      expect(worker.posted.filter((m) => m.type === "sync")).toHaveLength(1);

      // A write only marks the copy behind (and pokes the background catch-up).
      client.markDirty();
      expect(worker.posted.at(-1)).toEqual({ type: "poke" });
      const second = client.awaitFresh();
      const next = worker.posted.at(-1) as { type: string; id: number };
      expect(next.type).toBe("sync");
      // A reply for another workspace does not count.
      worker.deliver({ type: "synced", id: next.id, key: "user:elsewhere", table: true });
      await expect(second).resolves.toBe(false);
    });

    it("falls back when a catch-up it waits for fails, or a table answer is slow", async () => {
      vi.useFakeTimers();
      const { worker, client } = servingTable();
      const fresh = client.awaitFresh();
      const sync = worker.posted.at(-1) as { id: number };
      await vi.advanceTimersByTimeAsync(3_500);
      await expect(fresh).resolves.toBe(false);
      // Still behind: a later query does not answer from the copy either,
      // until the slow catch-up lands.
      await expect(client.awaitFresh()).resolves.toBe(false);
      worker.deliver({ type: "synced", id: sync.id, key: "user:ws", table: true });
      await vi.advanceTimersByTimeAsync(0);
      await expect(client.awaitFresh()).resolves.toBe(true);

      const ctx = { userId: "user", issuePrefix: "MUL", statuses: [], labels: [], myAgentIds: [], mySquadIds: [] };
      const request = {
        op: "facets" as const,
        request: { query: { scope: { kind: "workspace" as const }, filters: {}, sort: { field: "position" as const, direction: "asc" as const } }, facets: [] },
      };
      const answer = client.queryTable("ws", request, ctx, false);
      expect(worker.posted.at(-1)).toMatchObject({ type: "table", continuation: false });
      await vi.advanceTimersByTimeAsync(3_500);
      await expect(answer).resolves.toBeNull();
    });

    it("tells listeners when the copy changed without this tab asking", () => {
      const { worker, client } = servingTable();
      const listener = vi.fn();
      const unsubscribe = client.onChanged(listener);
      worker.deliver({ type: "changed", key: "other:ws" });
      expect(listener).not.toHaveBeenCalled();
      worker.deliver({ type: "changed", key: "user:ws" });
      expect(listener).toHaveBeenCalledTimes(1);
      unsubscribe();
      worker.deliver({ type: "changed", key: "user:ws" });
      expect(listener).toHaveBeenCalledTimes(1);
    });
  });
});
