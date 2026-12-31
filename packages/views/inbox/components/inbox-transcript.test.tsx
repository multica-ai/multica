import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { issueTasksOptions } from "@multica/core/issues/queries";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import type { AgentTask } from "@multica/core/types";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { InboxContextMenuProvider } from "./inbox-context-menu";
import { InboxRowMenu } from "./inbox-row-menu";

const api = vi.hoisted(() => ({
  listTaskMessages: vi.fn(),
  listTasksByIssue: vi.fn(),
  getAgentTaskSnapshot: vi.fn(),
}));
vi.mock("@multica/core/api", async (original) => ({
  ...(await original<typeof import("@multica/core/api")>()), api,
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Atlas" }),
}));
// Keep the real menu, query lifecycle, timeline builder and retry control.
vi.mock("../../common/task-transcript/agent-transcript-dialog", () => ({
  AgentTranscriptDialog: ({ task, isLive, contentState, items }: {
    task: AgentTask;
    isLive: boolean;
    contentState?: ReactNode;
    items: { content?: string }[];
  }) => (
    <div role="dialog" data-live={isLive} data-task={task.id}>
      {contentState ?? items.map((item) => item.content)}
    </div>
  ),
}));

const run: AgentTask = {
  id: "00000000-0000-4000-8000-000000000001",
  issue_id: "issue",
  agent_id: "agent",
  runtime_id: "runtime",
  status: "running",
  priority: 0,
  created_at: "2026-12-23T00:00:00Z",
  dispatched_at: null,
  started_at: "2026-12-23T00:00:01Z",
  completed_at: null,
  error: null,
  result: null,
};
const other = { ...run, id: "00000000-0000-4000-8000-000000000002" };
const snapshot = agentTaskSnapshotOptions("ws").queryKey;

function setup(tasks: AgentTask[], itemWs = "ws") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(snapshot, tasks);
  const nav = {
    pathname: "/studio/inbox", searchParams: new URLSearchParams(), hash: "",
    push: vi.fn(), replace: vi.fn(), back: vi.fn(), getShareableUrl: (path: string) => path,
  };
  const ui = (wsId: string, showRow: boolean) => (
    <QueryClientProvider client={client}>
      <WorkspaceSlugProvider slug="studio">
        <NavigationProvider value={nav}>
          <InboxContextMenuProvider
            wsId={wsId}
            view="inbox"
            actions={{ onAction: vi.fn(), onDelete: vi.fn(), onMarkRead: vi.fn(), onMarkUnread: vi.fn() }}
          >
            {showRow && <InboxRowMenu view="inbox" item={{ workspace_id: itemWs, issue_id: run.issue_id }} />}
          </InboxContextMenuProvider>
        </NavigationProvider>
      </WorkspaceSlugProvider>
    </QueryClientProvider>
  );
  const { rerender } = renderWithI18n(ui("ws", true));
  return {
    client,
    update: (next: AgentTask[]) => act(() => { client.setQueryData(snapshot, next); }),
    removeRow: () => rerender(ui("ws", false)),
    switchWorkspace: (ws: string) => rerender(ui(ws, true)),
  };
}

async function open() {
  fireEvent.click(screen.getByRole("button", { name: "More actions" }));
  const action = await screen.findByRole("menuitem", { name: "View transcript" });
  expect(api.listTaskMessages).not.toHaveBeenCalled();
  fireEvent.click(action);
}

beforeEach(() => {
  vi.resetAllMocks();
  api.listTaskMessages.mockResolvedValue([{ seq: 1, type: "text", content: "Checking imports" }]);
});

it("ignores other issues, pre-run states, old outcomes and non-viewable tasks", () => {
  const restricted = { ...run, restricted: true };
  const foreign = { ...run, workspace_id: "other" };
  setup([
    restricted, foreign, { ...run, issue_id: "other" }, { ...run, id: "optimistic" },
    { ...run, status: "queued" }, { ...run, status: "waiting_local_directory" },
    { ...run, status: "dispatched" }, { ...run, status: "deferred", needs_verification_from: "user" },
    { ...run, status: "completed" }, { ...run, transcript_purged_at: run.created_at },
  ]);
  expect(screen.queryByRole("button")).toBeNull();
  expect(api.getAgentTaskSnapshot).not.toHaveBeenCalled();
  expect(api.listTasksByIssue).not.toHaveBeenCalled();
  expect(api.listTaskMessages).not.toHaveBeenCalled();
});

it("does not offer a route workspace run to a row from another workspace", () => {
  setup([run], "other");
  expect(screen.queryByRole("button")).toBeNull();
});

