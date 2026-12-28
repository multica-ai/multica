// @vitest-environment node
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { SearchIndexHost, type PortLike } from "./host";
import type { IndexTarget, TabMessage, WorkerMessage } from "./protocol";
import { MemoryIndexStore, type SearchIndexDatabaseOwner } from "./store";
import type { WorkspaceIndexOptions } from "./sync";
import { FakeServer, issueRecord } from "./testing";

const target: IndexTarget = { userId: "user", workspaceId: "ws", workspaceSlug: "acme" };

/** A tab that answers the worker's fetch requests from a fake server. */
class FakeTab implements PortLike {
  received: WorkerMessage[] = [];
  send!: (message: TabMessage) => void;
  answer = true;
  failWith: number | null = null;

  constructor(private readonly server: FakeServer) {}

  postMessage(message: WorkerMessage): void {
    this.received.push(message);
    if (message.type !== "fetch" || !this.answer) return;
    const { op, params } = message;
    void (async () => {
      if (this.failWith !== null) {
        this.send({ type: "fetch-result", id: message.id, ok: false, status: this.failWith, message: "denied" });
        return;
      }
      const data =
        op === "manifest"
          ? await this.server.manifest()
          : op === "snapshot"
            ? await this.server.snapshot(params.afterNumber ?? 0, params.limit ?? 200)
            : await this.server.changes(params.cursor ?? "");
      this.send({ type: "fetch-result", id: message.id, ok: true, data });
    })();
  }

  last<T extends WorkerMessage["type"]>(type: T): Extract<WorkerMessage, { type: T }> | undefined {
    return this.received.filter((m) => m.type === type).at(-1) as Extract<WorkerMessage, { type: T }> | undefined;
  }
}

function setup(
  server: FakeServer,
  options: {
    releaseDelayMs?: number;
    portTimeoutMs?: number;
    now?: () => number;
    indexOptions?: Partial<WorkspaceIndexOptions>;
    /** Pass one map to two hosts for two dedicated workers over the same databases. */
    stores?: Map<string, MemoryIndexStore>;
  } = {},
) {
  const stores = options.stores ?? new Map<string, MemoryIndexStore>();
  // Databases on "disk": every store ever created, by user:workspace key.
  const deleteDatabases = vi.fn(async (shouldDelete: (owner: SearchIndexDatabaseOwner) => boolean) => {
    for (const key of [...stores.keys()]) {
      const [userId, workspaceId] = key.split(":") as [string, string];
      if (shouldDelete({ userId, workspaceId })) {
        await stores.get(key)!.destroy();
        stores.delete(key);
      }
    }
  });
  const host = new SearchIndexHost({
    createStore: (t) => {
      const key = `${t.userId}:${t.workspaceId}`;
      const store = stores.get(key) ?? new MemoryIndexStore();
      stores.set(key, store);
      return store;
    },
    deleteDatabases,
    indexOptions: {
      syncDebounceMs: 0,
      pollIntervalMs: 60 * 60 * 1000,
      retryBaseMs: 60 * 60 * 1000,
      ...options.indexOptions,
    },
    releaseDelayMs: options.releaseDelayMs ?? 60_000,
    portTimeoutMs: options.portTimeoutMs,
    fetchTimeoutMs: 50,
    now: options.now,
  });
  const connect = () => {
    const tab = new FakeTab(server);
    tab.send = host.connect(tab);
    return tab;
  };
  return { host, stores, deleteDatabases, connect };
}

async function settle(): Promise<void> {
  for (let i = 0; i < 20; i++) await new Promise((resolve) => setTimeout(resolve, 1));
}

afterEach(() => {
  vi.useRealTimers();
});

