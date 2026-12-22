import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { useV1SidebarStore } from "@multica/core/navigation";
import type { InboxItem } from "@multica/core/types";
import { RESOURCES } from "../../locales";
import { V1InboxSplitList } from "./v1-inbox-split-list";
import type { V1InboxWorkingEntry } from "./v1-inbox-sections";

vi.mock("./inbox-list", () => ({
  InboxList: ({
    items,
    onSelect,
  }: {
    items: InboxItem[];
    onSelect: (item: InboxItem) => void;
  }) => (
    <div data-testid="mock-needs-me-list">
      {items.map((item) => (
        <button key={item.id} type="button" onClick={() => onSelect(item)}>
          {item.title}
        </button>
      ))}
    </div>
  ),
}));

vi.mock("./inbox-list-item", () => ({
  useTimeAgo: () => () => "just now",
  InboxListItem: ({
    item,
    isSelected,
    onClick,
  }: {
    item: InboxItem;
    isSelected: boolean;
    onClick: () => void;
  }) => (
    <button
      type="button"
      data-testid={`working-row-${item.id}`}
      data-selected={isSelected ? "true" : "false"}
      onClick={onClick}
    >
      {item.title}
    </button>
  ),
}));

vi.mock("@multica/core/issues/queries", () => ({
  issueDetailOptions: (_wsId: string, issueId: string) => ({
    queryKey: ["issue", issueId],
    queryFn: async () => ({
      id: issueId,
      identifier: "DEV-5",
      title: "Queued after auto-archive",
      status: "in_progress",
    }),
    initialData: {
      id: issueId,
      identifier: "DEV-5",
      title: "Queued after auto-archive",
      status: "in_progress",
    },
  }),
}));

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    categoryOf: () => "in_progress",
    colorOf: () => null,
    iconOf: () => null,
  }),
}));

vi.mock("../../issues/utils/status-label", () => ({
  useStatusLabel: () => () => "In Progress",
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="working-avatar" />,
}));

vi.mock("../../issues/components/issue-agent-activity-indicator", () => ({
  IssueAgentActivityIndicator: () => <span data-testid="working-activity-indicator" />,
}));

vi.mock("../../issues/components/status-icon", () => ({
  StatusIcon: () => <span data-testid="working-status-icon" />,
}));

function makeItem(overrides: Partial<InboxItem>): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "u-1",
    actor_type: null,
    actor_id: null,
    type: "issue_assigned",
    severity: "info",
    issue_id: "issue-1",
    title: "Issue title",
    body: null,
    issue_status: null,
    read: false,
    archived: false,
    created_at: "2026-12-22T00:00:00Z",
    details: null,
    ...overrides,
  };
}

function wrap(ui: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return (
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={RESOURCES}>
        {ui}
      </I18nProvider>
    </QueryClientProvider>
  );
}

describe("V1InboxSplitList", () => {
  beforeEach(() => {
    useV1SidebarStore.setState({ byWorkspace: {}, lastWorkspacePath: {} });
  });

  it("renders Needs me items on top and both inbox + subscribed queued issues in collapsible Working shelf", () => {
    const onSelect = vi.fn();
    const onSelectIssue = vi.fn();
    const needsMe = [makeItem({ id: "nm-1", issue_id: "iss-1", title: "Needs review" })];
    const workingItem = makeItem({ id: "wk-1", issue_id: "iss-2", title: "Agent running" });
    const workingEntries: V1InboxWorkingEntry[] = [
      { kind: "inbox", key: "iss-2", issueId: "iss-2", item: workingItem },
      {
        kind: "issue",
        key: "iss-queued",
        issueId: "iss-queued",
        agentId: "agent-1",
        status: "queued",
        createdAt: "2026-12-22T01:00:00Z",
      },
    ];

    render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={needsMe}
          workingEntries={workingEntries}
          selectedKey=""
          onSelect={onSelect}
          onSelectIssue={onSelectIssue}
          onAction={vi.fn()}
        />,
      ),
    );

    expect(screen.getByText("Needs review")).toBeTruthy();
    expect(screen.getByText("Working")).toBeTruthy();
    expect(screen.getByTestId("working-row-wk-1")).toBeTruthy();
    expect(screen.getByText("Queued after auto-archive")).toBeTruthy();

    fireEvent.click(screen.getByTestId("working-row-wk-1"));
    expect(onSelect).toHaveBeenCalledWith(workingItem);

    fireEvent.click(screen.getByText("Queued after auto-archive"));
    expect(onSelectIssue).toHaveBeenCalledWith("iss-queued");

    // Collapse Working shelf
    fireEvent.click(screen.getByRole("button", { name: /Working/ }));
    expect(screen.queryByTestId("working-row-wk-1")).toBeNull();
    expect(useV1SidebarStore.getState().byWorkspace["ws-1"]?.inboxWorkingCollapsed).toBe(true);
  });

  it("auto-expands Working shelf when the selected issue lives in Working", () => {
    useV1SidebarStore.getState().setInboxWorkingCollapsed("ws-1", true);
    const workingEntries: V1InboxWorkingEntry[] = [
      {
        kind: "inbox",
        key: "iss-2",
        issueId: "iss-2",
        item: makeItem({ id: "wk-1", issue_id: "iss-2", title: "Agent running" }),
      },
    ];

    render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={[]}
          workingEntries={workingEntries}
          selectedKey="iss-2"
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
          onAction={vi.fn()}
        />,
      ),
    );

    expect(screen.getByText("Nothing waiting on you")).toBeTruthy();
    expect(screen.getByTestId("working-row-wk-1").getAttribute("data-selected")).toBe("true");
  });

  it("hides the Working shelf when there are no active working entries", () => {
    const needsMe = [makeItem({ id: "nm-1", issue_id: "iss-1", title: "Needs review" })];

    render(
      wrap(
        <V1InboxSplitList
          wsId="ws-1"
          needsMeItems={needsMe}
          workingEntries={[]}
          selectedKey=""
          onSelect={vi.fn()}
          onSelectIssue={vi.fn()}
          onAction={vi.fn()}
        />,
      ),
    );

    expect(screen.getByText("Needs review")).toBeTruthy();
    expect(screen.queryByText("Working")).toBeNull();
  });
});
