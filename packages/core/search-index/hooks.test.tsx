// @vitest-environment jsdom
import { renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { expect, it, vi } from "vitest";
import type { Workspace } from "../types";
import { workspaceKeys } from "../workspace/queries";
import { useLocalSearchIndexSync } from "./hooks";

const index = vi.hoisted(() => ({ attach: vi.fn(), detach: vi.fn(), prune: vi.fn(), poke: vi.fn() }));
vi.mock("./instance", () => ({ getLocalSearchIndex: () => index }));

const workspace = (issue_prefix: string) => [{ id: "ws", slug: "acme", issue_prefix } as Workspace];

it("reattaches with the new issue prefix when the workspace list changes it", async () => {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  qc.setQueryData(workspaceKeys.list(), workspace("LRO"));
  renderHook(() => useLocalSearchIndexSync(null, "user", "ws", "acme"), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    ),
  });
  const attached = { userId: "user", workspaceId: "ws", workspaceSlug: "acme" };
  expect(index.attach.mock.calls).toEqual([[{ ...attached, issuePrefix: "LRO" }]]);

  qc.setQueryData(workspaceKeys.list(), workspace("AIWORK"));
  await waitFor(() => expect(index.attach).toHaveBeenCalledTimes(2));
  expect(index.attach).toHaveBeenLastCalledWith({ ...attached, issuePrefix: "AIWORK" });
});
