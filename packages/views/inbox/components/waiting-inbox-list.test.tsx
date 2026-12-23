import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { RESOURCES } from "../../locales";
import type { V1InboxWaitingEntry } from "./v1-inbox-sections";
import { WaitingInboxList } from "./waiting-inbox-list";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("../../common/use-viewing-timezone", () => ({ useViewingTimezone: () => "UTC" }));

function wait(overrides: Partial<V1InboxWaitingEntry> & { issue_id: string }): V1InboxWaitingEntry {
  return {
    id: `w-${overrides.issue_id}`,
    waiting_source: "self",
    agent_id: "agent-1",
    agent_name: "Atlas",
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
    condition: null,
    created_by_agent: true,
    created_at: "2026-12-23T10:00:00Z",
    waiting_until: null,
    issue_title: `Title ${overrides.issue_id}`,
    issue_identifier: `DEV-${overrides.issue_id}`,
    issue_status: "in_progress",
    scope: "mine",
    ...overrides,
  };
}

function renderList(entries: V1InboxWaitingEntry[], selectedKey = "") {
  const onSelect = vi.fn();
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <I18nProvider locale="en" resources={RESOURCES}>
        <WaitingInboxList wsId="ws-1" entries={entries} selectedKey={selectedKey} onSelect={onSelect} />
      </I18nProvider>
    </QueryClientProvider>,
  );
  return { onSelect };
}

describe("WaitingInboxList", () => {
  beforeEach(() => {
    vi.useFakeTimers({ now: new Date("2026-12-23T12:00:00Z"), toFake: ["Date"] });
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("names what each issue waits for, whoever set the wait", () => {
    renderList([
      wait({ issue_id: "1", condition: { type: "pull_request", event: "checks_finished" } }),
      wait({ issue_id: "2", condition: { type: "pull_request", event: "merged" } }),
      wait({ issue_id: "3", kind: "at", next_fire_at: "2026-12-30T09:00:00Z" }),
      wait({ issue_id: "4", kind: "at", next_fire_at: "2026-12-23T18:30:00Z" }),
      wait({ issue_id: "5", waiting_source: "blockers_done", agent_id: "", agent_name: "" }),
      wait({ issue_id: "6", waiting_source: "child_done" }),
      wait({ issue_id: "7", waiting_source: "child_done", condition: { type: "children_done", stage: 2 } }),
    ]);
    expect(screen.getAllByRole("button").map((row) => row.textContent)).toEqual([
      "Title 1DEV-1Waiting for CI",
      "Title 2DEV-2Waiting for the PR to merge",
      "Title 3DEV-3Resumes Dec 30, 09:00 AM",
      "Title 4DEV-4Resumes 06:30 PM",
      "Title 5DEV-5Waiting for blockers",
      "Title 6DEV-6Waiting for sub-issues",
      "Title 7DEV-7Waiting for stage 2",
    ]);
  });

  it("marks the open issue and opens another on click", () => {
    const { onSelect } = renderList([wait({ issue_id: "1" }), wait({ issue_id: "2" })], "1");
    const [open, other] = screen.getAllByRole("button");
    expect(open).toHaveAttribute("aria-current", "true");
    expect(other).not.toHaveAttribute("aria-current");
    fireEvent.click(other!);
    expect(onSelect).toHaveBeenCalledWith("2");
  });

  it("sets the rest of the workspace's issues apart under their own heading", () => {
    renderList([wait({ issue_id: "1" }), wait({ issue_id: "2", scope: "workspace" })]);
    const others = screen.getByRole("heading", { name: "Workspace others · 1" }).parentElement!;
    expect(within(others).getAllByRole("button")).toHaveLength(1);
    expect(within(others).getByText("Title 2")).toBeInTheDocument();
  });

  it("says so when nothing is waiting", () => {
    renderList([]);
    expect(screen.getByText("Nothing waiting")).toBeInTheDocument();
    expect(screen.queryByRole("list")).toBeNull();
  });
});
