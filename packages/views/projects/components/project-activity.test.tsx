import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import type { ProjectActivityEntry } from "@multica/core/types";
import { beforeEach, describe, expect, it, vi } from "vitest";
import common from "../../locales/en/common.json";
import issues from "../../locales/en/issues.json";
import projects from "../../locales/en/projects.json";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import {
  IssuePeekActionsContext,
  IssuePeekPreferPlainClickContext,
  type IssuePeekActions,
} from "../../issues/surface/peek-context";
import { ProjectActivityFeed } from "./project-activity";

const listProjectActivity = vi.fn();

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { id: string; identifier?: string | null }) => issue.identifier || issue.id,
  useWorkspacePaths: () => ({
    issueDetail: (ref: string) => `/dev/issues/${ref}`,
  }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Alice" }),
}));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    statuses: [],
    categoryOf: () => "started",
    colorOf: () => null,
    iconOf: () => null,
  }),
}));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="avatar" />,
}));
vi.mock("../../issues/components/status-icon", () => ({
  StatusIcon: () => <span data-testid="status-icon" />,
}));
vi.mock("../../issues/utils/status-label", () => ({
  useStatusLabel: () => (status: string) => status,
}));

const nav: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/dev/projects/proj-1",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (p) => p,
};

function makeEntry(id: string, issueId: string, identifier: string, title: string): ProjectActivityEntry {
  return {
    id,
    issue_id: issueId,
    issue_identifier: identifier,
    issue_title: title,
    issue_status: "in_progress",
    actor_type: "member",
    actor_id: "user-1",
    action: "created",
    details: {},
    created_at: new Date().toISOString(),
  } as unknown as ProjectActivityEntry;
}

function renderFeed(peek?: IssuePeekActions) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const content = <ProjectActivityFeed projectId="proj-1" />;
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { common, issues, projects } }}>
        <NavigationProvider value={nav}>
          {peek ? (
            <IssuePeekActionsContext.Provider value={peek}>
              <IssuePeekPreferPlainClickContext.Provider value={true}>
                {content}
              </IssuePeekPreferPlainClickContext.Provider>
            </IssuePeekActionsContext.Provider>
          ) : (
            content
          )}
        </NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("ProjectActivityFeed", () => {
  beforeEach(() => {
    listProjectActivity.mockReset();
    vi.mocked(nav.push).mockReset();
    setApiInstance({ listProjectActivity } as unknown as ApiClient);
  });

  it("distinguishes empty, load failure with retry, and load more", async () => {
    listProjectActivity.mockRejectedValueOnce(new Error("network down"));
    renderFeed();

    expect(await screen.findByTestId("project-activity-error")).toHaveTextContent("Couldn’t load activity.");
    expect(screen.queryByTestId("project-activity-empty")).toBeNull();

    // Retry recovers into empty state
    listProjectActivity.mockResolvedValueOnce({ entries: [], next_cursor: null });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByTestId("project-activity-empty")).toBeInTheDocument();
  });

  it("supports load more and retries a failed next page without dropping loaded entries", async () => {
    listProjectActivity.mockResolvedValueOnce({
      entries: [makeEntry("a1", "i1", "DEV-1", "First issue")],
      next_cursor: "cursor-2",
    });
    renderFeed();

    expect(await screen.findByText("First issue")).toBeInTheDocument();
    const loadMore = screen.getByTestId("project-activity-load-more");

    listProjectActivity.mockRejectedValueOnce(new Error("timeout"));
    fireEvent.click(loadMore);

    expect(await screen.findByTestId("project-activity-load-more-error")).toBeInTheDocument();
    expect(screen.getByText("First issue")).toBeInTheDocument();

    listProjectActivity.mockResolvedValueOnce({
      entries: [makeEntry("a2", "i2", "DEV-2", "Second issue")],
      next_cursor: null,
    });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Second issue")).toBeInTheDocument();
    expect(screen.queryByTestId("project-activity-load-more")).toBeNull();
  });

  it("opens issue links via in-place peek inside workbench while keeping native navigation outside", async () => {
    listProjectActivity.mockResolvedValue({
      entries: [makeEntry("a1", "i1", "DEV-1", "First issue")],
      next_cursor: null,
    });
    const peek: IssuePeekActions = {
      open: vi.fn(),
      toggle: vi.fn(),
      close: vi.fn(),
      publishColumns: vi.fn(),
    };
    const { unmount } = renderFeed(peek);

    const link = await screen.findByRole("link", { name: /DEV-1/ });
    fireEvent.click(link);
    expect(peek.open).toHaveBeenCalledWith("i1", { anchorId: "activity:a1" });
    expect(nav.push).not.toHaveBeenCalled();

    unmount();
    renderFeed();
    const legacyLink = await screen.findByRole("link", { name: /DEV-1/ });
    fireEvent.click(legacyLink);
    await waitFor(() => expect(nav.push).toHaveBeenCalledWith("/dev/issues/DEV-1"));
  });
});
