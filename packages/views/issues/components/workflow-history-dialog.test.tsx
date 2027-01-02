import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import type { TimelineEntry } from "@multica/core/types";
import issues from "../../locales/en/issues.json";
import { WorkflowHistoryDialog } from "./workflow-history-dialog";

const at = (minute: number) => new Date(Date.UTC(2026, 1, 1, 1, minute)).toISOString();
const issue = {
  id: "issue", workspace_id: "ws", status: "in_progress", created_at: at(0),
  assignee_type: null, assignee_id: null,
};
const created: TimelineEntry = {
  type: "activity", action: "created", actor_type: "member", actor_id: "Mia", id: "created", created_at: at(0),
};

async function open(timeline: TimelineEntry[]) {
  const onComment = vi.fn();
  const onRun = vi.fn();
  render(
    <I18nProvider locale="en" resources={{ en: { issues } }}>
      <WorkflowHistoryDialog
        issue={issue}
        actorName={(_, id) => id}
        timeline={timeline}
        inventory={[]}
        tasks={[{
          id: "first", issue_id: issue.id, agent_id: "Ada", runtime_id: "demo", priority: 0,
          created_at: at(0), dispatched_at: null, started_at: at(0), completed_at: at(1),
          status: "completed", result: null, error: null,
        }]}
        onComment={onComment}
        onRun={onRun}
      />
    </I18nProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "Workflow history" }));
  const dialog = await screen.findByRole("dialog");
  return { dialog, onComment, onRun };
}

it("keeps a completed run distinct from a successful stage and opens the original run", async () => {
  const { dialog, onRun } = await open([created]);
  expect(within(dialog).getByText("Outcome")).toHaveTextContent("Unknown");
  fireEvent.click(within(dialog).getByRole("button", { name: /Ada run.*Completed/ }));
  expect(onRun).toHaveBeenCalledWith("first");
});

it("pages evidence and visits independently without changing counts or losing the origin", async () => {
  const comments = Array.from({ length: 21 }, (_, n): TimelineEntry => ({
    ...created, type: "comment", id: "comment-" + n, content: "Update " + n, created_at: at(n + 1),
  }));
  const moves = Array.from({ length: 20 }, (_, n) => ({
    ...created, action: "status_changed", id: "move-" + n, created_at: at(n + 22),
    details: n % 2 === 0 ? { from: "in_progress", to: "in_review" } : { from: "in_review", to: "in_progress" },
  }));
  const { dialog, onComment } = await open([created, ...comments, ...moves]);
  const view = within(dialog);
  expect(view.getByText("Review returns").parentElement).toHaveTextContent("10");
  expect(view.queryByText("Current")).toBeNull();
  expect(view.queryByText(/Update 20/)).toBeNull();
  for (const button of view.getAllByRole("button", { name: "Load more" })) fireEvent.click(button);
  expect(view.getByText("Current")).toBeVisible();
  fireEvent.click(view.getByText(/Update 20/));
  expect(onComment).toHaveBeenCalledWith("comment-20");
});
