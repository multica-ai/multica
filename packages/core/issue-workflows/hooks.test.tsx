// @vitest-environment jsdom

import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { IssueWorkflow } from "../types";
import { useIssueWorkflowPresence } from "./hooks";
import { issueWorkflowKeys } from "./queries";

const { listIssueWorkflows } = vi.hoisted(() => ({ listIssueWorkflows: vi.fn() }));
vi.mock("../api", () => ({ api: { listIssueWorkflows } }));

const list = (...ids: string[]) => ({ workflows: ids.map((id) => ({ id }) as IssueWorkflow) });

function render(workflowId: string | null) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  // Cached a moment ago: fresh enough that mounting fetches nothing.
  qc.setQueryData(issueWorkflowKeys.list("ws-1"), list("wf-default"), { updatedAt: Date.now() - 1000 });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );
  return { qc, ...renderHook(() => useIssueWorkflowPresence("ws-1", workflowId), { wrapper }) };
}

describe("useIssueWorkflowPresence", () => {
  beforeEach(() => listIssueWorkflows.mockReset());

  it("asks nothing for a workflow the list has, or for none", () => {
    expect(render("wf-default").result.current).toBe("present");
    expect(render(null).result.current).toBe("present");
    expect(listIssueWorkflows).not.toHaveBeenCalled();
  });

  it("calls a workflow gone only after a fresh list lacks it too", async () => {
    let answer!: (value: unknown) => void;
    listIssueWorkflows.mockReturnValue(new Promise((resolve) => (answer = resolve)));
    const { result } = render("wf-gone");

    expect(result.current).toBe("checking");
    await act(async () => answer(list("wf-default")));
    await waitFor(() => expect(result.current).toBe("gone"));
    expect(listIssueWorkflows).toHaveBeenCalledTimes(1);
  });

  it("keeps a workflow created since the list was cached", async () => {
    listIssueWorkflows.mockResolvedValue(list("wf-default", "wf-new"));
    const { result } = render("wf-new");
    await waitFor(() => expect(result.current).toBe("present"));
  });

  it("does not call it gone when the server cannot answer, until it can", async () => {
    listIssueWorkflows.mockRejectedValueOnce(new Error("offline"));
    const { qc, result } = render("wf-gone");
    await waitFor(() => expect(result.current).toBe("unverified"));

    listIssueWorkflows.mockResolvedValue(list("wf-default"));
    await act(() => qc.invalidateQueries({ queryKey: issueWorkflowKeys.all("ws-1") }));
    await waitFor(() => expect(result.current).toBe("gone"));
  });
});
