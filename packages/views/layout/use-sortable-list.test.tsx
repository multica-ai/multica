import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClientProvider, useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "@multica/core/api";
import { ApiClient } from "@multica/core/api/client";
import { issueViewPreferenceOptions, useUpdateIssueViewPreference } from "@multica/core/issue-views/preferences";
import { createQueryClient } from "@multica/core/query-client";
import { useHeldOrder } from "./use-sortable-list";

const setup = (ids: string[]) =>
  renderHook((props: { ids: string[] }) => useHeldOrder(props.ids), { initialProps: { ids } });

function pendingWrite() {
  let settle = () => {};
  const write = new Promise<void>((resolve) => {
    settle = resolve;
  });
  return { write, settle: () => act(async () => settle()) };
}

describe("useHeldOrder", () => {
  it("shows the dropped order before the saved order catches up", async () => {
    const { result, rerender } = setup(["a", "b", "c"]);
    const { write, settle } = pendingWrite();
    act(() => result.current.hold(["b", "c", "a"], write));
    expect(result.current.ids).toEqual(["b", "c", "a"]);
    // A refetch that returns the same order is not the write landing.
    rerender({ ids: ["a", "b", "c"] });
    expect(result.current.ids).toEqual(["b", "c", "a"]);
    rerender({ ids: ["b", "c", "a"] });
    await settle();
    expect(result.current.ids).toEqual(["b", "c", "a"]);
  });

  it("goes back with the saved order when the write is rolled back", () => {
    const { result, rerender } = setup(["a", "b", "c"]);
    act(() => result.current.hold(["b", "c", "a"], pendingWrite().write));
    rerender({ ids: ["b", "c", "a"] });
    rerender({ ids: ["a", "b", "c"] });
    expect(result.current.ids).toEqual(["a", "b", "c"]);
  });

  it("gives way to a row added or removed elsewhere", () => {
    const { result, rerender } = setup(["a", "b", "c"]);
    act(() => result.current.hold(["b", "c", "a"], pendingWrite().write));
    rerender({ ids: ["a", "b"] });
    expect(result.current.ids).toEqual(["a", "b"]);
  });

  it("keeps a later drop when an earlier write settles", async () => {
    const { result } = setup(["a", "b", "c"]);
    const first = pendingWrite();
    const second = pendingWrite();
    act(() => result.current.hold(["b", "a", "c"], first.write));
    act(() => result.current.hold(["b", "c", "a"], second.write));
    await first.settle();
    expect(result.current.ids).toEqual(["b", "c", "a"]);
    await second.settle();
    expect(result.current.ids).toEqual(["a", "b", "c"]);
  });
});

describe("useHeldOrder with a preference write that fails", () => {
  afterEach(() => vi.unstubAllGlobals());

  // At 0ms the optimistic order and its rollback reach React in one render, so
  // the saved order never appears to change.
  it.each([0, 50])("returns to the saved order after a failure at %ims", async (delay) => {
    const saved = {
      scope_type: "sidebar" as const,
      scope_id: null,
      updated_at: "2026-01-01T00:00:00Z",
      prefs: { hidden: [], order: ["a", "b"] },
    };
    let puts = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, init?: RequestInit) => {
        if (init?.method !== "PUT") return Response.json(saved);
        puts++;
        if (delay) await new Promise((resolve) => setTimeout(resolve, delay));
        throw new TypeError("Failed to fetch");
      }),
    );
    setApiInstance(new ApiClient("https://api.test"));
    const qc = createQueryClient();
    const options = issueViewPreferenceOptions("ws-1", { scope_type: "sidebar" });
    qc.setQueryData(options.queryKey, saved);
    const { result } = renderHook(
      () => {
        const order = useQuery(options).data?.prefs.order ?? [];
        return { ...useHeldOrder(order), save: useUpdateIssueViewPreference("ws-1", { scope_type: "sidebar" }) };
      },
      {
        wrapper: ({ children }: { children: ReactNode }) => (
          <QueryClientProvider client={qc}>{children}</QueryClientProvider>
        ),
      },
    );

    act(() => result.current.hold(["b", "a"], result.current.save({ hidden: [], order: ["b", "a"] })));
    expect(result.current.ids).toEqual(["b", "a"]);
    await waitFor(() => {
      expect(puts).toBe(1);
      expect(qc.isMutating()).toBe(0);
      expect(qc.isFetching()).toBe(0);
    });
    await waitFor(() => expect(result.current.ids).toEqual(["a", "b"]));
  });
});
