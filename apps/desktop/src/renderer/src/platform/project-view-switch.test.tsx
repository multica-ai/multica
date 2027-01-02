import { act, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { getIssueSurfaceViewStore } from "@multica/core/issues/stores/surface-view-store";
import type { Project } from "@multica/core/types";
import en from "@multica/views/locales/en";
import { issueViewTarget } from "@multica/core/issue-views/view-target";
import { paths } from "@multica/core/paths";
import { useNavigation } from "@multica/views/navigation";
import { ProjectWorkbench } from "../../../../../../packages/views/projects/components/project-workbench";
import { getActiveTab, useTabStore } from "@/stores/tab-store";
import { DesktopNavigationProvider } from "./navigation";
import { IssueViewUrlSync } from "./issue-view-tabs";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
// This navigation harness does not bootstrap the desktop auth store.
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: null, isLoading: true, isError: false }),
}));
vi.mock("@multica/core/issue-statuses/hooks", () => ({ useIssueStatuses: () => ({ statuses: [] }) }));
vi.mock("@multica/core/projects", () => ({ createOverviewDraft: () => ({}) }));
vi.mock("../../../../../../packages/views/projects/components/project-workbench-chat", () => ({
  ProjectWorkbenchChat: ({ navigation }: { navigation: ReactNode }) => navigation,
}));
vi.mock("../../../../../../packages/views/projects/components/project-workbench-overview", () => ({ ProjectWorkbenchOverview: () => null }));
vi.mock("../../../../../../packages/views/issues/components/issue-detail", () => ({ IssueDetail: () => null }));
vi.mock("../../../../../../packages/views/issues/components/issues-header", () => ({
  IssueDisplayControls: () => null, IssueFilterMenu: () => null,
}));
vi.mock("../../../../../../packages/views/issue-views/view-header", () => ({
  IssueViewHeader: ({ afterTitle }: { afterTitle: ReactNode }) => afterTitle,
}));
vi.mock("../../../../../../packages/views/issues/surface/issue-surface", () => ({
  IssueSurface: ({ renderHeader }: { renderHeader: (args: { controller: object }) => ReactNode }) =>
    renderHeader({ controller: {} }),
  IssueSurfaceWithStore: () => null,
}));

const project = { id: "p", title: "Project", workspace_id: "ws" } as Project;
const key = "ws:project:p";
const url = "/acme/projects/p";
const active = () => useActiveIssueViewStore.getState().active[key];

function Workbench() {
  const { searchParams } = useNavigation();
  return (
    <ProjectWorkbench
      project={project}
      openTasks={searchParams.get("tab") === "issues"}
      openConversation={searchParams.get("tab") === "chat"}
      onUpdate={vi.fn()}
      onStatusChange={vi.fn()}
      onOpenWorkflow={vi.fn()}
    />
  );
}

function mount(path: string) {
  useTabStore.getState().navigateActiveSession(path);
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nProvider locale="en" resources={{ en }}>
        <DesktopNavigationProvider>
          <IssueViewUrlSync scope={{ scope_type: "project", scope_id: "p" }}>
            <Workbench />
          </IssueViewUrlSync>
        </DesktopNavigationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  useActiveIssueViewStore.setState({ active: {} });
  useTabStore.getState().reset();
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("keeps a saved table and the default board filter across chat and a project revisit", () => {
  vi.stubGlobal("desktopAPI", { runtimeConfig: { ok: true, config: { appUrl: "https://app.example" } } });
  useTabStore.getState().switchWorkspace("acme");
  const first = mount(url);
  const tasks = () => screen.getByTestId("project-workbench-expand-btn");
  const chat = () => screen.getByTestId("project-workbench-restore-split-btn");
  fireEvent.click(tasks());
  const board = getIssueSurfaceViewStore("project:p");
  act(() => {
    board.setState({ priorityFilters: ["high"] });
    getIssueSurfaceViewStore("view:saved").getState().setViewMode("table");
    useActiveIssueViewStore.getState().setActive(key, "saved");
  });
  expect(getActiveTab(useTabStore.getState())?.url).toBe(url + "?view=saved");
  fireEvent.click(chat());
  expect.soft(tasks()).toHaveTextContent("Issue table");
  fireEvent.click(tasks());
  expect.soft(active()).toBe("saved");
  expect.soft(board.getState().priorityFilters).toEqual(["high"]);
  fireEvent.click(chat());
  first.unmount();
  useTabStore.getState().navigateActiveSession("/acme/issues");
  const second = mount(url);
  expect(tasks()).toBeVisible();
  expect(tasks()).toHaveTextContent("Issue table");
  const restoredUrl = getActiveTab(useTabStore.getState())!.url;
  expect(restoredUrl).toBe(url + "?view=saved&tab=chat");
  second.unmount();
  useActiveIssueViewStore.setState({ active: {} });
  const refreshed = mount(restoredUrl);
  expect(tasks()).toBeVisible();
  expect(tasks()).toHaveTextContent("Issue table");
  fireEvent.click(tasks());
  expect(getActiveTab(useTabStore.getState())?.url).toBe(url + "?view=saved");
  expect(active()).toBe("saved");
  expect(board.getState().priorityFilters).toEqual(["high"]);
  refreshed.unmount();
});

it("opens a sidebar view from the same project chat and returns to chat on reload", () => {
  vi.stubGlobal("desktopAPI", { runtimeConfig: { ok: true, config: { appUrl: "https://app.example" } } });
  useTabStore.getState().switchWorkspace("acme");
  const first = mount(url);
  const target = issueViewTarget("ws", { id: "saved", scope_type: "project", scope_id: "p" },
    paths.workspace("acme"), true);
  expect(screen.getByTestId("project-workbench-expand-btn")).toBeVisible();
  act(() => {
    useActiveIssueViewStore.getState().setActive(target.containerKey, "saved");
    useTabStore.getState().navigateActiveSession(target.href);
  });
  const chat = screen.getByTestId("project-workbench-restore-split-btn");
  expect(chat).toBeVisible();
  expect(active()).toBe("saved");
  fireEvent.click(chat);
  const restoredUrl = getActiveTab(useTabStore.getState())!.url;
  expect(restoredUrl).toBe(url + "?view=saved&tab=chat");
  first.unmount();
  useActiveIssueViewStore.setState({ active: {} });
  const refreshed = mount(restoredUrl);
  expect(screen.getByTestId("project-workbench-expand-btn")).toBeVisible();
  expect(active()).toBe("saved");
  refreshed.unmount();
});
