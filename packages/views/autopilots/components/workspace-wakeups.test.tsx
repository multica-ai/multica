import { beforeEach, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { Toaster, toast } from "sonner";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { api } from "@multica/core/api";
import type {
  Issue,
  WorkspaceWakeup,
  WorkspaceWakeupFilters,
} from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { WorkspaceWakeupCreate, WorkspaceWakeups } from "./workspace-wakeups";

vi.mock("../../issues/components/wakeup-condition-names", () => ({
  useConditionNames: () => ({ status: (key: string) => key, label: () => undefined, property: () => undefined, actor: (_type: string, id: string) => id }),
}));
vi.mock("../../common/use-viewing-timezone", () => ({
  useViewingTimezone: () => "UTC",
}));
vi.mock("@multica/core/api", () => ({
  api: {
    listWorkspaceWakeups: vi.fn(),
    disableIssueWakeup: vi.fn(),
    enableIssueWakeup: vi.fn(),
    listIssueWakeups: vi.fn(),
    editIssueWakeupInstruction: vi.fn(),
    updateIssueSystemWakeup: vi.fn(),
  },
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { id: string; identifier?: string | null }) => issue.identifier || issue.id,
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => `/ws/issues/${id}`,
  }),
}));
const rowLinks = vi.hoisted(() => [] as string[]);
vi.mock("../../navigation", () => ({
  AppLink: ({
    href,
    children,
    ...props
  }: {
    href: string;
    children: ReactNode;
  }) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
  useIntentNavigate: () => () => {},
  useRowLink: () => (href: string) => ({
    onClick: () => rowLinks.push(href),
    onAuxClick: () => {},
    onMouseEnter: () => {},
  }),
}));
vi.mock("./system-wakeup-defaults", () => ({
  SystemWakeupDefaults: ({ onShowCustomized }: { onShowCustomized: () => void }) => (
    <button onClick={onShowCustomized}>Issues with their own setting</button>
  ),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../../common/task-transcript", () => ({
  TranscriptButton: () => <button>Transcript</button>,
}));
// The real picker reports the choice and then closes itself, in that order.
vi.mock("../../modals/issue-picker-modal", () => ({
  IssuePickerModal: ({ open, onSelect, onOpenChange }: { open: boolean; onSelect: (issue: Issue) => void; onOpenChange: (open: boolean) => void }) =>
    open ? (
      <div role="dialog" aria-label="Pick issue">
        <button onClick={() => { onSelect({ id: "issue-x", assignee_type: "agent", assignee_id: "agent-x" } as Issue); onOpenChange(false); }}>DEV-x</button>
        <button onClick={() => onOpenChange(false)}>Dismiss</button>
      </div>
    ) : null,
}));
vi.mock("../../issues/components/wakeup-create", () => ({
  WakeupCreateForm: ({ issueId, defaultAgentId, onClose }: { issueId: string; defaultAgentId: string; onClose: () => void }) => (
    <div>
      <p>{`Create for ${issueId} with ${defaultAgentId}`}</p>
      <button onClick={onClose}>Close form</button>
    </div>
  ),
}));

let rows: WorkspaceWakeup[];
let queries: WorkspaceWakeupFilters[];
const list = vi.mocked(api.listWorkspaceWakeups);
const disable = vi.mocked(api.disableIssueWakeup);
const enable = vi.mocked(api.enableIssueWakeup);
function mount() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <WorkspaceWakeups />
    </QueryClientProvider>,
  );
}
beforeEach(() => {
  toast.dismiss();
  queries = [];
  rowLinks.length = 0;
  rows = ["a", "b"].map((id) => ({
    id,
    issue_id: `issue-${id}`,
    issue_identifier: `DEV-${id}`,
    issue_title: `Issue ${id}`,
    issue_closed: false,
    agent_id: id,
    agent_name: `Agent ${id}`,
    can_manage: true,
    active_runs: 0,
    task: null,
    kind: "event",
    mode: "continuous",
    event_types: ["task.completed"],
    filter_agent_id: null,
    filter_task_id: null,
    interval_seconds: null,
    cron_expression: null,
    timezone: "UTC",
    next_fire_at: null,
    enabled: true,
    revision: 1,
    disabled_at: null,
    last_task_id: null,
    last_error: null,
    source: "member" as const,
    runs_7d: 0,
  }));
  list.mockReset().mockImplementation(async (filters) => {
    queries.push(filters);
    return {
      items: rows,
      total: 60,
      counts: { all: 60, active: 58, paused: 0, disabled: 1, ended: 1 },
      agents: [
        { id: "a", name: "Agent a" },
        { id: "b", name: "Agent b" },
      ],
    };
  });
  disable.mockReset().mockResolvedValue(undefined);
  enable.mockReset().mockResolvedValue(undefined);
});

