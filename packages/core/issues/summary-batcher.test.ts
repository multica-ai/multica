// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, setApiInstance, type ApiClient } from "../api";
import type { Issue, IssueSummary } from "../types";
import {
  batchFetchIssueSummaryById,
  batchFetchIssueSummaryByIdentifier,
  ISSUE_SUMMARY_BATCH_WINDOW_MS,
  ISSUE_SUMMARY_FALLBACK_TTL_MS,
  ISSUE_SUMMARY_MAX_BATCH_SIZE,
  resetIssueSummaryBatcherForTest,
} from "./summary-batcher";

function makeSummary(overrides: Partial<IssueSummary> = {}): IssueSummary {
  return {
    id: "11111111-1111-1111-1111-111111111111",
    workspace_id: "ws-1",
    number: 42,
    identifier: "ENG-42",
    title: "Batched issue",
    status: "todo",
    status_category: "unstarted",
    status_name: "",
    priority: "medium",
    assignee_type: null,
    assignee_id: null,
    project_id: null,
    revision: 1,
    ...overrides,
  };
}

describe("issue summary micro-batcher", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    resetIssueSummaryBatcherForTest();
  });

  afterEach(() => {
    resetIssueSummaryBatcherForTest();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("coalesces concurrent ID and identifier lookups within one 20ms window and deduplicates", async () => {
    const summaryA = makeSummary({ id: "aaaa-1", number: 1, identifier: "ENG-1", title: "Alpha" });
    const summaryB = makeSummary({ id: "bbbb-2", number: 2, identifier: "ENG-2", title: "Beta" });
    const getIssueSummaries = vi.fn(async () => ({ summaries: [summaryA, summaryB] }));

    setApiInstance({ getIssueSummaries } as unknown as ApiClient);

    const p1 = batchFetchIssueSummaryById("ws-1", "aaaa-1");
    const p2 = batchFetchIssueSummaryById("ws-1", "AAAA-1"); // duplicate case
    const p3 = batchFetchIssueSummaryByIdentifier("ws-1", "eng-2");
    const p4 = batchFetchIssueSummaryById("ws-1", "missing-id");

    expect(getIssueSummaries).not.toHaveBeenCalled();

    await vi.advanceTimersByTimeAsync(ISSUE_SUMMARY_BATCH_WINDOW_MS);

    expect(getIssueSummaries).toHaveBeenCalledTimes(1);
    expect(getIssueSummaries).toHaveBeenCalledWith("ws-1", {
      ids: ["aaaa-1", "missing-id"],
      identifiers: ["eng-2"],
    });

    await expect(p1).resolves.toEqual(summaryA);
    await expect(p2).resolves.toEqual(summaryA);
    await expect(p3).resolves.toEqual(summaryB);
    await expect(p4).resolves.toBeNull();
  });

  it("flushes immediately when the batch reaches 100 unique entries", async () => {
    const getIssueSummaries = vi.fn(async () => ({ summaries: [] }));
    setApiInstance({ getIssueSummaries } as unknown as ApiClient);

    const promises: Promise<IssueSummary | null>[] = [];
    for (let i = 0; i < ISSUE_SUMMARY_MAX_BATCH_SIZE; i++) {
      promises.push(batchFetchIssueSummaryById("ws-1", `id-${i}`));
    }

    expect(getIssueSummaries).toHaveBeenCalledTimes(1);
    await expect(Promise.all(promises)).resolves.toHaveLength(ISSUE_SUMMARY_MAX_BATCH_SIZE);
  });

  it("isolates batches per workspace", async () => {
    const getIssueSummaries = vi.fn(async (wsId: string) => ({
      summaries: [makeSummary({ id: `id-${wsId}`, workspace_id: wsId, identifier: "ENG-1" })],
    }));
    setApiInstance({ getIssueSummaries } as unknown as ApiClient);

    const p1 = batchFetchIssueSummaryById("ws-1", "id-ws-1");
    const p2 = batchFetchIssueSummaryById("ws-2", "id-ws-2");

    await vi.advanceTimersByTimeAsync(ISSUE_SUMMARY_BATCH_WINDOW_MS);

    expect(getIssueSummaries).toHaveBeenCalledTimes(2);
    await expect(p1).resolves.toMatchObject({ workspace_id: "ws-1" });
    await expect(p2).resolves.toMatchObject({ workspace_id: "ws-2" });
  });

  it("falls back to single GET /api/issues/:id for 60s when backend responds 404 or 405", async () => {
    const getIssueSummaries = vi
      .fn()
      .mockRejectedValueOnce(new ApiError("not found", 404, "Not Found"))
      .mockResolvedValue({ summaries: [makeSummary({ id: "id-after" })] });
    const getIssue = vi.fn(async (id: string) => {
      if (id === "missing") throw new ApiError("not found", 404, "Not Found");
      return {
        ...makeSummary({ id }),
        description: "full body",
      } as unknown as Issue;
    });

    setApiInstance({ getIssueSummaries, getIssue } as unknown as ApiClient);

    const p1 = batchFetchIssueSummaryById("ws-1", "id-1");
    const p2 = batchFetchIssueSummaryById("ws-1", "missing");
    await vi.advanceTimersByTimeAsync(ISSUE_SUMMARY_BATCH_WINDOW_MS);

    await expect(p1).resolves.toMatchObject({ id: "id-1" });
    await expect(p2).resolves.toBeNull();
    expect(getIssue).toHaveBeenCalledTimes(2);

    // Subsequent lookup within the 60s cooldown skips the batch endpoint.
    const p3 = batchFetchIssueSummaryById("ws-1", "id-2");
    await vi.advanceTimersByTimeAsync(ISSUE_SUMMARY_BATCH_WINDOW_MS);
    await expect(p3).resolves.toMatchObject({ id: "id-2" });
    expect(getIssueSummaries).toHaveBeenCalledTimes(1);

    // After cooldown expires, batch endpoint is probed again.
    await vi.advanceTimersByTimeAsync(ISSUE_SUMMARY_FALLBACK_TTL_MS);
    const p4 = batchFetchIssueSummaryById("ws-1", "id-after");
    await vi.advanceTimersByTimeAsync(ISSUE_SUMMARY_BATCH_WINDOW_MS);
    await expect(p4).resolves.toMatchObject({ id: "id-after" });
    expect(getIssueSummaries).toHaveBeenCalledTimes(2);
  });

  it("propagates non-404/405 transport or 5xx errors to all waiters", async () => {
    const boom = new ApiError("server error", 500, "Internal Server Error");
    const getIssueSummaries = vi.fn().mockRejectedValue(boom);
    setApiInstance({ getIssueSummaries } as unknown as ApiClient);

    const p1 = batchFetchIssueSummaryById("ws-1", "id-1");
    const p2 = batchFetchIssueSummaryByIdentifier("ws-1", "ENG-9");
    const r1 = expect(p1).rejects.toBe(boom);
    const r2 = expect(p2).rejects.toBe(boom);
    await vi.advanceTimersByTimeAsync(ISSUE_SUMMARY_BATCH_WINDOW_MS);

    await r1;
    await r2;
  });
});
