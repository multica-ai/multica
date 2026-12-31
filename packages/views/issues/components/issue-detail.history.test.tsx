import {
  mockApiObj,
  mockIssue,
  mockTimeline,
  renderIssueDetail,
  resetIssueDetailTestState,
} from "../../test/issue-detail-harness";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { ApiError } from "@multica/core/api/errors";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
import type { TimelineEntry } from "@multica/core/types";
import * as realtime from "@multica/core/realtime";
import { issueKeys } from "@multica/core/issues/queries";

const storage = vi.hoisted(() => ({
  readRecentIssue: vi.fn(),
  rememberRecentIssue: vi.fn(),
  forgetRecentIssue: vi.fn(),
}));

vi.mock("@multica/core/search-index", async (original) => ({
  ...await original<typeof import("@multica/core/search-index")>(),
  ...storage,
}));

const first = mockTimeline[0]!;
const old = [
  ...mockTimeline,
  {
    type: "activity", id: "activity-1", actor_type: "member", actor_id: first.actor_id,
    created_at: "2026-01-18T00:00:00Z", action: "description_updated",
  },
] satisfies TimelineEntry[];

beforeEach(() => {
  resetIssueDetailTestState();
  vi.stubGlobal("desktopAPI", { pickDirectory: vi.fn() });
  vi.spyOn(mockApiObj, "getBaseUrl").mockReturnValue("https://sample.invalid");
  mockApiObj.getIssueHistoryAccess.mockResolvedValue(mockIssue);
  storage.readRecentIssue.mockResolvedValue({ issue: { ...mockIssue, description_revision: 1 }, timeline: old });
  storage.rememberRecentIssue.mockResolvedValue(undefined);
  storage.forgetRecentIssue.mockResolvedValue(undefined);
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("shows desktop history on a cold reopen while the authoritative timeline is still in flight", async () => {
  mockApiObj.listTimeline.mockResolvedValue(old);
  const initial = renderIssueDetail();
  await screen.findByText(first.content!);
  await waitFor(() => expect(storage.rememberRecentIssue).toHaveBeenCalledWith(
    { issueId: mockIssue.id, userId: "user-1", workspaceId: "ws-1", service: "https://sample.invalid" },
    mockIssue, old, expect.any(Number), expect.anything(),
  ));
  initial.unmount();
  initial.queryClient.clear();

  const refresh = Promise.withResolvers<TimelineEntry[]>();
  mockApiObj.listTimeline.mockReturnValue(refresh.promise);
  const { queryClient, container } = renderIssueDetail();
  await screen.findByText(first.content!);
  expect(queryClient.getQueryData(issueKeys.timeline(mockIssue.id))).toBeUndefined();
  const pane = container.querySelector("[data-tab-scroll-root]");
  expect(pane).toBeTruthy();

  refresh.resolve([
    { ...first, content: "Edited since yesterday" },
    { ...first, id: "comment-3", content: "New since yesterday" },
  ]);
  await waitFor(() => expect(screen.getAllByText("New since yesterday")).toHaveLength(1));
  expect(screen.getByText("Edited since yesterday")).toBeInTheDocument();
  expect(screen.queryByText(first.content!)).toBeNull();
  expect(screen.queryByText(mockTimeline[1]!.content!)).toBeNull();
  expect(container.querySelector("[data-tab-scroll-root]")).toBe(pane);
});

it("waits for current authorization even with both reads stalled, then shows an unchanged description", async () => {
  const access = Promise.withResolvers<typeof mockIssue>();
  mockApiObj.getIssueHistoryAccess.mockReturnValue(access.promise);
  mockApiObj.getIssue.mockReturnValue(new Promise(() => {}));
  mockApiObj.listTimeline.mockReturnValue(new Promise(() => {}));
  const { queryClient } = renderIssueDetail();
  await waitFor(() => expect(mockApiObj.getIssueHistoryAccess).toHaveBeenCalled());
  expect(screen.queryByText(first.content!)).toBeNull();
  expect(screen.queryByText(mockIssue.title)).toBeNull();
  access.resolve({ ...mockIssue, description_revision: 1 });
  await screen.findByText(first.content!);
  expect(screen.getByText(mockIssue.title)).toBeInTheDocument();
  expect(queryClient.getQueryData(issueKeys.detail("ws-1", mockIssue.id))).toBeUndefined();
  expect(storage.rememberRecentIssue).not.toHaveBeenCalled();
});

it.each([401, 403, 404])("drops history when access answers %i", async (status) => {
  mockApiObj.getIssueHistoryAccess.mockRejectedValue(new ApiError("Unavailable", status, ""));
  mockApiObj.listTimeline.mockReturnValue(new Promise(() => {}));
  renderIssueDetail();
  await waitFor(() => expect(storage.forgetRecentIssue).toHaveBeenCalled());
  expect(screen.queryByText(first.content!)).toBeNull();
});

it("keeps newer Query state when the index finishes late", async () => {
  const read = Promise.withResolvers<{ issue: typeof mockIssue; timeline: TimelineEntry[] }>();
  storage.readRecentIssue.mockReturnValue(read.promise);
  mockApiObj.listTimeline.mockResolvedValue([{ ...first, content: "Authoritative" }]);
  renderIssueDetail();
  await screen.findByText("Authoritative");
  await act(async () => read.resolve({ issue: mockIssue, timeline: old }));
  expect(screen.queryByText(first.content!)).toBeNull();
  expect(screen.getByText("Authoritative")).toBeInTheDocument();
  expect(mockApiObj.getIssueHistoryAccess).not.toHaveBeenCalled();
});

it("does not touch the history on web", async () => {
  vi.unstubAllGlobals();
  renderIssueDetail();
  await screen.findByText(first.content!);
  expect(storage.readRecentIssue).not.toHaveBeenCalled();
  expect(storage.rememberRecentIssue).not.toHaveBeenCalled();
});

it("withdraws a previously authorized private project preview on a revocation", async () => {
  const issue = { ...mockIssue, project_id: "private", description_revision: 1 };
  storage.readRecentIssue.mockResolvedValue({ issue, timeline: old });
  mockApiObj.getIssue.mockReturnValue(new Promise(() => {}));
  mockApiObj.getIssueHistoryAccess.mockResolvedValue(issue);
  mockApiObj.listTimeline.mockReturnValue(new Promise(() => {}));
  const handlers = new Map<string, (event: unknown) => void>();
  vi.spyOn(realtime, "useWS").mockReturnValue({
    getStatus: () => "connected", collabUrl: "",
    subscribeStatus: () => () => {}, subscribeTask: () => () => {}, onReconnect: () => () => {},
    subscribe: (event, handler) => {
      handlers.set(event, handler);
      return () => handlers.delete(event);
    },
  });
  renderIssueDetail();
  await screen.findByText(first.content!);
  act(() => handlers.get("project:access_revoked")!({ project_id: "private" }));
  await waitFor(() => expect(screen.queryByText(first.content!)).toBeNull());
  expect(screen.queryByText(issue.title)).toBeNull();
  expect(storage.forgetRecentIssue).toHaveBeenCalled();
});

it.each([null, { ...mockIssue, project_id: "moved" }, { ...mockIssue, workspace_id: "other" }])(
  "leaves an unverified preview hidden and falls back to the server (%j)", async (access) => {
    const refresh = Promise.withResolvers<TimelineEntry[]>();
    mockApiObj.listTimeline.mockReturnValue(refresh.promise);
    mockApiObj.getIssueHistoryAccess.mockResolvedValue(access);
    const { queryClient } = renderIssueDetail();
    await waitFor(() => expect(mockApiObj.getIssueHistoryAccess).toHaveBeenCalled());
    await waitFor(() => expect(queryClient.isFetching({ queryKey: ["desktop-issue-history"] })).toBe(0));
    expect(screen.queryByText(first.content!)).toBeNull();
    refresh.resolve([{ ...first, content: "Server-only result" }]);
    await screen.findByText("Server-only result");
  },
);
