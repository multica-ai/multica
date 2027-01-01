import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiClient, setApiInstance } from "@multica/core/api";
import { IssueViewSchema } from "@multica/core/api/schemas";
import { createAuthStore, registerAuthStore } from "@multica/core/auth";
import { defaultStorage, setCurrentWorkspace } from "@multica/core/platform";
import type { User } from "@multica/core/types";
import { act, render as renderPage, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { getActiveTab, useTabStore } from "@/stores/tab-store";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@/stores/window-overlay-store", () => ({
  useWindowOverlayStore: Object.assign(() => null, { getState: () => ({ overlay: null, open: vi.fn(), close: vi.fn() }) }),
}));
import { DesktopNavigationProvider } from "./navigation";
import { IssueViewUrlSync, __resetIssueViewTabsForTests, initIssueViewTabs } from "./issue-view-tabs";

function render(page: React.ReactElement) {
  const client = new QueryClient();
  return renderPage(page, {
    wrapper: ({ children }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
  });
}

const KEY = "ws-1:workspace";
const WORKSPACE = { scope_type: "workspace" } as const;
let rendered: (string | null)[] = [];

function Probe() {
  const view = useActiveIssueViewStore((s) => s.active[KEY] ?? null);
  rendered.push(view);
  return <span data-testid="view">{view ?? "none"}</span>;
}

/** The active tab's page, remounted per tab the way TabContent does. */
function ActiveIssuesPage() {
  const tabId = useTabStore((s) => getActiveTab(s)?.id);
  return (
    <DesktopNavigationProvider>
      <IssueViewUrlSync key={tabId} scope={WORKSPACE}>
        <Probe />
      </IssueViewUrlSync>
    </DesktopNavigationProvider>
  );
}

const tabs = () => useTabStore.getState().byWorkspace.acme.tabs;
const activeUrl = () => getActiveTab(useTabStore.getState())!.url;
const shown = () => screen.getByTestId("view").textContent;

beforeEach(() => {
  Object.defineProperty(window, "desktopAPI", {
    configurable: true,
    value: { runtimeConfig: { ok: true, config: { appUrl: "https://app.example" } } },
  });
  __resetIssueViewTabsForTests();
  useActiveIssueViewStore.setState({ active: {} });
  useTabStore.getState().reset();
  useTabStore.getState().switchWorkspace("acme");
  initIssueViewTabs();
  rendered = [];
});

afterEach(() => {
  __resetIssueViewTabsForTests();
  setCurrentWorkspace(null, null);
  window.localStorage.clear();
});

function signIn() {
  const api = new ApiClient("https://api.example");
  setApiInstance(api);
  const auth = createAuthStore({ api, storage: defaultStorage });
  registerAuthStore(auth);
  auth.setState({ user: { id: "alice" } as User, status: "authenticated" });
  setCurrentWorkspace("acme", "ws-1");
  return api;
}

describe("desktop issue views per tab", () => {
  it("does not replace a newer tab URL when the saved view list arrives late", async () => {
    const api = signIn();
    const view = IssueViewSchema.parse({ id: "saved", workspace_id: "ws-1", owner_id: "alice" });
    const pending = Promise.withResolvers<typeof view[]>();
    api.listIssueViews = vi.fn(() => pending.promise);
    useActiveIssueViewStore.getState().setActive(KEY, view.id);
    useActiveIssueViewStore.setState({ active: {} });
    render(<ActiveIssuesPage />);
    expect(api.listIssueViews).toHaveBeenCalledTimes(1);
    const next = "/acme/issues?sort=priority";
    act(() => useTabStore.getState().navigateActiveSession(next));
    await act(async () => pending.resolve([view]));
    expect(activeUrl()).toBe(next);
    expect(shown()).toBe("none");
  });

  it("restores on workspace entry without imposing that choice on a new or parked tab", () => {
    signIn();
    useActiveIssueViewStore.getState().setActive(KEY, "working");
    useActiveIssueViewStore.setState({ active: {} });

    render(<ActiveIssuesPage />);
    expect(activeUrl()).toBe("/acme/issues?view=working");
    expect(getActiveTab(useTabStore.getState())!.history.stack).toEqual([activeUrl()]);
    const original = getActiveTab(useTabStore.getState())!.id;
    act(() => { useTabStore.getState().openTab("/acme/issues", "Issues", { activate: true }); });
    expect(shown()).toBe("none");
    act(() => useActiveIssueViewStore.getState().setActive(KEY, "subscribed"));
    act(() => useTabStore.getState().setActiveTab(original));
    expect(shown()).toBe("working");
  });

  it("opens a cmd+clicked view in its own tab, and each tab keeps its view", () => {
    useTabStore.getState().navigateActiveSession("/acme/issues?view=a");
    render(<ActiveIssuesPage />);
    expect(shown()).toBe("a");
    const tabA = getActiveTab(useTabStore.getState())!.id;

    act(() => {
      useTabStore.getState().openTab("/acme/issues?view=b", "B");
    });
    expect(tabs()).toHaveLength(2);
    expect(shown()).toBe("a");

    const tabB = tabs().find((t) => t.id !== tabA)!.id;
    rendered = [];
    act(() => useTabStore.getState().setActiveTab(tabB));
    expect(shown()).toBe("b");
    expect(rendered).not.toContain("a");

    act(() => useTabStore.getState().setActiveTab(tabA));
    expect(shown()).toBe("a");
    act(() => useTabStore.getState().setActiveTab(tabB));
    expect(shown()).toBe("b");
  });

  it("shows All issues in a tab opened without a view, whatever another tab has open", () => {
    useTabStore.getState().navigateActiveSession("/acme/issues?view=a");
    render(<ActiveIssuesPage />);

    act(() => {
      useTabStore.getState().openTab("/acme/issues", "Issues", { activate: true });
    });

    expect(activeUrl()).toBe("/acme/issues");
    expect(shown()).toBe("none");
  });

  it("writes view changes back to the tab's URL without adding history", () => {
    render(<ActiveIssuesPage />);
    const history = () => getActiveTab(useTabStore.getState())!.history.stack;

    act(() => useActiveIssueViewStore.getState().setActive(KEY, "c"));
    expect(activeUrl()).toBe("/acme/issues?view=c");
    act(() => useActiveIssueViewStore.getState().setActive(KEY, null));
    expect(activeUrl()).toBe("/acme/issues");
    expect(history()).toEqual(["/acme/issues"]);
  });

  it("keeps the tab's open view when its page is reached without one", () => {
    useTabStore.getState().navigateActiveSession("/acme/issues/MUL-1");
    useActiveIssueViewStore.getState().setActive(KEY, "a");
    useTabStore.getState().navigateActiveSession("/acme/issues");

    render(<ActiveIssuesPage />);

    expect(shown()).toBe("a");
    expect(activeUrl()).toBe("/acme/issues?view=a");
  });

  it("follows the URL back to the entry before a view was opened", () => {
    render(<ActiveIssuesPage />);
    act(() => {
      useActiveIssueViewStore.getState().setActive(KEY, "a");
      useTabStore.getState().navigateActiveSession("/acme/issues?view=a");
    });
    expect(shown()).toBe("a");

    act(() => useTabStore.getState().goBack());

    expect(activeUrl()).toBe("/acme/issues");
    expect(shown()).toBe("none");
  });

  it("leaves the outgoing page's view alone while the tab moves to another page", () => {
    // The tab's URL changes before the router swaps pages, so My issues is
    // still mounted when the URL already names the Issues page's view.
    useTabStore.getState().navigateActiveSession("/acme/my-issues?view=m");
    render(
      <DesktopNavigationProvider>
        <IssueViewUrlSync scope={{ scope_type: "my" }}>
          <span />
        </IssueViewUrlSync>
      </DesktopNavigationProvider>,
    );
    expect(useActiveIssueViewStore.getState().active["ws-1:my"]).toBe("m");

    act(() => useTabStore.getState().navigateActiveSession("/acme/issues?view=w"));

    expect(useActiveIssueViewStore.getState().active["ws-1:my"]).toBe("m");
    expect(activeUrl()).toBe("/acme/issues?view=w");
  });

  it("adopts the next project's view once the reused page renders that project", () => {
    const sync = (id: string) => (
      <DesktopNavigationProvider>
        <IssueViewUrlSync scope={{ scope_type: "project", scope_id: id }}>
          <span />
        </IssueViewUrlSync>
      </DesktopNavigationProvider>
    );
    const active = () => useActiveIssueViewStore.getState().active;
    useTabStore.getState().navigateActiveSession("/acme/projects/p1?view=a");
    const { rerender } = render(sync("p1"));

    act(() => useTabStore.getState().navigateActiveSession("/acme/projects/p2?view=b"));
    expect(active()["ws-1:project:p1"]).toBe("a");

    rerender(sync("p2"));
    expect(active()["ws-1:project:p1"]).toBe("a");
    expect(active()["ws-1:project:p2"]).toBe("b");
    expect(activeUrl()).toBe("/acme/projects/p2?view=b");
  });
});
