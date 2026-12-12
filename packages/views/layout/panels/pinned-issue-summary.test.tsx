/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, setApiInstance, type ApiClient } from "@multica/core/api";
import { resetIssueSummaryBatcherForTest } from "@multica/core/issues";
import type { IssueSummary } from "@multica/core/types";
import { usePinnedIssueSummaryQuery } from "./pinned-issue-summary";

function makeSummary(id: string): IssueSummary {
  return {
    id,
    workspace_id: "ws-1",
    number: 12,
    identifier: "ENG-12",
    title: "Pinned issue",
    status: "todo",
    status_category: "unstarted",
    status_name: "",
    priority: "medium",
    assignee_type: null,
    assignee_id: null,
    project_id: null,
    revision: 1,
  };
}

function createWrapper(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

describe("usePinnedIssueSummaryQuery", () => {
  beforeEach(() => {
    resetIssueSummaryBatcherForTest();
  });

  afterEach(() => {
    resetIssueSummaryBatcherForTest();
    vi.restoreAllMocks();
  });

  it("loads pinned issue metadata via POST /api/issues/summaries without calling getIssue", async () => {
    const summary = makeSummary("issue-1");
    const getIssueSummaries = vi.fn(async () => ({ summaries: [summary] }));
    const getIssue = vi.fn();
    setApiInstance({ getIssueSummaries, getIssue } as unknown as ApiClient);

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { result } = renderHook(() => usePinnedIssueSummaryQuery("ws-1", "issue-1", true), {
      wrapper: createWrapper(qc),
    });

    await waitFor(() => {
      expect(result.current.data).toEqual(summary);
    });
    expect(getIssueSummaries).toHaveBeenCalledTimes(1);
    expect(getIssue).not.toHaveBeenCalled();
  });

  it("probes getIssue only when batch summary explicitly returns null so genuine 404 auto-unpins", async () => {
    const getIssueSummaries = vi.fn(async () => ({ summaries: [] }));
    const getIssue = vi.fn().mockRejectedValue(new ApiError("not found", 404, "Not Found"));
    setApiInstance({ getIssueSummaries, getIssue } as unknown as ApiClient);

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { result } = renderHook(() => usePinnedIssueSummaryQuery("ws-1", "deleted-1", true), {
      wrapper: createWrapper(qc),
    });

    await waitFor(() => {
      expect(result.current.isError).toBe(true);
    });
    expect(result.current.error).toBeInstanceOf(ApiError);
    expect((result.current.error as ApiError).status).toBe(404);
    expect(getIssue).toHaveBeenCalledWith("deleted-1");
  });

  it("does not probe getIssue on transient 5xx failure from batch summaries", async () => {
    const getIssueSummaries = vi
      .fn()
      .mockRejectedValue(new ApiError("unavailable", 503, "Service Unavailable"));
    const getIssue = vi.fn();
    setApiInstance({ getIssueSummaries, getIssue } as unknown as ApiClient);

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { result } = renderHook(() => usePinnedIssueSummaryQuery("ws-1", "issue-1", true), {
      wrapper: createWrapper(qc),
    });

    await waitFor(() => {
      expect(result.current.isError).toBe(true);
    });
    expect(getIssue).not.toHaveBeenCalled();
  });
});
