import {
  mockApiObj,
  mockIssue,
  mockTimeline,
  renderIssueDetail,
  resetIssueDetailTestState,
} from "../../test/issue-detail-harness";
import { beforeEach, expect, it } from "vitest";
import { issueKeys } from "@multica/core/issues/queries";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";

const child = { ...mockIssue, id: "child", identifier: "TES-2", number: 2, parent_issue_id: mockIssue.id };
const started = {
  id: "child:run:0",
  issue_id: child.id,
  actor_type: "agent",
  actor_id: "agent-1",
  action: "task_started",
  created_at: "2026-01-16T12:00:00Z",
};

beforeEach(resetIssueDetailTestState);

it("folds sub-issue activity between parent comments without copying comments or duplicating events", async () => {
  mockApiObj.listChildIssues.mockResolvedValue({ issues: [child] });
  mockApiObj.listChildActivity.mockResolvedValue([
    { ...started, id: "child:run:1", action: "task_completed", created_at: "2026-01-16T13:00:00Z" },
    started,
    started,
    { ...started, issue_id: "moved", id: "child:moved" },
  ]);
  renderIssueDetail();
  const toggle = await screen.findByRole("button", { name: /Sub-issue activity/ });
  expect(toggle).toHaveAttribute("aria-expanded", "false");
  const block = toggle.closest("[data-process-group]")!;
  expect(screen.getByText(mockTimeline[0]!.content!).compareDocumentPosition(block) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(block.compareDocumentPosition(screen.getByText(mockTimeline[1]!.content!)) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  fireEvent.click(toggle);
  const rows = within(block as HTMLElement);
  const links = await rows.findAllByRole("link", { name: "TES-2" });
  expect(links).toHaveLength(2);
  expect(links[0]!.getAttribute("href")).toContain("/issues/TES-2");
  expect(block.textContent).toMatch(/started a run.*completed a run/);
  expect(mockApiObj.listChildActivity).toHaveBeenCalledTimes(1);
  expect(mockApiObj.listTimeline).toHaveBeenCalledTimes(1);
  fireEvent.click(toggle);
  expect(toggle).toHaveAttribute("aria-expanded", "false");
  fireEvent.click(screen.getByRole("tab", { name: /Comments/ }));
  expect(screen.queryByRole("button", { name: /Sub-issue activity/ })).toBeNull();
  expect(screen.getByText(mockTimeline[1]!.content!)).toBeVisible();
  fireEvent.click(screen.getByRole("tab", { name: /Activity/ }));
  expect(await screen.findByText("started a run")).toBeVisible();
});

it("drops a former child's cached milestones while preserving the parent's discussion", async () => {
  mockApiObj.listChildIssues.mockResolvedValue({ issues: [child] });
  mockApiObj.listChildActivity.mockResolvedValue([started]);
  const { queryClient } = renderIssueDetail();
  await screen.findByRole("button", { name: /Sub-issue activity/ });
  act(() => { queryClient.setQueryData(issueKeys.children("ws-1", mockIssue.id), []); });
  await waitFor(() => expect(screen.queryByRole("button", { name: /Sub-issue activity/ })).toBeNull());
  expect(screen.getByText(mockTimeline[1]!.content!)).toBeVisible();
  expect(queryClient.getQueryData(issueKeys.timeline(mockIssue.id))).toEqual(mockTimeline);
});

it.each(["guest", "empty"])("skips the extra read for %s views", async (mode) => {
  if (mode === "guest") {
    mockApiObj.listMembers.mockResolvedValue([{ user_id: "user-1", name: "Guest", role: "guest" }]);
    mockApiObj.listChildIssues.mockResolvedValue({ issues: [child] });
  }
  renderIssueDetail();
  await screen.findByText(mockTimeline[0]!.content!);
  expect(mockApiObj.listChildActivity).not.toHaveBeenCalled();
  expect(screen.queryByRole("button", { name: /Sub-issue activity/ })).toBeNull();
});