describe("SearchIndexHost", () => {
  it("syncs through an attached tab and answers its searches", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Hosted issue") });
    const { connect, stores } = setup(server);
    const tab = connect();

    expect(tab.received[0]).toEqual({ type: "hello" });
    tab.send({ type: "attach", target });
    await settle();

    expect(tab.received.filter((m) => m.type === "fetch").every((m) => m.type === "fetch" && m.workspaceSlug === "acme")).toBe(true);
    expect(tab.last("serving")).toEqual({ type: "serving", key: "user:ws", serving: true });

    tab.send({ type: "search", id: 7, kind: "issues", params: { q: "hosted" } });
    await settle();
    const result = tab.last("search-result");
    expect(result?.id).toBe(7);
    expect(result?.result && "issues" in result.result ? result.result.issues.map((i) => i.id) : null).toEqual(["issue-1"]);

    // Lite search answers straight from worker RAM without reading the store.
    const store = stores.get("user:ws")!;
    const getIssuesSpy = vi.spyOn(store, "getIssues");
    const getCommentsSpy = vi.spyOn(store, "getComments");
    tab.send({ type: "search", id: 8, kind: "issues-lite", params: { q: "hosted" } });
    await settle();
    const lite = tab.last("search-result");
    expect(lite?.id).toBe(8);
    expect(lite?.result).toEqual({
      issues: [
        expect.objectContaining({ id: "issue-1", identifier: "MUL-1", title: "Hosted issue" }),
      ],
    });
    expect(getIssuesSpy).not.toHaveBeenCalled();
    expect(getCommentsSpy).not.toHaveBeenCalled();
  });

  it("asks another tab when the one it asked goes silent", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Failover issue") });
    let now = 1_000;
    const { connect } = setup(server, { now: () => now });
    const silent = connect();
    silent.answer = false;
    const live = connect();
    live.send({ type: "attach", target });
    now += 1;
    // The silent tab was active most recently, so it is asked first.
    silent.send({ type: "attach", target });
    await settle();
    await new Promise((resolve) => setTimeout(resolve, 120));
    await settle();

    expect(silent.received.some((m) => m.type === "fetch")).toBe(true);
    expect(live.last("serving")?.serving).toBe(true);
  });

  it("does not retry a request the server rejected", async () => {
    const server = new FakeServer();
    const { connect } = setup(server);
    const first = connect();
    first.failWith = 404;
    const second = connect();
    first.send({ type: "attach", target });
    second.send({ type: "attach", target });
    await settle();

    // Both tabs would answer, but a server rejection must not fall through to
    // the other tab.
    const asked = [first, second].filter((tab) => tab.received.some((m) => m.type === "fetch"));
    expect(asked).toHaveLength(1);
  });

  it("frees an index a while after its last tab leaves", async () => {
    vi.useFakeTimers();
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Released") });
    const { connect } = setup(server, { releaseDelayMs: 1_000 });
    const tab = connect();
    tab.send({ type: "attach", target });
    await vi.advanceTimersByTimeAsync(10);
    expect(tab.last("serving")?.serving).toBe(true);

    tab.send({ type: "detach" });
    await vi.advanceTimersByTimeAsync(2_000);
    tab.send({ type: "attach", target });
    // A fresh index reloads from the store before it can serve again.
    expect(tab.last("serving")?.serving).toBe(false);
    await vi.advanceTimersByTimeAsync(10);
    expect(tab.last("serving")?.serving).toBe(true);
  });

  it("wipes every index on request", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Secret") });
    const { connect, stores } = setup(server);
    const tab = connect();
    tab.send({ type: "attach", target });
    await settle();
    const store = stores.get("user:ws");

    tab.send({ type: "wipe", id: 3 });
    await settle();
    expect(tab.last("wiped")).toEqual({ type: "wiped", id: 3 });
    expect(store?.destroyed).toBe(true);
    expect(stores.size).toBe(0);

    tab.send({ type: "search", id: 4, kind: "issues", params: { q: "secret" } });
    await settle();
    expect(tab.last("search-result")?.result).toBeNull();
  });

  it("restores a tab the sweep dropped once it speaks again", async () => {
    vi.useFakeTimers();
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Needle") });
    const { connect } = setup(server, { portTimeoutMs: 1_000, releaseDelayMs: 1_000 });
    const tab = connect();
    tab.send({ type: "attach", target });
    await vi.advanceTimersByTimeAsync(10);
    expect(tab.last("serving")?.serving).toBe(true);

    // Frozen in the background: silent past the timeout, index released.
    await vi.advanceTimersByTimeAsync(4_000);
    tab.send({ type: "ping" });
    await vi.advanceTimersByTimeAsync(10);
    expect(tab.last("serving")).toEqual({ type: "serving", key: "user:ws", serving: true });

    tab.send({ type: "search", id: 77, kind: "issues", params: { q: "needle" } });
    await vi.advanceTimersByTimeAsync(10);
    expect(tab.last("search-result")).toMatchObject({ id: 77, result: { issues: [{ id: "issue-1" }] } });
  });

  it("does not restore a tab that said it was closing until it attaches again", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Closing") });
    const { connect } = setup(server);
    const tab = connect();
    tab.send({ type: "attach", target });
    await settle();
    tab.send({ type: "close" });
    const servingBefore = tab.received.filter((m) => m.type === "serving").length;

    tab.send({ type: "ping" });
    await settle();
    expect(tab.received.filter((m) => m.type === "serving").length).toBe(servingBefore);

    // Restored from the back/forward cache: the client attaches again.
    tab.send({ type: "attach", target });
    await settle();
    expect(tab.last("serving")?.serving).toBe(true);
  });

  it("forgets every copy of a workspace, even while a tab shows it", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "Gone soon") });
    const { connect, stores } = setup(server);
    const tab = connect();
    tab.send({ type: "attach", target });
    await settle();
    const store = stores.get("user:ws")!;

    tab.send({ type: "forget", workspaceId: "ws" });
    await settle();
    expect(store.destroyed).toBe(true);
    expect(stores.has("user:ws")).toBe(false);
    expect(tab.last("serving")).toEqual({ type: "serving", key: "user:ws", serving: false });

    tab.send({ type: "search", id: 9, kind: "issues", params: { q: "gone" } });
    await settle();
    expect(tab.last("search-result")?.result).toBeNull();
  });

  it("prunes copies outside the user's workspaces but keeps ones a tab shows", async () => {
    const server = new FakeServer();
    const { connect, stores } = setup(server, { releaseDelayMs: 60_000 });
    const shown = connect();
    shown.send({ type: "attach", target: { userId: "user", workspaceId: "joined-just-now", workspaceSlug: "new" } });
    const left = connect();
    left.send({ type: "attach", target: { userId: "user", workspaceId: "left", workspaceSlug: "left" } });
    left.send({ type: "detach" });
    const kept = connect();
    kept.send({ type: "attach", target });
    kept.send({ type: "detach" });
    await settle();
    // Databases with no index in memory: another user's, and a workspace the
    // user is no longer in.
    stores.set("someone-else:ws", new MemoryIndexStore());
    stores.set("user:removed-offline", new MemoryIndexStore());

    shown.send({ type: "prune", userId: "user", workspaceIds: ["ws"] });
    await settle();

    expect([...stores.keys()].sort()).toEqual(["user:joined-just-now", "user:ws"]);
  });

  it("answers issues-lite from RAM with zero store reads and hydrates a single full issue via get-issue", async () => {
    const server = new FakeServer();
    server.apply({
      kind: "issue",
      record: {
        ...issueRecord(42, "Picker target"),
        project_id: "proj-7",
        parent_issue_id: "parent-3",
        assignee_type: "agent",
        assignee_id: "agent-9",
      },
    });
    const { connect, stores } = setup(server);
    const tab = connect();
    tab.send({ type: "attach", target });
    await settle();

    const store = stores.get("user:ws")!;
    const getIssuesSpy = vi.spyOn(store, "getIssues");

    // Repeated typing via issues-lite reads zero records from the store.
    for (const [id, q] of [
      [101, "p"],
      [102, "pi"],
      [103, "pick"],
    ] as const) {
      tab.send({ type: "search", id, kind: "issues-lite", params: { q, include_closed: true } });
    }
    await settle();
    expect(getIssuesSpy).toHaveBeenCalledTimes(0);
    expect(tab.last("search-result")).toMatchObject({
      id: 103,
      result: {
        issues: [
          expect.objectContaining({
            id: "issue-42",
            project_id: "proj-7",
            parent_issue_id: "parent-3",
          }),
        ],
      },
    });

    // Selecting the item fetches just that single full record on demand.
    tab.send({ type: "get-issue", id: 200, issueId: "issue-42" });
    await settle();
    expect(getIssuesSpy).toHaveBeenCalledTimes(1);
    expect(getIssuesSpy).toHaveBeenCalledWith(["issue-42"]);
    expect(tab.last("issue-result")).toMatchObject({
      id: 200,
      issue: expect.objectContaining({
        id: "issue-42",
        assignee_type: "agent",
        assignee_id: "agent-9",
      }),
    });
  });

  it("names issues with the tab's current workspace prefix, not the one they were stored with", async () => {
    const server = new FakeServer();
    const original = { id: "issue-1", identifier: "LRO-1", title: "Original", status: "todo" as const };
    server.apply({
      kind: "issue",
      record: {
        ...issueRecord(42, "Renumbered target"),
        identifier: "LRO-42",
        duplicate_of: original,
        blocked_by: [{ ...original, via: "manual", closed: false }],
      },
    });
    const { connect, stores } = setup(server);
    const tab = connect();
    tab.send({ type: "attach", target: { ...target, issuePrefix: "LRO" } });
    await settle();
    // A prefix change rewrites no issue, so catch-up never resends this record.
    tab.send({ type: "attach", target: { ...target, issuePrefix: "AIWORK" } });
    await settle();
    expect(stores.get("user:ws")!.issues.get("issue-42")?.identifier).toBe("LRO-42");

    const renamed = {
      id: "issue-42",
      identifier: "AIWORK-42",
      duplicate_of: { ...original, identifier: "AIWORK-1" },
    };
    const search = async (kind: "issues" | "issues-lite", q: string) => {
      tab.send({ type: "search", id: 1, kind, params: { q } });
      await settle();
      return tab.last("search-result")?.result;
    };
    expect(await search("issues", "renumbered")).toMatchObject({ issues: [renamed] });
    expect(await search("issues", "AIWORK-42")).toMatchObject({ issues: [renamed] });
    expect(await search("issues-lite", "renumbered")).toMatchObject({ issues: [renamed] });
    // Pickers also match part of an identifier: the new prefix finds it, the old one does not.
    expect(await search("issues-lite", "aiwork-4")).toMatchObject({ issues: [renamed] });
    expect(await search("issues-lite", "lro-4")).toEqual({ issues: [] });

    tab.send({ type: "get-issue", id: 2, issueId: "issue-42" });
    await settle();
    expect(tab.last("issue-result")?.issue).toMatchObject({ ...renamed, blocked_by: [{ identifier: "AIWORK-1" }] });

    // An issue written after the change arrives with the new prefix and keeps it.
    server.apply({ kind: "issue", record: { ...issueRecord(43, "Renumbered later"), identifier: "AIWORK-43" } });
    tab.send({ type: "poke" });
    await settle();
    const both = await search("issues", "renumbered");
    expect(both && "issues" in both ? both.issues.map((i) => i.identifier).sort() : null).toEqual([
      "AIWORK-42",
      "AIWORK-43",
    ]);
  });

  it("keeps stored identifiers when the tab does not know the prefix", async () => {
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(7, "Unprefixed workspace") });
    const { connect } = setup(server);
    const tab = connect();
    tab.send({ type: "attach", target: { ...target, issuePrefix: "" } });
    await settle();
    tab.send({ type: "search", id: 1, kind: "issues-lite", params: { q: "mul-7" } });
    await settle();
    expect(tab.last("search-result")?.result).toMatchObject({ issues: [{ identifier: "MUL-7" }] });
  });
});