it("shows consumed running work separately from its off state and keeps transcript access", async () => {
  rows[0] = {
    ...rows[0]!,
    enabled: false,
    mode: "once",
    last_task_id: "run",
    active_runs: 1,
    task: {
      id: "run",
      agent_id: "a",
      issue_id: "issue-a",
      runtime_id: "runtime",
      status: "running",
      priority: 0,
      created_at: new Date().toISOString(),
      started_at: new Date().toISOString(),
      dispatched_at: null,
      completed_at: null,
      result: null,
      error: null,
    },
  };
  mount();
  const row = await screen.findByRole("row", { name: /Issue a/ });
  expect(within(row).getByText("Running")).toBeVisible();
  expect(within(row).getByText("Triggered")).toBeVisible();
  expect(within(row).queryByText("Completed")).toBeNull();
  expect(within(row).getByRole("button", { name: "Transcript" })).toBeVisible();
  expect(
    within(row).getByRole("button", { name: "Enable again" }),
  ).toBeDisabled();
  // A rule that is already off is not part of batch selection.
  expect(within(row).queryByRole("checkbox")).toBeNull();
  fireEvent.click(within(row).getByText("Issue a"));
  expect(rowLinks).toEqual(["/ws/issues/DEV-a"]);
});

it("confirms batch consequences and retains only failed selections for retry", async () => {
  disable.mockImplementation(async (_issue, id) => {
    if (id === "b") throw new Error("forbidden");
  });
  mount();
  await screen.findByText("Issue a");
  fireEvent.click(
    screen.getByRole("checkbox", {
      name: "Select all enabled wakeups",
    }),
  );
  fireEvent.click(screen.getByRole("button", { name: "Turn off selected" }));
  expect(
    screen.getByText(/Runs already in progress will continue/),
  ).toBeVisible();
  expect(disable).not.toHaveBeenCalled();
  fireEvent.click(
    screen.getByRole("button", { name: "Turn off" }),
  );
  await screen.findByText("Turned off 1; 1 failed. Failed items remain selected for retry.");
  expect(disable.mock.calls).toEqual([
    ["issue-a", "a"],
    ["issue-b", "b"],
  ]);
  expect(
    screen.getByRole("checkbox", { name: "Select DEV-a, Agent a" }),
  ).not.toBeChecked();
  expect(
    screen.getByRole("checkbox", { name: "Select DEV-b, Agent b" }),
  ).toBeChecked();
});

it("loads more in bounded pages and resets paging and selection on scope changes", async () => {
  const user = userEvent.setup();
  mount();
  await screen.findByText("Issue a");
  fireEvent.click(screen.getByRole("button", { name: "Load more" }));
  await waitFor(() => expect(queries.at(-1)).toMatchObject({ offset: 2, limit: 50 }));
  await screen.findByText("Issue a");
  fireEvent.click(
    screen.getByRole("checkbox", { name: "Select DEV-a, Agent a" }),
  );
  // The scope is the header's title; its menu carries the counts.
  await user.click(screen.getByRole("button", { name: "Waiting or running" }));
  await user.click(await screen.findByRole("menuitemradio", { name: /All wakeups\s*60/ }));
  await waitFor(() =>
    expect(queries.at(-1)).toMatchObject({
      scope: "all",
      offset: 0,
      limit: 50,
    }),
  );
  expect(screen.getByRole("button", { name: "All wakeups" })).toBeVisible();
  await waitFor(() =>
    expect(screen.queryByRole("button", { name: "Turn off selected" })).toBeNull(),
  );
  expect(screen.queryByRole("button", { name: /search/i })).toBeNull();
});

it("makes read-only rules non-selectable and surfaces inventory failures", async () => {
  rows[0]!.can_manage = false;
  const view = mount();
  await screen.findByText("Issue a");
  expect(
    screen.queryByRole("checkbox", { name: "Select DEV-a, Agent a" }),
  ).toBeNull();
  expect(
    screen.getByRole("switch", { name: "Wakeup for Agent a" }),
  ).toHaveAttribute("aria-disabled", "true");
  view.unmount();
  list.mockRejectedValue(new Error("offline"));
  mount();
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Could not load wakeups",
  );
  expect(screen.getByRole("button", { name: "Retry" })).toBeEnabled();
});


