import type { ReactNode } from "react";
import { act, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { IssueWaitingSummaryRow } from "@multica/core/types";
import { buildActiveWaitingMap, useV1WaitingIssues } from "./use-v1-waiting-issues";

const permissionState = vi.hoisted(() => ({ isGuest: false }));
const waitingFetch = vi.hoisted(() => ({
  rows: [] as IssueWaitingSummaryRow[] | null,
  calls: 0,
}));

vi.mock("@multica/core/permissions", () => ({
  useIsGuest: () => permissionState.isGuest,
}));

vi.mock("@multica/core/issues/wakeups", () => ({
  workspaceWaitingSummariesOptions: (wsId: string) => ({
    queryKey: ["issue-waiting-summaries", wsId],
    queryFn: async () => {
      waitingFetch.calls += 1;
      return waitingFetch.rows;
    },
  }),
}));

function makeWaitingRow(
  overrides: Partial<IssueWaitingSummaryRow> & { issue_id: string },
): IssueWaitingSummaryRow {
  return {
    id: `w-${overrides.issue_id}`,
    waiting_source: "self",
    agent_id: "agent-1",
    agent_name: "Xeon",
    kind: "event",
    mode: "once",
    event_types: [],
    filter_task_id: null,
    filter_agent_name: null,
    filter_actor_type: null,
    filter_actor_id: null,
    filter_actor_name: null,
    interval_seconds: null,
    cron_expression: null,
    timezone: "UTC",
    next_fire_at: null,
    expires_at: null,
    condition: { type: "pull_request", event: "checks_finished" },
    created_by_agent: true,
    created_at: "2026-12-23T10:00:00Z",
    waiting_until: null,
    issue_title: "Wait for CI",
    issue_identifier: "MUL-100",
    issue_status: "in_review",
    ...overrides,
  };
}

describe("useV1WaitingIssues", () => {
  afterEach(() => {
    vi.useRealTimers();
    permissionState.isGuest = false;
    waitingFetch.rows = [];
    waitingFetch.calls = 0;
  });

  it("filters out expired bounded waits while keeping unbounded PR and system waits", () => {
    const now = Date.parse("2026-12-23T12:00:00Z");
    const map = buildActiveWaitingMap(
      [
        makeWaitingRow({ issue_id: "iss-pr", waiting_until: null }),
        makeWaitingRow({
          issue_id: "iss-live-at",
          kind: "at",
          condition: null,
          next_fire_at: "2026-12-23T12:30:00Z",
          waiting_until: "2026-12-23T12:30:00Z",
        }),
        makeWaitingRow({
          issue_id: "iss-expired-at",
          kind: "at",
          condition: null,
          next_fire_at: "2026-12-23T11:30:00Z",
          waiting_until: "2026-12-23T11:30:00Z",
        }),
        makeWaitingRow({
          issue_id: "iss-child",
          waiting_source: "child_done",
          agent_id: "",
          agent_name: "",
          mode: "continuous",
          condition: { type: "children_done" },
          waiting_until: null,
        }),
      ],
      now,
    );
    expect([...map.keys()]).toEqual(["iss-pr", "iss-live-at", "iss-child"]);
  });

  it("clears a bounded waiting issue automatically once its deadline passes and skips guests", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-23T12:00:00Z"));
    waitingFetch.rows = [
      makeWaitingRow({
        issue_id: "iss-soon",
        kind: "at",
        condition: null,
        next_fire_at: "2026-12-23T12:00:10Z",
        waiting_until: "2026-12-23T12:00:10Z",
      }),
    ];

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const { result } = renderHook(() => useV1WaitingIssues("ws-1", true), { wrapper });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(result.current.waitingIssueIds.has("iss-soon")).toBe(true);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_100);
    });
    expect(result.current.waitingIssueIds.has("iss-soon")).toBe(false);

    // Guests never fetch workspace waiting summaries and always see an empty map.
    permissionState.isGuest = true;
    const callsBeforeGuest = waitingFetch.calls;
    const guestHook = renderHook(() => useV1WaitingIssues("ws-1", true), { wrapper });
    expect(guestHook.result.current.waitingIssueIds.size).toBe(0);
    expect(waitingFetch.calls).toBe(callsBeforeGuest);
  });
});