describe("SearchIndexHost and page state", () => {
  const minutes = (n: number) => vi.advanceTimersByTimeAsync(n * 60_000);
  const syncs = (server: FakeServer) => server.calls.filter((call) => call === "changes").length;

  function state(tab: FakeTab, visible: boolean, live = true): void {
    tab.send({ type: "page-state", state: { visible, live } });
  }

  /** What the hook sends when the browser shows the tab. */
  function show(tab: FakeTab): void {
    state(tab, true);
    tab.send({ type: "poke", now: true });
  }

  /** Two tabs on one workspace, attached and settled. */
  async function twoTabs(worker: "shared" | "dedicated") {
    vi.useFakeTimers();
    const server = new FakeServer();
    server.apply({ kind: "issue", record: issueRecord(1, "First") });
    // The real intervals: this is about when requests go out.
    const indexOptions = { syncDebounceMs: 2_000, pollIntervalMs: 5 * 60_000, retryBaseMs: 5_000 };
    const first = setup(server, { indexOptions });
    const second = worker === "shared" ? first : setup(server, { indexOptions, stores: first.stores });
    const tabs = [first.connect(), second.connect()] as const;
    for (const tab of tabs) {
      tab.send({ type: "attach", target });
      state(tab, true);
      await vi.advanceTimersByTimeAsync(5_000);
    }
    // As the client does; a silent tab would be swept.
    const pings = setInterval(() => tabs.forEach((tab) => tab.send({ type: "ping" })), 20_000);
    onTestFinished(() => clearInterval(pings));
    server.calls = [];
    return { server, tabs };
  }

  it.each(["shared", "dedicated"] as const)(
    "sends nothing for events while every tab is hidden, then catches up once when one is shown (%s worker)",
    async (worker) => {
      const { server, tabs } = await twoTabs(worker);
      tabs.forEach((tab) => state(tab, false));

      server.apply({ kind: "issue", record: issueRecord(2, "Written meanwhile") });
      for (let i = 0; i < 3; i++) {
        tabs.forEach((tab) => tab.send({ type: "poke" }));
        await vi.advanceTimersByTimeAsync(10_000);
      }
      expect(syncs(server)).toBe(0);

      show(tabs[0]);
      await vi.advanceTimersByTimeAsync(0);
      expect(syncs(server)).toBe(1);
      tabs[0].send({ type: "search", id: 1, kind: "issues", params: { q: "meanwhile" } });
      await vi.advanceTimersByTimeAsync(60_000);
      expect(tabs[0].last("search-result")?.result).toMatchObject({ issues: [{ id: "issue-2" }] });
      expect(syncs(server)).toBe(1);
    },
  );

  it.each(["shared", "dedicated"] as const)(
    "keeps following events while one tab is visible (%s worker)",
    async (worker) => {
      const { server, tabs } = await twoTabs(worker);
      state(tabs[0], false);
      // Both tabs hear of the change; the hidden one adds no request.
      tabs.forEach((tab) => tab.send({ type: "poke" }));
      await vi.advanceTimersByTimeAsync(10_000);
      expect(syncs(server)).toBe(1);
    },
  );

  it("treats a hidden tab's event as foreground when a tab sharing its worker is visible", async () => {
    const { server, tabs } = await twoTabs("shared");
    state(tabs[0], false);
    tabs[0].send({ type: "poke" });
    await vi.advanceTimersByTimeAsync(10_000);
    expect(syncs(server)).toBe(1);
  });

  it("polls hidden tabs every half hour while realtime is up", async () => {
    const { server, tabs } = await twoTabs("shared");
    tabs.forEach((tab) => state(tab, false));
    await minutes(24);
    expect(syncs(server)).toBe(0);
    await minutes(7);
    expect(syncs(server)).toBe(1);
  });

  it("polls every 5 minutes, hidden or not, while a tab has no realtime connection", async () => {
    // Also every guest: the client opens no connection for one.
    const { server, tabs } = await twoTabs("shared");
    state(tabs[0], false);
    state(tabs[1], false, false);
    await minutes(15);
    expect(syncs(server)).toBe(3);

    state(tabs[1], true, false);
    await minutes(15);
    expect(syncs(server)).toBe(6);
  });

  it("catches up at once for a hidden tab whose user's access changed", async () => {
    const { server, tabs } = await twoTabs("shared");
    tabs.forEach((tab) => state(tab, false));
    tabs[0].send({ type: "poke", now: true });
    await vi.advanceTimersByTimeAsync(0);
    expect(syncs(server)).toBe(1);
  });
});