it("opens the shared prompt editor from a manageable row without loading all prompts", async () => {
  const [first, second] = rows;
  if (!first || !second) throw new Error("Missing wakeup fixtures");
  vi.mocked(api.listIssueWakeups).mockResolvedValue([{ ...first, instruction: "Inspect the result" }]);
  vi.mocked(api.editIssueWakeupInstruction).mockResolvedValue(undefined);
  second.can_manage = false;
  mount();
  const buttons = await screen.findAllByRole("button", { name: "Edit instructions" });
  expect(buttons[1]).toBeDisabled();
  expect(api.listIssueWakeups).not.toHaveBeenCalled();
  if (!buttons[0]) throw new Error("Missing edit button");
  fireEvent.click(buttons[0]);
  const input = await screen.findByRole("textbox", { name: "What to do when woken" });
  fireEvent.change(input, { target: { value: "Inspect and summarize" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(api.editIssueWakeupInstruction).toHaveBeenCalledWith("issue-a", "a", { instruction: "Inspect and summarize", expected_instruction: "Inspect the result", revision: 1 }));
});

const updateSystem = vi.mocked(api.updateIssueSystemWakeup);
const systemRow = (): WorkspaceWakeup => ({
  ...rows[0]!,
  id: "parent",
  issue_id: "parent",
  issue_identifier: "DEV-P",
  issue_title: "Parent issue",
  agent_id: "a",
  agent_name: "Emacs",
  source: "system",
  rule: "child_done",
  system_stage: 1,
  system_remaining: 1,
  event_types: [],
  revision: undefined,
  runs_7d: 3,
});

it("lists the sub-issue system rule with its source and turns it off per issue", async () => {
  updateSystem.mockReset().mockResolvedValue(undefined);
  rows = [systemRow()];
  mount();
  const row = await screen.findByRole("row", { name: /Parent issue/ });
  expect(row).toHaveTextContent("When stage 1's sub-issues all finish");
  expect(row).toHaveTextContent("Assignee · Emacs");
  expect(row).toHaveTextContent("System");
  expect(row).toHaveTextContent("Until the issue ends");
  expect(row).toHaveTextContent("3");
  // A system rule is not part of batch selection.
  expect(within(row).queryByRole("checkbox")).toBeNull();
  fireEvent.click(within(row).getByRole("switch"));
  await waitFor(() => expect(updateSystem).toHaveBeenCalledWith("parent", "child_done", { enabled: false }));
});

it("names a system rule that waits for delivery", async () => {
  rows = [{ ...systemRow(), condition: { type: "children_done", timing: "delivered" } }];
  mount();
  expect(await screen.findByRole("row", { name: /Parent issue/ })).toHaveTextContent("When all sub-issues are delivered");
});

it("shows a system rule save failure after leaving the wakeup list", async () => {
  let rejectRequest!: (error: Error) => void;
  updateSystem.mockReset().mockReturnValueOnce(new Promise((_, reject) => { rejectRequest = reject; }));
  rows = [systemRow()];
  renderWithI18n(<Toaster />);
  const view = mount();
  const row = await screen.findByRole("row", { name: /Parent issue/ });
  fireEvent.click(within(row).getByRole("switch"));
  await waitFor(() => expect(updateSystem).toHaveBeenCalled());
  view.unmount();

  await act(async () => { rejectRequest(new Error("offline")); });

  expect(await screen.findByText("Could not save the system rule.")).toBeVisible();
});

it("shows a disable failure after leaving the wakeup list", async () => {
  let rejectRequest!: (error: Error) => void;
  disable.mockReturnValueOnce(new Promise((_, reject) => { rejectRequest = reject; }));
  renderWithI18n(<Toaster />);
  const view = mount();
  fireEvent.click(await screen.findByRole("switch", { name: "Wakeup for Agent a" }));
  await waitFor(() => expect(disable).toHaveBeenCalled());
  view.unmount();

  await act(async () => { rejectRequest(new Error("offline")); });

  expect(await screen.findByText("Could not turn off wakeup")).toBeVisible();
});

it("shows who created a rule and how often it ran this week", async () => {
  rows[0] = { ...rows[0]!, source: "agent", source_agent_id: "a", source_agent_name: "Emacs", created_by_name: "Jiayuan", runs_7d: 4 };
  mount();
  const row = await screen.findByRole("row", { name: /Issue a/ });
  expect(row).toHaveTextContent("Emacs");
  expect(row).toHaveTextContent("4");
});

it("filters by source from the header's filter menu and resets it", async () => {
  const user = userEvent.setup();
  mount();
  await screen.findByRole("row", { name: /Issue a/ });
  await user.click(screen.getByRole("button", { name: "Filter" }));
  await user.click(await screen.findByRole("menuitem", { name: "Source" }));
  fireEvent.click(await screen.findByRole("menuitemradio", { name: "System" }));
  await waitFor(() => expect(queries.at(-1)).toMatchObject({ source: "system", offset: 0 }));
  expect(screen.getByRole("button", { name: "1 filter" })).toBeVisible();

  await user.click(screen.getByRole("button", { name: "Reset" }));
  await waitFor(() => expect(queries.at(-1)).toMatchObject({ source: "", scope: "active" }));
  expect(screen.queryByRole("button", { name: "Reset" })).toBeNull();
});

it("shows every system rule, turned-off ones included, from the default's customized count", async () => {
  mount();
  await screen.findByRole("row", { name: /Issue a/ });
  fireEvent.click(screen.getByRole("button", { name: "Issues with their own setting" }));
  await waitFor(() =>
    expect(queries.at(-1)).toMatchObject({ scope: "all", kind: "all", source: "system", agent_id: "", offset: 0 }),
  );
});

it("starts a new wakeup from the header", async () => {
  const user = userEvent.setup();
  mount();
  await screen.findByRole("row", { name: /Issue a/ });
  expect(screen.queryByRole("dialog", { name: "Pick issue" })).toBeNull();
  await user.click(screen.getByRole("button", { name: "New wakeup" }));
  expect(await screen.findByRole("dialog", { name: "Pick issue" })).toBeVisible();
});

it("warns about paused rules and jumps to them", async () => {
  const paused = { ...rows[1]!, id: "p", issue_identifier: "DEV-P", enabled: false, paused_reason: "rate" as const, event_types: ["comment.created"] };
  list.mockImplementation(async (filters) => {
    queries.push(filters);
    return {
      items: filters.scope === "paused" ? [paused] : rows,
      total: 2,
      counts: { all: 3, active: 2, paused: 1, disabled: 0, ended: 0 },
      agents: [],
    };
  });
  mount();
  const banner = await screen.findByRole("status");
  expect(banner).toHaveTextContent("1 wakeup was paused automatically: DEV-P");
  expect(banner).toHaveTextContent("more than 12 runs in an hour");
  fireEvent.click(within(banner).getByRole("button", { name: "View" }));
  await waitFor(() => expect(queries.at(-1)).toMatchObject({ scope: "paused", limit: 50 }));
});

it("opens the create form for the picked issue", async () => {
  const onOpenChange = vi.fn();
  const client = new QueryClient();
  const view = renderWithI18n(
    <QueryClientProvider client={client}>
      <WorkspaceWakeupCreate open onOpenChange={onOpenChange} />
    </QueryClientProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "DEV-x" }));
  // Regression: the picker's own close after a selection used to end the flow.
  expect(await screen.findByText("Create for issue-x with agent-x")).toBeVisible();
  expect(onOpenChange).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "Close form" }));
  expect(onOpenChange).toHaveBeenCalledWith(false);
  view.unmount();
  onOpenChange.mockClear();
  renderWithI18n(
    <QueryClientProvider client={client}>
      <WorkspaceWakeupCreate open onOpenChange={onOpenChange} />
    </QueryClientProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
  expect(onOpenChange).toHaveBeenCalledWith(false);
});

