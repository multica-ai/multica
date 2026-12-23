import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { docDetailOptions } from "@multica/core/docs";
import { parseCurrentContextRoute, useChatContextItems } from "./use-chat-context-items";

const route = vi.hoisted(() => ({ pathname: "", searchParams: new URLSearchParams() }));
vi.mock("../../navigation", () => ({ useNavigation: () => route }));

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
    const view = renderHook(() => useChatContextItems("ws", false), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    });

    const loadDoc = (title: string, visibility: "workspace" | "private") =>
      client.setQueryData<unknown>(queryKey, { id: "doc-1", title, visibility });
    return { ...view, client, loadDoc };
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
    ["Draft", "private"],
    ["   ", "workspace"],
  ] as const)("excludes %s (%s) from the current context", async (title, visibility) => {
    const { result, loadDoc } = renderDocContext();
    loadDoc("Published", "workspace");
    await waitFor(() => expect(result.current).toHaveLength(1));
    loadDoc(title, visibility);
    await waitFor(() => expect(result.current).toEqual([]));
  });
});
