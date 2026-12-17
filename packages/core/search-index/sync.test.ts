// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryIndexStore, SEARCH_INDEX_SCHEMA_VERSION } from "./store";
import { IndexFetchError, WorkspaceIndex, type WorkspaceIndexOptions } from "./sync";
import { FakeServer, commentRecord, issueRecord } from "./testing";

let clock = 1_000_000;
const indexes: WorkspaceIndex[] = [];

function makeIndex(server: FakeServer, store = new MemoryIndexStore(), options: Partial<WorkspaceIndexOptions> = {}) {
  const index = new WorkspaceIndex("user:ws", store, server, {
    pollIntervalMs: 60 * 60 * 1000,
    syncDebounceMs: 60 * 60 * 1000,
    retryBaseMs: 60 * 60 * 1000,
    now: () => clock,
    ...options,
  });
  indexes.push(index);
  return { index, store };
}

async function started(index: WorkspaceIndex): Promise<void> {
  await index.start();
}

afterEach(async () => {
  await Promise.all(indexes.splice(0).map((index) => index.dispose()));
  vi.useRealTimers();
});

describe("WorkspaceIndex", () => {
  it("bootstraps page by page, then serves searches with server-shaped rows", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Alpha issue", "desc one") });
    server.apply({ kind: "issue", record: issueRecord(2, "Beta issue") });
    server.apply({ kind: "issue", record: issueRecord(3, "Gamma issue") });
    server.apply({ kind: "comment", record: commentRecord("c1", "issue-3", "mentions alpha too") });
    const { index, store } = makeIndex(server);

    expect(await index.searchIssues({ q: "alpha" })).toBeNull();
    await started(index);

    expect(server.calls).toEqual(["manifest", "snapshot", "snapshot", "changes"]);
    expect(index.isServing()).toBe(true);
    expect(store.meta).toMatchObject({ schemaVersion: SEARCH_INDEX_SCHEMA_VERSION, cursor: "c4", bootstrap: null });
    const result = await index.searchIssues({ q: "alpha" });
    expect(result?.issues.map((i) => [i.id, i.match_source])).toEqual([
      ["issue-1", "title"],
      ["issue-3", "comment"],
    ]);
    expect(result?.issues[1]).toMatchObject({ matched_comment_snippet: "mentions alpha too" });
    expect(result?.issues[0]).not.toHaveProperty("search_updated_at");
  });

  it("applies catch-up upserts and deletes, including an issue's comments", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Keep me") });
    server.apply({ kind: "issue", record: issueRecord(2, "Delete me") });
    server.apply({ kind: "comment", record: commentRecord("c1", "issue-2", "orphaned needle") });
    const { index, store } = makeIndex(server);
    await started(index);

    server.apply({ kind: "issue", record: issueRecord(1, "Keep me renamed") });
    server.apply({ kind: "delete-issue", id: "issue-2" });
    server.apply({ kind: "issue", record: issueRecord(3, "Brand new") });
    await index.sync();

    expect((await index.searchIssues({ q: "renamed" }))?.issues.map((i) => i.id)).toEqual(["issue-1"]);
    expect((await index.searchIssues({ q: "needle" }))?.issues).toEqual([]);
    expect((await index.searchIssues({ q: "brand" }))?.issues.map((i) => i.id)).toEqual(["issue-3"]);
    expect(store.comments.size).toBe(0);
    expect(store.meta?.cursor).toBe(`c${server.version}`);
  });

  it("resumes an interrupted bootstrap without starting over", async () => {
    const server = new FakeServer();
    for (let n = 1; n <= 5; n++) server.apply({ kind: "issue", record: issueRecord(n, `Issue ${n}`) });
    const { index, store } = makeIndex(server);
    // Fail the second page.
    const originalSnapshot = server.snapshot.bind(server);
    let pages = 0;
    server.snapshot = async (after, limit) => {
      pages += 1;
      if (pages === 2) throw new Error("network down");
      return originalSnapshot(after, limit);
    };
    await started(index);
    expect(store.meta?.bootstrap).toEqual({ cursor: "c5", afterNumber: 2 });
    expect(index.isServing()).toBe(false);

    await index.sync();
    expect(server.calls.filter((c) => c === "manifest")).toHaveLength(1);
    expect(store.issues.size).toBe(5);
    expect(index.isServing()).toBe(true);
  });

  it("declines a workspace over the memory budget and rechecks it later", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Huge") });
    server.textBytes = 10_000;
    const { index, store } = makeIndex(server, undefined, { maxTextBytes: 1_000, tooLargeRecheckMs: 1_000 });
    await started(index);

    expect(index.currentState).toBe("too_large");
    expect(server.calls).toEqual(["manifest"]);
    expect(store.meta?.tooLargeAt).toBe(clock);

    await index.sync();
    expect(server.calls).toEqual(["manifest"]);

    clock += 2_000;
    server.textBytes = 10;
    await index.sync();
    expect(index.isServing()).toBe(true);
  });

  it("waits a week when the server says the workspace is too large", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Huge") });
    const { index, store } = makeIndex(server);
    server.failNext.manifest = new IndexFetchError("too large", 404, "search_index_too_large");
    await started(index);

    expect(index.currentState).toBe("too_large");
    expect(store.meta?.tooLargeAt).toBe(clock);

    // A plain 404 would retry within the hour; this one waits the full week.
    clock += 6 * 24 * 60 * 60 * 1000;
    await index.sync();
    expect(server.calls).toEqual(["manifest"]);

    clock += 2 * 24 * 60 * 60 * 1000;
    await index.sync();
    expect(index.isServing()).toBe(true);
  });

  it("backs off a workspace the server could not size in time, up to a week", async () => {
    const day = 24 * 60 * 60 * 1000;
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Slow") });
    const store = new MemoryIndexStore();
    const timedOut = () => new IndexFetchError("too large", 404, "search_index_timed_out");
    const manifests = () => server.calls.filter((c) => c === "manifest").length;

    server.failNext.manifest = timedOut();
    const { index } = makeIndex(server, store);
    await started(index);
    expect(index.currentState).toBe("too_large");
    expect(store.meta).toMatchObject({ cursor: null, timedOutAt: clock, timeoutStreak: 1 });

    // Each timeout in a row doubles the wait: one day, two, four, then a week.
    for (const [wait, streak] of [
      [1, 2],
      [2, 3],
      [4, 4],
      [7, 5],
      [7, 6],
    ] as const) {
      const before = manifests();
      clock += wait * day - 1;
      await index.sync();
      expect(manifests()).toBe(before);
      clock += 1;
      server.failNext.manifest = timedOut();
      await index.sync();
      expect(manifests()).toBe(before + 1);
      expect(store.meta?.timeoutStreak).toBe(streak);
    }

    // A manifest that answers builds the copy and clears the streak.
    clock += 7 * day;
    await index.sync();
    expect(index.isServing()).toBe(true);
    expect(store.meta?.timedOutAt).toBeUndefined();
    expect(store.meta?.timeoutStreak).toBeUndefined();
  });

  it.each(["search_index_too_large", "search_index_timed_out"])(
    "keeps waiting after a %s decline when storing it fails",
    async (code) => {
      const server = new FakeServer();
      server.apply({ kind: "issue", record: issueRecord(1, "Unstorable") });
      const store = new MemoryIndexStore();
      const { index } = makeIndex(server, store);
      // Storage fills up: the decline cannot be written, so only memory holds the wait.
      const reset = store.reset.bind(store);
      store.reset = async (meta) => {
        if (meta.tooLargeAt !== null || meta.timedOutAt !== undefined) throw new Error("QuotaExceededError");
        return reset(meta);
      };
      server.failNext.manifest = new IndexFetchError("too large", 404, code);
      await started(index);
      await index.sync();
      await index.sync();

      expect(index.currentState).toBe("too_large");
      expect(server.calls).toEqual(["manifest"]);
    },
  );

  it("rebuilds from a fresh manifest when the cursor expired", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Before pruning") });
    const { index } = makeIndex(server, undefined, { retryBaseMs: 0 });
    await started(index);

    server.failNext.changes = new IndexFetchError("expired", 410);
    await index.sync();
    // The rebuild is scheduled immediately; let it run.
    await new Promise((resolve) => setTimeout(resolve, 5));
    await index.sync();

    expect(server.calls.filter((c) => c === "manifest")).toHaveLength(2);
    expect(index.isServing()).toBe(true);
  });

  it("cools down repeated 410s across polls, wakeups and worker restarts until catch-up succeeds", async () => {
    vi.useFakeTimers();
    const server = new FakeServer();
    for (let n = 1; n <= 3; n++) server.apply({ kind: "issue", record: issueRecord(n, `Issue ${n}`) });
    const options = { now: () => Date.now(), unavailableRetryMs: 1_000, pollIntervalMs: 100, syncDebounceMs: 5 };
    const { index, store } = makeIndex(server, undefined, options);
    const expired = new IndexFetchError("expired", 410);
    const round = ["manifest", "snapshot", "snapshot", "changes"];

    server.failNext.changes = expired;
    await index.start();
    server.failNext.changes = expired;
    await vi.advanceTimersByTimeAsync(0);
    expect(server.calls).toEqual([...round, ...round]);
    expect(store.issues.size).toBe(0);
    expect(await index.searchIssues({ q: "issue" })).toBeNull();

    await index.sync();
    await index.dispose();
    const restarted = makeIndex(server, store, options).index;
    await restarted.start();
    restarted.requestSync();
    await vi.advanceTimersByTimeAsync(999);
    expect(server.calls).toHaveLength(2 * round.length);

    server.failNext.changes = expired;
    await vi.advanceTimersByTimeAsync(1);
    await restarted.sync();
    await vi.advanceTimersByTimeAsync(999);
    expect(server.calls).toHaveLength(3 * round.length);
    expect(restarted.isServing()).toBe(false);

    // A complete catch-up restores both local search and the one immediate retry.
    await vi.advanceTimersByTimeAsync(1);
    expect(restarted.isServing()).toBe(true);
    server.failNext.changes = expired;
    await restarted.sync();
    expect(restarted.isServing()).toBe(false);
    await vi.advanceTimersByTimeAsync(1);
    expect(server.calls.slice(4 * round.length)).toEqual(["changes", ...round]);
    expect(restarted.isServing()).toBe(true);
  });

  it("does not serve a rejected copy or retry on a queued sync after an access change", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Private title") });
    const { index, store } = makeIndex(server);
    await index.start();
    const changed = new IndexFetchError("access changed", 410);
    server.failNext.changes = changed;
    await index.sync();
    expect(store.issues.size).toBe(0);

    const changes = server.changes.bind(server);
    let servingDuringRebuild: boolean | undefined;
    server.changes = async (cursor) => {
      server.changes = changes;
      servingDuringRebuild = index.isServing();
      void index.sync();
      server.failNext.changes = changed;
      return changes(cursor);
    };
    await index.sync();
    expect(servingDuringRebuild).toBe(false);
    expect(server.calls.filter((c) => c === "manifest")).toHaveLength(2);
    expect(store.issues.size).toBe(0);
    expect(await index.searchIssues({ q: "private" })).toBeNull();
  });

  it("keeps the 410 cooldown through a failed reset and an interrupted multi-page catch-up", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Private title") });
    const { index, store } = makeIndex(server);
    await index.start();
    const expired = new IndexFetchError("expired", 410);
    vi.spyOn(store, "reset").mockRejectedValueOnce(new Error("write failed"));
    server.failNext.changes = expired;
    await index.sync();
    expect(index.isServing()).toBe(false);

    const changes = server.changes.bind(server);
    vi.spyOn(server, "changes")
      .mockImplementationOnce(async (cursor) => ({ ...(await changes(cursor)), has_more: true }))
      .mockRejectedValueOnce(new Error("offline"));
    await index.sync();
    expect(server.calls.filter((c) => c === "manifest")).toHaveLength(2);
    expect(index.isServing()).toBe(false);

    server.failNext.changes = expired;
    await index.sync();
    await index.sync();
    expect(store.issues.size).toBe(0);
    expect(server.calls.filter((c) => c === "manifest")).toHaveLength(2);
  });

  it("drops the local copy when the workspace is no longer accessible", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Private title") });
    const { index, store } = makeIndex(server);
    await started(index);

    server.failNext.changes = new IndexFetchError("workspace not found", 404);
    await index.sync();

    expect(index.currentState).toBe("unavailable");
    expect(store.issues.size).toBe(0);
    expect(store.meta?.cursor).toBeNull();
    expect(await index.searchIssues({ q: "private" })).toBeNull();
  });

  it("keeps serving through brief failures, then defers to the server", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Steady") });
    const { index } = makeIndex(server, undefined, { staleAfterMs: 1_000 });
    await started(index);

    server.failNext.changes = new Error("offline");
    clock += 10;
    await index.sync();
    expect(index.isServing()).toBe(true);

    clock += 2_000;
    expect(index.isServing()).toBe(false);
    expect(await index.searchIssues({ q: "steady" })).toBeNull();

    await index.sync();
    expect(index.isServing()).toBe(true);
  });

  it("reloads from the store when another context advanced the copy", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Shared db") });
    const store = new MemoryIndexStore();
    const { index } = makeIndex(server, store);
    await started(index);

    // Another tab's worker caught up and wrote to the same database.
    server.apply({ kind: "issue", record: issueRecord(2, "Written elsewhere") });
    await store.write({ issues: [server.issues.get("issue-2")!], meta: { ...store.meta!, cursor: `c${server.version}` } });

    await index.sync();
    expect((await index.searchIssues({ q: "elsewhere" }))?.issues.map((i) => i.id)).toEqual(["issue-2"]);
  });

  it("drops the copy when catch-up grows it past the memory budget", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Small") });
    const { index, store } = makeIndex(server, undefined, { maxTextBytes: 1_000, tooLargeRecheckMs: 60_000 });
    await started(index);
    expect(index.isServing()).toBe(true);

    server.apply({ kind: "issue", record: issueRecord(2, "Large", "x".repeat(2_000)) });
    await index.sync();

    expect(index.currentState).toBe("too_large");
    expect(index.isServing()).toBe(false);
    expect(await index.searchIssues({ q: "small" })).toBeNull();
    expect(store.issues.size).toBe(0);
    expect(store.meta).toMatchObject({ cursor: null, tooLargeAt: clock });

    // Not re-downloaded on every sync; measured again after the recheck window.
    const callsBefore = server.calls.length;
    await index.sync();
    expect(server.calls.length).toBe(callsBefore);
  });

  it("drops a stored copy that is already over the budget when it loads", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Grew", "y".repeat(2_000)) });
    const store = new MemoryIndexStore();
    const first = makeIndex(server, store);
    await started(first.index);
    await first.index.dispose();

    // The budget shrank (or the copy predates the check): the next load declines it.
    const { index } = makeIndex(server, store, { maxTextBytes: 1_000 });
    await started(index);
    expect(index.currentState).toBe("too_large");
    expect(store.issues.size).toBe(0);
  });

  it("stops a bootstrap whose pages outgrow the manifest estimate", async () => {
    const server = new FakeServer();
    for (let n = 1; n <= 4; n++) server.apply({ kind: "issue", record: issueRecord(n, `Page ${n}`, "z".repeat(600)) });
    server.textBytes = 10; // an estimate far below what the pages carry
    const { index, store } = makeIndex(server, undefined, { maxTextBytes: 1_000 });
    await started(index);

    expect(index.currentState).toBe("too_large");
    expect(server.calls.filter((c) => c === "snapshot")).toHaveLength(1);
    expect(store.issues.size).toBe(0);
  });
});
