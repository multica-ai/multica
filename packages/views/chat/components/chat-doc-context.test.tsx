import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { ApiError } from "@multica/core/api/errors";
import { docDetailOptions } from "@multica/core/docs";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { parseCurrentContextRoute, useChatContextItems } from "./use-chat-context-items";

const route = vi.hoisted(() => ({ pathname: "", searchParams: new URLSearchParams() }));
vi.mock("../../navigation", () => ({ useNavigation: () => route }));

it("does not request an incoming Inbox row in the outgoing workspace", () => {
  const client = new QueryClient();
  route.pathname = "/other/inbox";
  route.searchParams = new URLSearchParams("issue=other-issue");
  const { result } = renderHook(() => useChatContextItems("ws", false), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>
        <WorkspaceSlugProvider slug="ws">{children}</WorkspaceSlugProvider>
      </QueryClientProvider>
    ),
  });
  expect(result.current).toEqual([]);
  expect(client.isFetching()).toBe(0);
  route.searchParams = new URLSearchParams();
});

describe("document page context", () => {
  it.each([
    "/ws/docs", "/ws/docs/folders", "/ws/docs/folders/abc",
    "/ws/docs/abc/history", "/ws/docs/%", "/ws/docs/a%2Fb",
  ])("ignores %s", (path) => {
    expect(parseCurrentContextRoute(path, new URLSearchParams())).toBeNull();
  });

  it("decodes a document ID on the detail route", () => {
    expect(parseCurrentContextRoute("/ws/docs/doc%2D1", new URLSearchParams("issue=other")))
      .toEqual({ type: "doc", id: "doc-1" });
  });

  function renderDocContext() {
    const client = new QueryClient();
    const { queryKey } = docDetailOptions("ws", "doc-1");
    route.pathname = "/ws/docs/doc-1";
    const mount = () => renderHook(() => useChatContextItems("ws", false), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    });
    const view = mount();

    const loadDoc = (title: string, visibility: "workspace" | "private") =>
      client.setQueryData<unknown>(queryKey, { id: "doc-1", title, visibility });
    const refresh = (queryFn: () => Promise<unknown>) =>
      act(async () => {
        await client.fetchQuery<unknown>({ queryKey, queryFn, retry: false }).catch(() => undefined);
        // Observers hear about the result on the next macrotask.
        await new Promise((resolve) => setTimeout(resolve, 0));
      });
    const failRefresh = (error: Error) => refresh(() => Promise.reject(error));
    return { ...view, mount, loadDoc, client, refresh, failRefresh };
  }

  it("observes the open document without fetching it and clears it on navigation", async () => {
    const { result, rerender, client, loadDoc } = renderDocContext();
    expect(result.current).toEqual([]);
    expect(client.isFetching()).toBe(0);

    loadDoc("Release notes", "workspace");
    await waitFor(() => expect(result.current).toEqual([
      { id: "doc-1", label: "Release notes", type: "doc", group: "current" },
    ]));

    route.pathname = "/ws/docs/doc-2";
    rerender();
    expect(result.current).toEqual([]);
  });

  it.each([
    ["a network error", new TypeError("Failed to fetch")],
    ["429", new ApiError("rate limited", 429, "Too Many Requests")],
    ["503", new ApiError("unavailable", 503, "Service Unavailable")],
  ])("keeps the open document when a refresh fails with %s", async (_name, error) => {
    const { result, loadDoc, failRefresh } = renderDocContext();
    loadDoc("Release notes", "workspace");
    await waitFor(() => expect(result.current).toHaveLength(1));

    await failRefresh(error);
    expect(result.current).toEqual([
      { id: "doc-1", label: "Release notes", type: "doc", group: "current" },
    ]);
  });

  it.each([403, 404])("drops the open document when a refresh answers %s", async (status) => {
    const { result, loadDoc, failRefresh } = renderDocContext();
    loadDoc("Release notes", "workspace");
    await waitFor(() => expect(result.current).toHaveLength(1));

    await failRefresh(new ApiError("gone", status, ""));
    expect(result.current).toEqual([]);
  });

  it.each([403, 404])("keeps a document dropped by %s out until it is read again", async (status) => {
    const { result: first, unmount, mount, loadDoc, refresh, failRefresh } = renderDocContext();
    loadDoc("Release notes", "workspace");
    await waitFor(() => expect(first.current).toHaveLength(1));

    await failRefresh(new ApiError("gone", status, ""));
    expect(first.current).toEqual([]);
    // The cache still holds the last good read, and this error hides the refusal.
    await failRefresh(new ApiError("unavailable", 503, "Service Unavailable"));
    expect(first.current).toEqual([]);

    // The floating chat unmounts on the Chat page, then comes back.
    unmount();
    const { result } = mount();
    expect(result.current).toEqual([]);

    const reread = { id: "doc-1", title: "Release notes", visibility: "private" };
    await refresh(() => Promise.resolve(reread));
    expect(result.current).toEqual([
      { id: "doc-1", label: "Release notes", type: "doc", group: "current", privateDoc: true },
    ]);
  });

  it.each(["workspace", "private"] as const)("excludes an untitled %s doc from the current context", async (visibility) => {
    const { result, loadDoc } = renderDocContext();
    loadDoc("Published", "workspace");
    await waitFor(() => expect(result.current).toHaveLength(1));
    loadDoc("   ", visibility);
    await waitFor(() => expect(result.current).toEqual([]));
  });
});
