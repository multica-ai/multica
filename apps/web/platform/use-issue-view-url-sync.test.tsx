import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { StrictMode, type ReactNode } from "react";
import { renderToString } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "@multica/core/api";
import { IssueViewSchema } from "@multica/core/api/schemas";
import { createAuthStore, registerAuthStore } from "@multica/core/auth";
import { useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { issueViewListOptions } from "@multica/core/issue-views/queries";
import { clearClientSessionData, clearWorkspaceStorage, defaultStorage, setCurrentWorkspace } from "@multica/core/platform";
import type { User } from "@multica/core/types";
import { useIssueViewUrlSync } from "./use-issue-view-url-sync";

vi.mock("next/navigation", () => ({
  useSearchParams: () => new URLSearchParams(window.location.search),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => wsId }));

const key = "ws:workspace";
const view = IssueViewSchema.parse({
  id: "10000000-0000-4000-8000-000000000001",
  owner_id: "alice",
  workspace_id: "ws",
});
const store = useActiveIssueViewStore;
const current = () => store.getState().active[key];
const select = (id: string | null) => act(() => store.getState().setActive(key, id));
const list = vi.fn(async () => [view]);
let wsId: string;
let client: QueryClient;

function signIn(id: string, server = "https://api.example") {
  const api = new ApiClient(server);
  api.listIssueViews = list;
  setApiInstance(api);
  const auth = createAuthStore({ api, storage: defaultStorage });
  registerAuthStore(auth);
  auth.setState({ user: { id } as User, status: "authenticated" });
  return auth;
}

function open(path = "/acme/issues", state: unknown = null) {
  window.history.replaceState(state, "", path);
  return renderHook(() => useIssueViewUrlSync({ scope_type: "workspace" }), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <StrictMode><QueryClientProvider client={client}>{children}</QueryClientProvider></StrictMode>
    ),
  });
}

function reopen(path?: string) {
  store.setState({ active: {} });
  client.clear();
  return open(path);
}

beforeEach(() => {
  wsId = "ws";
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  setCurrentWorkspace("acme", wsId);
  signIn("alice");
  store.setState({ active: {} });
  list.mockClear();
});

afterEach(() => {
  client.clear();
  setCurrentWorkspace(null, null);
  window.localStorage.clear();
  vi.restoreAllMocks();
});

