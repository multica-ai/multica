// @vitest-environment jsdom

import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider, onlineManager } from "@tanstack/react-query";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { IssueWorkflow } from "../types";
import { useIssueWorkflowPresence } from "./hooks";
import { issueWorkflowKeys } from "./queries";

const { listIssueWorkflows } = vi.hoisted(() => ({ listIssueWorkflows: vi.fn() }));
vi.mock("../api", () => ({ api: { listIssueWorkflows } }));

const list = (...ids: string[]) => ({ workflows: ids.map((id) => ({ id }) as IssueWorkflow) });

const later = () => {
  let resolve!: (value: unknown) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise((res, rej) => ((resolve = res), (reject = rej)));
  return { promise, resolve, reject };
};

/** `cached` is the list this client already holds; null for a cold start. */
function render(workflowId: string | null, cached: ReturnType<typeof list> | null = list("wf-default")) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  if (cached) qc.setQueryData(issueWorkflowKeys.list("ws-1"), cached);
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );
  const refresh = () => act(() => qc.invalidateQueries({ queryKey: issueWorkflowKeys.all("ws-1") }));
  return { qc, refresh, ...renderHook(() => useIssueWorkflowPresence("ws-1", workflowId), { wrapper }) };
}

beforeEach(() => {
  listIssueWorkflows.mockReset();
});
afterEach(() => {
  cleanup();
  onlineManager.setOnline(true);
});

describe("useIssueWorkflowPresence", () => {
  it("asks nothing for a workflow the list has, or for none", () => {
    expect(render("wf-default").result.current).toBe("present");
    expect(render(null).result.current).toBe("present");
    expect(listIssueWorkflows).not.toHaveBeenCalled();
  });

  it("calls a workflow gone only after the server's list lacks it too", async () => {
    const answer = later();
    listIssueWorkflows.mockReturnValue(answer.promise);
    const { result } = render("wf-gone");

    expect(result.current).toBe("checking");
    await act(async () => answer.resolve(list("wf-default")));
    await waitFor(() => expect(result.current).toBe("gone"));
    expect(listIssueWorkflows).toHaveBeenCalledTimes(1);
  });

  it("keeps a workflow created since the list was cached", async () => {
    listIssueWorkflows.mockResolvedValue(list("wf-default", "wf-new"));
    const { result } = render("wf-new");
    await waitFor(() => expect(result.current).toBe("present"));
  });

  // Saving another workflow's handoff writes to the cached list.
  it("does not take a local write to the cached list for an answer", async () => {
    const answer = later();
    listIssueWorkflows.mockReturnValueOnce(answer.promise).mockResolvedValue(list("wf-default", "wf-new"));
    const { qc, result } = render("wf-new");

    act(() => void qc.setQueryData(issueWorkflowKeys.list("ws-1"), list("wf-default"), { updatedAt: Date.now() + 1000 }));
    expect(result.current).toBe("checking");
    await act(async () => answer.resolve(list("wf-default", "wf-new")));
    await waitFor(() => expect(result.current).toBe("present"));
  });

  it("does not take an unreadable response, which parses as an empty list, for an answer", async () => {
    listIssueWorkflows.mockResolvedValue(list());
    const { result } = render("wf-1");
    await waitFor(() => expect(result.current).toBe("unverified"));
  });

  it("lets a realtime refresh take over a check in flight", async () => {
    const superseded = later();
    listIssueWorkflows.mockReturnValueOnce(superseded.promise).mockResolvedValue(list("wf-default"));
    const { refresh, result } = render("wf-gone");
    expect(result.current).toBe("checking");

    await refresh();
    await waitFor(() => expect(result.current).toBe("gone"));
    await act(async () => superseded.reject(new Error("late")));
    expect(result.current).toBe("gone");
  });

  it("does not call it gone when the check fails, until one succeeds", async () => {
    listIssueWorkflows.mockRejectedValueOnce(new Error("down"));
    const { refresh, result } = render("wf-gone");
    await waitFor(() => expect(result.current).toBe("unverified"));

    listIssueWorkflows.mockResolvedValue(list("wf-default"));
    await refresh();
    await waitFor(() => expect(result.current).toBe("gone"));
  });
});

describe("useIssueWorkflowPresence with nothing cached", () => {
  it("is checking while the first list loads, then settles", async () => {
    const answer = later();
    listIssueWorkflows.mockReturnValue(answer.promise);
    const { result } = render("wf-1", null);

    expect(result.current).toBe("checking");
    await act(async () => answer.resolve(list("wf-default", "wf-1")));
    await waitFor(() => expect(result.current).toBe("present"));
  });

  it("is unverified when the first list fails, and recovers", async () => {
    listIssueWorkflows.mockRejectedValueOnce(new Error("down"));
    const { refresh, result } = render("wf-1", null);
    await waitFor(() => expect(result.current).toBe("unverified"));

    listIssueWorkflows.mockResolvedValue(list("wf-default", "wf-1"));
    await refresh();
    await waitFor(() => expect(result.current).toBe("present"));
  });

  it("is unverified offline, and checks once back online", async () => {
    onlineManager.setOnline(false);
    listIssueWorkflows.mockResolvedValue(list("wf-default"));
    const { result } = render("wf-gone", null);
    expect(result.current).toBe("unverified");
    expect(listIssueWorkflows).not.toHaveBeenCalled();

    act(() => onlineManager.setOnline(true));
    await waitFor(() => expect(result.current).toBe("gone"));
  });

  it("never blocks a new workflow", () => {
    listIssueWorkflows.mockReturnValue(new Promise(() => {}));
    expect(render(null, null).result.current).toBe("present");
  });
});
