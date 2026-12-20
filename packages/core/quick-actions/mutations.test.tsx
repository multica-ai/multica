/**
 * @vitest-environment jsdom
 */
import { describe, expect, it, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import { useUpdateQuickAction } from "./mutations";

vi.mock("../hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));

function deferred() {
  let resolve!: (value: unknown) => void;
  const promise = new Promise((done) => { resolve = done; });
  return { promise, resolve };
}

describe("useUpdateQuickAction", () => {
  it("sends a later edit only after the earlier one settles", async () => {
    const first = deferred();
    const second = deferred();
    const updateQuickAction = vi.fn()
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise);
    setApiInstance({ updateQuickAction } as unknown as ApiClient);
    const queryClient = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    );
    // Two editors, as when an action is reopened while its save is in flight.
    const { result: a } = renderHook(() => useUpdateQuickAction(), { wrapper });
    const { result: b } = renderHook(() => useUpdateQuickAction(), { wrapper });

    let earlier!: Promise<unknown>;
    let later!: Promise<unknown>;
    act(() => {
      earlier = a.current.mutateAsync({ id: "qa-1", prompt: "B" });
      later = b.current.mutateAsync({ id: "qa-1", prompt: "C" });
    });

    await waitFor(() => expect(updateQuickAction).toHaveBeenCalledTimes(1));
    expect(updateQuickAction).toHaveBeenLastCalledWith("qa-1", { prompt: "B" });

    await act(async () => { first.resolve({}); await earlier; });
    await waitFor(() => expect(updateQuickAction).toHaveBeenCalledTimes(2));
    expect(updateQuickAction).toHaveBeenLastCalledWith("qa-1", { prompt: "C" });

    await act(async () => { second.resolve({}); await later; });
  });
});