it("introduces wakeups when the workspace has none yet", async () => {
  const user = userEvent.setup();
  list.mockResolvedValue({
    items: [],
    total: 0,
    counts: { all: 0, active: 0, paused: 0, disabled: 0, ended: 0 },
    agents: [],
  });
  mount();
  const intro = await screen.findByRole("region", { name: "Bring agents back at the right moment" });
  expect(within(intro).getByRole("link", { name: /Read the docs/ })).toHaveAttribute(
    "href",
    "https://multica.ai/docs/issue-wakeups",
  );
  await user.click(within(intro).getByRole("button", { name: "New wakeup" }));
  expect(await screen.findByRole("dialog", { name: "Pick issue" })).toBeVisible();
});

it("keeps the empty list when only the current scope has no wakeups", async () => {
  list.mockResolvedValue({
    items: [],
    total: 0,
    counts: { all: 2, active: 0, paused: 0, disabled: 0, ended: 2 },
    agents: [],
  });
  mount();
  expect(await screen.findByText("No matching wakeups")).toBeInTheDocument();
  expect(screen.queryByRole("region", { name: "Bring agents back at the right moment" })).toBeNull();
});

it("shows when a timed rule fires next, but not when a condition is checked next", async () => {
  rows[0] = { ...rows[0]!, next_fire_at: "2099-01-01T09:00:00Z" };
  rows[1] = { ...rows[1]!, kind: "every", interval_seconds: 3600, next_fire_at: "2099-01-01T09:00:00Z" };
  mount();
  const condition = await screen.findByRole("row", { name: /Issue a/ });
  const timed = screen.getByRole("row", { name: /Issue b/ });
  expect(within(timed).getByTitle(/2099/)).toBeVisible();
  expect(within(condition).queryByTitle(/2099/)).toBeNull();
});