describe("workspace issue view entry", () => {
  it("does not read storage or change the URL during server rendering", () => {
    const read = vi.spyOn(defaultStorage, "getItem");
    const write = vi.spyOn(window.history, "replaceState");
    function Page() {
      useIssueViewUrlSync({ scope_type: "workspace" });
      return null;
    }
    renderToString(<QueryClientProvider client={client}><Page /></QueryClientProvider>);
    expect(read).not.toHaveBeenCalled();
    expect(write).not.toHaveBeenCalled();
  });

  it("reopens a manually selected view on a bare URL and keeps reloads shareable", async () => {
    const page = open();
    select(view.id);
    expect(window.location.search).toBe("?view=" + view.id);
    page.unmount();

    const next = reopen();
    await waitFor(() => expect(current()).toBe(view.id));
    expect(window.location.search).toBe("?view=" + view.id);
    next.unmount();

    reopen(window.location.href);
    expect(current()).toBe(view.id);
  });

  it("respects links, query state, and back to a bare entry without remembering them", async () => {
    select("working");
    const linked = reopen("/acme/issues?view=my_work&sort=priority#row");
    expect(current()).toBe("my_work");
    expect(window.location.search + window.location.hash).toBe("?view=my_work&sort=priority#row");
    act(() => {
      window.history.replaceState(null, "", "/acme/issues");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    linked.rerender();
    expect(current()).toBeUndefined();
    expect(window.location.search).toBe("");
    linked.unmount();
    for (const suffix of ["?view=", "?filter=open&sort=priority", "#item"]) {
      const explicit = reopen("/acme/issues" + suffix);
      expect(current()).toBeUndefined();
      expect(window.location.search + window.location.hash).toBe(suffix);
      explicit.unmount();
    }
    reopen();
    expect(current()).toBe("working");
    expect(list).not.toHaveBeenCalled();
  });

  it("joins an in-flight refresh without opening a private view from a stale list", async () => {
    select(view.id);
    store.setState({ active: {} });
    const options = issueViewListOptions(wsId, { scope_type: "workspace" });
    client.setQueryData(options.queryKey, [view]);
    const pending = Promise.withResolvers<typeof view[]>();
    list.mockReturnValueOnce(pending.promise);
    const refresh = client.fetchQuery(options);
    open();
    expect(current()).toBeUndefined();
    await act(async () => {
      pending.resolve([]);
      await refresh;
    });
    expect(current()).toBeUndefined();
    expect(window.location.search).toBe("");
    expect(list).toHaveBeenCalledTimes(1);
  });

  it("adopts a same-page link while a saved view is loading", async () => {
    select(view.id);
    const pending = Promise.withResolvers<typeof view[]>();
    list.mockReturnValueOnce(pending.promise);
    const page = reopen();
    window.history.pushState(null, "", "/acme/issues?view=subscribed");
    page.rerender();
    await act(async () => pending.resolve([view]));
    expect(current()).toBe("subscribed");
    expect(window.location.search).toBe("?view=subscribed");
  });

  it.each([null, "subscribed"])("honors a selection of %s while a restore is pending", async (id) => {
    select(view.id);
    const pending = Promise.withResolvers<typeof view[]>();
    list.mockReturnValueOnce(pending.promise);
    const page = reopen();
    expect(list).toHaveBeenCalledTimes(1);
    expect(current()).toBeUndefined();
    select(id);
    await act(async () => pending.resolve([view]));
    expect(current()).toBe(id ?? undefined);
    page.unmount();
    reopen();
    expect(current()).toBe(id ?? undefined);
    expect(list).toHaveBeenCalledTimes(1);
  });

  it.each([
    { reason: "deleted", items: [] },
    { reason: "private", items: [{ ...view, owner_id: "bob" }] },
    { reason: "another workspace", items: [{ ...view, workspace_id: "other" }] },
    { reason: "project", items: [{ ...view, scope_type: "project" }] },
  ])("forgets an unavailable view ($reason) after a successful list", async ({ items }) => {
    select(view.id);
    list.mockResolvedValueOnce(items);
    const page = reopen();
    await act(async () => {});
    expect(current()).toBeUndefined();
    page.unmount();
    reopen();
    await act(async () => {});
    expect(current()).toBeUndefined();
    expect(list).toHaveBeenCalledTimes(1);
  });

  it("retains a preference on a failed load and retries on the next visit", async () => {
    select(view.id);
    list.mockRejectedValueOnce(new Error("offline"));
    const page = reopen();
    await act(async () => {});
    expect(current()).toBeUndefined();
    page.unmount();
    reopen();
    await waitFor(() => expect(current()).toBe(view.id));
  });

  it("keeps accounts, API servers and workspaces separate even with the same slug", () => {
    select("working");
    signIn("bob");
    const bob = reopen();
    expect(current()).toBeUndefined();
    select("my_work");
    bob.unmount();
    signIn("alice", "https://other.example");
    const other = reopen();
    expect(current()).toBeUndefined();
    other.unmount();
    signIn("alice");
    wsId = "other";
    setCurrentWorkspace("acme", wsId);
    const elsewhere = reopen();
    expect(store.getState().active).toEqual({});
    elsewhere.unmount();
    wsId = "ws";
    setCurrentWorkspace("acme", wsId);
    reopen();
    expect(current()).toBe("working");
  });

  it("preserves All issues on back even when the page remounts", () => {
    const page = open();
    const entry = window.history.state;
    page.unmount();
    select("working");
    open("/acme/issues", entry);
    expect(current()).toBeUndefined();
    expect(window.location.search).toBe("");
  });

  it("ignores project and My issues choices and clears the workspace on removal", () => {
    select("subscribed");
    store.getState().setActive("ws:project:p1", "project-view");
    store.getState().setActive("ws:my", "my-view");
    const page = reopen();
    expect(current()).toBe("subscribed");
    page.unmount();
    clearWorkspaceStorage(defaultStorage, "acme");
    reopen();
    expect(current()).toBeUndefined();
  });

  it("discards damaged storage without reflecting it in the URL", async () => {
    const write = vi.spyOn(defaultStorage, "setItem");
    select("working");
    const storageKey = write.mock.calls[0]![0];
    defaultStorage.setItem(storageKey, "{invalid");
    reopen();
    await act(async () => {});
    expect(current()).toBeUndefined();
    expect(window.location.search).toBe("");
    expect(defaultStorage.getItem(storageKey)).toBeNull();
  });

  it("does not clear a different selection when an explicit link goes missing", () => {
    select("working");
    const page = reopen("/acme/issues?view=deleted");
    act(() => store.getState().setActive(key, null, "missing"));
    page.unmount();
    reopen();
    expect(current()).toBe("working");
  });

  it("drops in-memory and persisted views when a session ends", () => {
    select("working");
    clearClientSessionData(client);
    expect(current()).toBeUndefined();
    open();
    expect(current()).toBeUndefined();
  });

  it("does not persist a selection before authentication finishes", () => {
    const auth = signIn("alice");
    auth.setState({ status: "authenticating" });
    select("working");
    auth.setState({ status: "authenticated" });
    reopen();
    expect(current()).toBeUndefined();
  });

  it("ignores a response after the user changes", async () => {
    select(view.id);
    const pending = Promise.withResolvers<typeof view[]>();
    list.mockReturnValueOnce(pending.promise);
    reopen();
    signIn("bob");
    await act(async () => pending.resolve([view]));
    expect(current()).toBeUndefined();
    expect(window.location.search).toBe("");
  });

  it("does not replay a restored built-in when clearing storage fails", () => {
    select("working");
    reopen();
    expect(current()).toBe("working");
    vi.spyOn(defaultStorage, "removeItem").mockImplementation(() => { throw new Error("blocked"); });
    select(null);
    expect(current()).toBeUndefined();
    expect(window.location.search).toBe("");
  });

  it("still allows switching views when persistence is unavailable", () => {
    const fail = () => { throw new Error("Storage disabled"); };
    vi.spyOn(defaultStorage, "getItem").mockImplementation(fail);
    vi.spyOn(defaultStorage, "setItem").mockImplementation(fail);
    vi.spyOn(defaultStorage, "removeItem").mockImplementation(fail);
    open();
    select("working");
    expect(current()).toBe("working");
    select(null);
    expect(current()).toBeUndefined();
  });
});