it("opens one run directly, survives row removal and backfills its final messages", async () => {
  const { removeRow, update } = setup([run, { ...other, status: "queued" }]);
  await open();
  expect(await screen.findByText("Checking imports")).toHaveAttribute("data-live", "true");
  removeRow();
  expect(screen.getByRole("dialog")).toHaveAttribute("data-task", run.id);
  api.listTaskMessages.mockResolvedValue([{ seq: 2, type: "text", content: " complete" }]);
  update([{ ...run, status: "completed", completed_at: "2026-12-23T00:01:00Z" }, other]);
  expect(await screen.findByText("Checking imports complete")).toHaveAttribute("data-live", "false");
  expect(api.listTaskMessages.mock.calls).toEqual([[run.id], [run.id]]);
  expect(api.listTasksByIssue).not.toHaveBeenCalled();
  act(() => { window.dispatchEvent(new CustomEvent("multica:navigate")); });
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("distinguishes simultaneous runs by the same agent and clears the choice on workspace change", async () => {
  const { switchWorkspace } = setup([run, other]);
  await open();
  expect(await screen.findByRole("button", { name: /Atlas.*000001/ })).toBeInTheDocument();
  expect(api.listTaskMessages).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: /Atlas.*000002/ }));
  expect(await screen.findByText("Checking imports")).toHaveAttribute("data-task", other.id);
  switchWorkspace("other");
  switchWorkspace("ws");
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(api.listTaskMessages.mock.calls).toEqual([[other.id]]);
});

it("never auto-opens a replacement when the chooser loses all candidates", async () => {
  const { update } = setup([run, other]);
  await open();
  update([{ ...other, id: "00000000-0000-4000-8000-000000000003" }]);
  expect(await screen.findByText("No runs in this scope.")).toBeInTheDocument();
  expect(api.listTaskMessages).not.toHaveBeenCalled();
  expect(api.listTasksByIssue).not.toHaveBeenCalled();
});

it("resolves a missing selected run only on its issue and never takes the next run", async () => {
  const { update } = setup([run]);
  await open();
  await screen.findByText("Checking imports");
  api.listTasksByIssue.mockResolvedValue([other]);
  update([other]);
  expect(await screen.findByText("No runs in this scope.")).toBeInTheDocument();
  expect(api.listTasksByIssue).toHaveBeenCalledExactlyOnceWith("issue", false, { view: "timeline" });
  expect(api.listTaskMessages.mock.calls).toEqual([[run.id]]);
});

it("rechecks stale history and retries the exact cancelled run after it leaves the snapshot", async () => {
  const { client, update } = setup([run]);
  client.setQueryData(issueTasksOptions(run.issue_id).queryKey, [run]);
  await open();
  await screen.findByText("Checking imports");
  api.listTasksByIssue.mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce([
    other, { ...run, status: "cancelled", completed_at: "2026-12-23T00:01:00Z" },
  ]);
  update([other]);
  fireEvent.click(await screen.findByRole("button", { name: "Could not load runs. Retry" }));
  expect(await screen.findByText("Checking imports")).toHaveAttribute("data-live", "false");
  expect(api.listTasksByIssue).toHaveBeenCalledTimes(2);
  expect(api.listTaskMessages.mock.calls.every(([id]) => id === run.id)).toBe(true);
});

it("hides an open log if its run becomes restricted without querying history", async () => {
  const { update } = setup([run]);
  await open();
  await screen.findByText("Checking imports");
  const redacted = { ...run, restricted: true, issue_id: "" };
  update([redacted]);
  expect(await screen.findByText("No runs in this scope.")).toBeInTheDocument();
  expect(screen.queryByText("Checking imports")).toBeNull();
  expect(api.listTasksByIssue).not.toHaveBeenCalled();
  expect(api.listTaskMessages.mock.calls).toEqual([[run.id]]);
});

it("shows loading and an actionable error, then retries the selected transcript", async () => {
  let fail!: () => void;
  api.listTaskMessages.mockReturnValueOnce(new Promise((_, reject) => {
    fail = () => reject(new Error("offline"));
  }));
  setup([run]);
  await open();
  expect(await screen.findByRole("status")).toHaveTextContent("Loading activity");
  fail();
  expect(await screen.findByRole("alert")).toHaveTextContent("Could not load activity");
  fireEvent.click(screen.getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(screen.getByRole("dialog")).toHaveTextContent("Checking imports"));
  expect(api.listTaskMessages.mock.calls).toEqual([[run.id], [run.id]]);
});
