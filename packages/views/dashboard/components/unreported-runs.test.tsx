import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { RESTRICTED_AGENTS_ROW_ID } from "../utils";
import { Leaderboard } from "./leaderboard";

const fetchRuns = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...await importOriginal<typeof import("@multica/core/api")>(),
  api: { getDashboardUnreportedRuns: fetchRuns },
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));

function renderRows(bySquad = false) {
  const row = {
    agentId: "agent", tokens: 10, cost: 1, seconds: 80, taskCount: 3,
    unreportedTaskCount: 2, hasReportedUsage: true, hasUsageTotals: true,
  };
  return renderWithI18n(
    <QueryClientProvider client={new QueryClient()}>
      <Leaderboard
        scope={{ wsId: "ws", projectId: "project", tz: "UTC", days: 7, historyLimit: null, squadId: null }}
        rows={[row, { ...row, agentId: RESTRICTED_AGENTS_ROW_ID }]}
        agents={[{ id: "agent", name: "Sample" }]}
        deletedAgentCount={0}
        lessThanMinuteLabel="<1m"
        squadRows={[{ ...row, squadId: "squad", members: [row] }]}
        squads={[{ id: "squad", name: "Team", leader_id: "agent", avatar_url: null }]}
        groupBy={bySquad ? "squad" : "agent"}
        onGroupByChange={vi.fn()}
      />
    </QueryClientProvider>,
  );
}

it("loads a squad member's missing runs only on demand and follows the cursor", async () => {
  const user = userEvent.setup();
  const completed_at = "2026-01-02T03:04:05Z";
  fetchRuns.mockReset()
    .mockResolvedValueOnce({ runs: [{ task_id: "run-1", reason: "failed_before_launch", completed_at }], next_cursor: "next" })
    .mockResolvedValueOnce({ runs: [{ task_id: "run-2", reason: "cancelled", completed_at }] });
  renderRows(true);
  await user.click(screen.getByRole("button", { name: "Team" }));
  expect(fetchRuns).not.toHaveBeenCalled();
  await user.click(await screen.findByRole("button", { name: "2 runs did not report usage" }));
  const dialog = within(await screen.findByRole("dialog"));
  expect(await dialog.findByText("Failed before agent launch")).toBeVisible();
  expect(fetchRuns).toHaveBeenCalledWith(expect.objectContaining({
    project_id: "project", squad_id: "squad", agent_id: "agent", days: 7, tz: "UTC",
  }));
  await user.click(dialog.getByRole("button", { name: "Show more" }));
  expect(await dialog.findByText("Cancelled")).toBeVisible();
  expect(fetchRuns).toHaveBeenLastCalledWith(expect.objectContaining({ before: "next" }));
  expect(dialog.getByText("run-1")).toBeVisible();
  expect(dialog.getByText("run-2")).toBeVisible();
});

it("keeps restricted counts anonymous and explains coverage even without the endpoint", async () => {
  const user = userEvent.setup();
  fetchRuns.mockReset().mockRejectedValueOnce(new Error("private error"));
  renderRows();
  // Only the real agent has a button, though both counts are visible.
  await user.click(screen.getByRole("button", { name: "2 runs did not report usage" }));
  expect(await screen.findByText("Run details are unavailable.")).toBeVisible();
  expect(screen.getByRole("dialog")).toHaveTextContent("A zero or partial report counts as reported");
  expect(screen.queryByText("private error")).toBeNull();
  expect(fetchRuns).toHaveBeenCalledTimes(1);
});
