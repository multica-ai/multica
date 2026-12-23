import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import type { InboxItem } from "@multica/core/types";
import { RESOURCES } from "../../locales";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { InboxContextMenuProvider } from "./inbox-context-menu";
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
    item: null,
    ...overrides,
  };
}

function notification(issueId: string, overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: `n-${issueId}`,
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "u-1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "status_changed",
    severity: "info",
    issue_id: issueId,
    title: `Title ${issueId}`,
    body: null,
    issue_status: "in_progress",
    issue_priority: null,
    read: true,
    archived: false,
    created_at: "2026-12-23T10:00:00Z",
    details: null,
    ...overrides,
  };
}

function renderList(entries: V1InboxWaitingEntry[], selectedKey = "") {
  const onSelect = vi.fn();
  const openInNewTab = vi.fn();
  const actions = { onMarkRead: vi.fn(), onMarkUnread: vi.fn(), onAction: vi.fn(), onDelete: vi.fn() };
  const navigation: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/inbox",
    hash: "",
    searchParams: new URLSearchParams(),
    openInNewTab,
    getShareableUrl: (path: string) => path,
  };
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <I18nProvider locale="en" resources={RESOURCES}>
        <NavigationProvider value={navigation}>
          <WorkspaceSlugProvider slug="acme">
            <InboxContextMenuProvider view="inbox" actions={actions}>
              <WaitingInboxList wsId="ws-1" entries={entries} selectedKey={selectedKey} onSelect={onSelect} />
            </InboxContextMenuProvider>
          </WorkspaceSlugProvider>
        </NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  );
  return { onSelect, openInNewTab, actions };
}

const row = (issueId: string) => screen.getByText(`Title ${issueId}`).closest('[role="button"]') as HTMLElement;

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
    const [open, other] = [row("1"), row("2")];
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

  it("opens a modified or middle click in a new tab without changing the open issue", () => {
    const { onSelect, openInNewTab } = renderList([wait({ issue_id: "1" })]);
    fireEvent.click(row("1"), { metaKey: true });
    fireEvent(row("1"), new MouseEvent("auxclick", { bubbles: true, cancelable: true, button: 1 }));
    expect(openInNewTab.mock.calls).toEqual([["/acme/issues/DEV-1"], ["/acme/issues/DEV-1"]]);
    expect(onSelect).not.toHaveBeenCalled();
  });

  it("moves between the rows, across the heading, with the arrow keys", () => {
    const entries = [wait({ issue_id: "1" }), wait({ issue_id: "2", scope: "workspace" })];
    const { onSelect } = renderList(entries, "1");
    fireEvent.keyDown(row("1"), { key: "ArrowDown" });
    expect(onSelect.mock.calls).toEqual([["2"]]);
    // Already at the top, and a modified arrow belongs to the browser.
    fireEvent.keyDown(row("1"), { key: "ArrowUp" });
    fireEvent.keyDown(row("1"), { key: "ArrowDown", altKey: true });
    expect(onSelect).toHaveBeenCalledTimes(1);
  });

  it("offers a notification's actions only on rows that still have one", () => {
    const { actions, onSelect } = renderList([wait({ issue_id: "1", item: notification("1") }), wait({ issue_id: "2" })]);
    fireEvent.contextMenu(row("2"));
    expect(screen.queryByRole("menu")).toBeNull();
    expect(within(row("2")).queryByRole("button", { name: "Notification actions" })).toBeNull();
    expect(within(row("1")).getByRole("button", { name: "Notification actions" })).toBeInTheDocument();

    fireEvent.contextMenu(row("1"));
    fireEvent.click(screen.getByRole("menuitem", { name: "Mark as unread" }));
    expect(actions.onMarkUnread).toHaveBeenCalledWith("n-1");
    fireEvent.contextMenu(row("1"));
    fireEvent.click(screen.getByRole("menuitem", { name: "Archive" }));
    expect(actions.onAction).toHaveBeenCalledWith("n-1");
    expect(onSelect).not.toHaveBeenCalled();
  });

  it("marks a row whose notification is unread", () => {
    renderList([
      wait({ issue_id: "1", item: notification("1", { read: false }) }),
      wait({ issue_id: "2", item: notification("2") }),
    ]);
    expect(row("1").querySelector('[data-mc="unread-dot"]')).not.toBeNull();
    expect(row("2").querySelector('[data-mc="unread-dot"]')).toBeNull();
  });

  it("shows a long reason in full on hover", () => {
    renderList([wait({ issue_id: "1", condition: { type: "pull_request", event: "checks_finished" } })]);
    expect(screen.getByText("Waiting for CI")).toHaveAttribute("title", "Waiting for CI");
  });

  it("says so when nothing is waiting", () => {
    renderList([]);
    expect(screen.getByText("Nothing waiting")).toBeInTheDocument();
    expect(screen.queryByRole("list")).toBeNull();
  });
});
