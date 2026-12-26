import type { ReactNode } from "react";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import type { IssueUnread, IssueWaitingSummaryRow, PinnedItem } from "@multica/core/types";
import { useSidebarTreeStore } from "@multica/core/issues/stores/sidebar-tree-store";
import { renderWithI18n } from "../../test/i18n";
import { IssueContextMenuProvider } from "../../issues/actions";
import { V1_UNREAD_DOT_SLOT_CLASS } from "../rail-styles";
import { PinnedSection, usePanelPins } from "./pinned-section";

vi.mock("../../issues/actions/issue-actions-menu-items", () => ({
  contextPrimitives: {},
  IssueActionsMenuItems: ({ issue, variant }: { issue: { title: string }; variant?: string }) => (
    <div>{`${variant} menu: ${issue.title}`}</div>
  ),
}));
vi.mock("../../issues/actions/use-issue-actions", () => ({ useIssueActions: () => ({}) }));

const state = vi.hoisted(() => ({
  pins: [] as PinnedItem[],
  detail: { isPending: false, isError: false, data: null as unknown, error: null as unknown },
  unread: [] as IssueUnread[],
  waiting: [] as IssueWaitingSummaryRow[],
  deletePin: vi.fn(),
  replies: [] as string[],
}));

vi.mock("../../projects/components/project-chat-activity", () => ({
  useHasProjectReply: (id: string) => state.replies.includes(id),
  ProjectReplyMark: ({ projectId, className }: { projectId: string; className?: string }) =>
    state.replies.includes(projectId) ? <span role="img" aria-label="New reply from lead" className={className} /> : null,
}));

vi.mock("@multica/core/workspace/hooks", () => ({ useActorName: () => ({ getActorName: () => "Agent A" }) }));
vi.mock("../../common/use-viewing-timezone", () => ({ useViewingTimezone: () => "UTC" }));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => buildIssueStatusCatalog([]),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } }) => unknown) => selector({ user: { id: "user-1" } }),
}));
vi.mock("../app-shell-context", () => ({ useAppShell: () => ({ v1Enabled: true }) }));
vi.mock("../../navigation", () => ({
  useIntentNavigate: () => vi.fn(),
  useNavigation: () => ({ getShareableUrl: (path: string) => path }),
  AppLink: ({ children, href, ...props }: { children: ReactNode; href: string } & React.ComponentProps<"a">) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));
vi.mock("../../issues/components/status-icon", () => ({ StatusIcon: () => <span /> }));
vi.mock("@multica/ui/components/common/tooltip-hint", () => ({
  TooltipHint: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...actual, useWorkspacePaths: () => actual.paths.workspace("acme") };
});
vi.mock("@multica/core/pins/queries", () => ({ pinListOptions: () => ({ queryKey: ["pins"] }) }));
vi.mock("@multica/core/pins/mutations", () => ({
  useCreatePin: () => ({ mutate: vi.fn() }),
  useDeletePin: () => ({ mutate: state.deletePin }),
  useReorderPins: () => ({ mutate: vi.fn() }),
}));
vi.mock("@multica/core/issues/queries", () => ({ issueDetailOptions: () => ({ queryKey: ["issue"] }) }));
vi.mock("@multica/core/projects/queries", () => ({ projectDetailOptions: () => ({ queryKey: ["project"] }) }));
vi.mock("@multica/core/issue-views/queries", () => ({
  issueViewDetailOptions: () => ({ queryKey: ["view"] }),
}));
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: ({ queryKey, select }: { queryKey: readonly unknown[]; select?: (rows: unknown[]) => unknown }) => {
    if (queryKey[0] === "pins") return { data: state.pins };
    if (queryKey[0] === "issue-unread") return { data: select?.(state.unread) };
    if (queryKey[0] === "issue-waiting-summaries") return { data: select?.(state.waiting) };
    if (queryKey[0] === "issue" || queryKey[0] === "project") return state.detail;
    return { isPending: true, isError: false, data: undefined, error: null };
  },
}));

const pin = (n: number): PinnedItem => ({
  id: `pin-${n}`,
  workspace_id: "ws-1",
  user_id: "user-1",
  item_type: "issue",
  item_id: `issue-${n}`,
  position: n,
  created_at: "2026-05-06T00:00:00Z",
});

let activePinnedRoute = false;
function Harness({
  pathname,
  currentIssueId = null,
  variant = "panel",
}: {
  pathname: string;
  currentIssueId?: string | null;
  variant?: "panel" | "v1";
}) {
  const pins = usePanelPins("ws-1", "user-1", pathname, currentIssueId);
  activePinnedRoute = pins.isActivePinnedRoute;
  return (
    <IssueContextMenuProvider variant="sidebar">
      <PinnedSection pins={pins} wsId="ws-1" variant={variant} />
    </IssueContextMenuProvider>
  );
}

beforeEach(() => {
  state.pins = [pin(1)];
  state.detail = { isPending: false, isError: false, data: null, error: null };
  state.unread = [];
  state.replies = [];
  state.waiting = [];
  state.deletePin.mockReset();
  activePinnedRoute = false;
  useSidebarTreeStore.setState({ pinnedCollapsed: false });
});

describe("PinnedSection", () => {
  it("unpins items whose detail is gone", async () => {
    state.detail = { isPending: false, isError: true, data: null, error: new ApiError("missing", 404, "Not Found") };
    renderWithI18n(<Harness pathname="/acme/issues" />);
    await waitFor(() => expect(state.deletePin).toHaveBeenCalledTimes(1));
  });

  it("keeps pins through other errors", async () => {
    state.detail = { isPending: false, isError: true, data: null, error: new ApiError("error", 500, "Server Error") };
    renderWithI18n(<Harness pathname="/acme/issues" />);
    await waitFor(() => expect(state.deletePin).not.toHaveBeenCalled());
  });

  it("renders a loaded issue by its title and marks it active on its page", async () => {
    state.detail = {
      isPending: false,
      isError: false,
      data: { identifier: "MUL-123", title: "Keep this pin", status: "todo" },
      error: null,
    };
    renderWithI18n(<Harness pathname="/acme/issues/MUL-123" currentIssueId="issue-1" />);
    const row = (await screen.findByText("Keep this pin")).closest("a");
    expect(row).toHaveAttribute("href", "/acme/issues/MUL-123");
    expect(row).toHaveAttribute("aria-current", "page");
    expect(screen.queryByText("MUL-123 Keep this pin")).toBeNull();
    expect(activePinnedRoute).toBe(true);
  });

  it("shows an unread result next to what the pinned issue waits for", async () => {
    state.detail = {
      isPending: false,
      isError: false,
      data: { identifier: "MUL-123", title: "Keep this pin", status: "todo" },
      error: null,
    };
    state.waiting = [
      {
        issue_id: "issue-1",
        id: "w-1",
        agent_id: "agent-1",
        agent_name: "Agent A",
        kind: "event",
        mode: "once",
        event_types: [],
        condition: { type: "pull_request", event: "checks_finished" },
        expires_at: new Date(Date.now() + 3_600_000).toISOString(),
        waiting_source: "self",
      } as unknown as IssueWaitingSummaryRow,
    ];
    state.unread = [
      { issue_id: "issue-1", outcome: "manual", agent_id: null, task_id: null, created_at: new Date().toISOString(), comment_id: null },
    ];
    renderWithI18n(<Harness pathname="/acme/issues" />);
    const row = (await screen.findByText("Keep this pin")).closest("a")!;
    const [waiting, unread, ...rest] = within(row).getAllByRole("img");
    expect(waiting?.querySelector("svg")).not.toBeNull();
    expect(unread?.querySelector(".bg-brand")).not.toBeNull();
    expect(rest).toEqual([]);
  });

  it("opens the sidebar issue menu when a pinned issue is right-clicked", async () => {
    state.detail = {
      isPending: false,
      isError: false,
      data: { identifier: "MUL-123", title: "Keep this pin", status: "todo" },
      error: null,
    };
    renderWithI18n(<Harness pathname="/acme/issues" />);
    const row = (await screen.findByText("Keep this pin")).closest("a")!.parentElement!;
    fireEvent.contextMenu(row);

    expect(await screen.findByText("sidebar menu: Keep this pin")).toBeInTheDocument();
    expect(row).toHaveAttribute("data-popup-open");
  });

  it("previews five pins and only counts a hidden pin as active once expanded", () => {
    state.pins = Array.from({ length: 6 }, (_, i) => pin(i + 1));
    state.detail = {
      isPending: false,
      isError: false,
      data: { identifier: "MUL-1", title: "Pinned issue", status: "todo" },
      error: null,
    };
    renderWithI18n(<Harness pathname="/acme/issues/MUL-6" currentIssueId="issue-6" />);
    const lastPin = () => document.querySelectorAll("a")[5] ?? null;

    expect(lastPin()).toBeNull();
    expect(activePinnedRoute).toBe(false);
    expect(screen.getByRole("button", { name: "Show 1 more..." }).parentElement).not.toHaveAttribute(
      "data-slot",
      "panel-sticky-collapse",
    );

    fireEvent.click(screen.getByRole("button", { name: "Show 1 more..." }));
    expect(lastPin()).toHaveAttribute("aria-current", "page");
    expect(activePinnedRoute).toBe(true);
    expect(screen.getByRole("button", { name: "Show fewer" }).parentElement).toHaveAttribute(
      "data-slot",
      "panel-sticky-collapse",
    );

    fireEvent.click(screen.getByRole("button", { name: "Show fewer" }));
    expect(lastPin()).toBeNull();
  });

  it("collapses from the section label and stops claiming the active route", async () => {
    state.detail = {
      isPending: false,
      isError: false,
      data: { identifier: "MUL-123", title: "Keep this pin", status: "todo" },
      error: null,
    };
    renderWithI18n(<Harness pathname="/acme/issues/MUL-123" currentIssueId="issue-1" />);
    await screen.findByText("Keep this pin");
    expect(activePinnedRoute).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "Pinned" }));
    expect(useSidebarTreeStore.getState().pinnedCollapsed).toBe(true);
    expect(screen.getByRole("button", { name: "Pinned" })).toHaveAttribute("aria-expanded", "false");
    expect(activePinnedRoute).toBe(false);
    await waitFor(() => expect(screen.queryByText("Keep this pin")).toBeNull());
  });

  it("opens the project menu inside Pinned without opening the sidebar menu", async () => {
    state.pins = [{ ...pin(1), item_type: "project", item_id: "project-1" }];
    state.detail.data = { id: "project-1", title: "Rocket launch" };
    const sidebarMenu = vi.fn();
    renderWithI18n(
      <QueryClientProvider client={new QueryClient()}>
        <div onContextMenu={sidebarMenu}>
          <Harness pathname="/acme/issues" variant="v1" />
        </div>
      </QueryClientProvider>,
    );
    fireEvent.contextMenu(await screen.findByText("Rocket launch"), { clientX: 30, clientY: 60 });
    expect(sidebarMenu).not.toHaveBeenCalled();
    const menu = within(await screen.findByRole("menu"));
    expect(menu.getAllByRole("menuitem")[0]).toHaveTextContent("New issue in this project");
    expect(menu.queryByText(/Add to sidebar|Remove from sidebar|Delete/)).toBeNull();
    fireEvent.contextMenu(menu.getByRole("menuitem", { name: "Unpin" }));
    expect(sidebarMenu).not.toHaveBeenCalled();
    fireEvent.click(menu.getByRole("menuitem", { name: "Unpin" }));
    expect(state.deletePin).toHaveBeenCalledWith({ itemType: "project", itemId: "project-1" });
  });

  it("shows a pinned project's chosen icon, keeping the folder when it has none", async () => {
    state.pins = [{ ...pin(1), item_type: "project", item_id: "project-1" }];
    state.detail = { isPending: false, isError: false, data: { title: "Rocket launch", icon: "🚀" }, error: null };
    const { unmount } = renderWithI18n(<Harness pathname="/acme/issues" />);
    const iconSlot = async () => (await screen.findByText("Rocket launch")).closest("a")!.previousElementSibling;
    expect(await iconSlot()).toHaveTextContent("🚀");
    expect((await iconSlot())?.matches("svg")).toBe(false);
    unmount();

    state.detail = { isPending: false, isError: false, data: { title: "Rocket launch", icon: null }, error: null };
    renderWithI18n(<Harness pathname="/acme/issues" />);
    expect(await iconSlot()).not.toHaveTextContent("🚀");
    expect((await iconSlot())?.matches("svg")).toBe(true);
  });

  it("marks a pinned private project with a lock", async () => {
    state.pins = [{ ...pin(1), item_type: "project", item_id: "project-1" }];
    state.detail = { isPending: false, isError: false, data: { title: "Fundraise", icon: null, visibility: "private" }, error: null };
    const { unmount } = renderWithI18n(<Harness pathname="/acme/issues" />);
    const lock = await screen.findByRole("img", { name: "Visible to project members only" });
    expect(lock.closest("a")).toHaveTextContent("Fundraise");
    unmount();

    state.detail = { isPending: false, isError: false, data: { title: "Fundraise", icon: null, visibility: "workspace" }, error: null };
    renderWithI18n(<Harness pathname="/acme/issues" />);
    await screen.findByText("Fundraise");
    expect(screen.queryByRole("img", { name: "Visible to project members only" })).toBeNull();
  });

  it("puts a pinned project's unread dot in the same row-end slot as a pinned issue's", async () => {
    state.pins = [{ ...pin(1), item_type: "project", item_id: "project-1" }];
    state.detail = { isPending: false, isError: false, data: { id: "project-1", title: "Rocket launch", icon: null }, error: null };
    const { unmount } = renderWithI18n(<Harness pathname="/acme/issues" variant="v1" />);
    await screen.findByText("Rocket launch");
    expect(screen.queryByRole("img", { name: "New reply from lead" })).toBeNull();
    unmount();

    state.replies = ["project-1"];
    renderWithI18n(<Harness pathname="/acme/issues" variant="v1" />);
    const label = await screen.findByText("Rocket launch");
    const mark = screen.getByRole("img", { name: "New reply from lead" });
    expect(label.parentElement).not.toContainElement(mark);
    expect(label.closest("a")!.lastElementChild).toContainElement(mark);
    expect(mark).toHaveClass(...V1_UNREAD_DOT_SLOT_CLASS.split(" "));
  });

  // dnd-kit stops the release's click at the document without cancelling
  // it. Where React listens below the document (Desktop), it never sees that
  // click, so the row must not wait for it before opening on the next one.
  it("does not open the pin released at the end of a drag, and opens it on the next click", async () => {
    state.detail = {
      isPending: false,
      isError: false,
      data: { identifier: "MUL-123", title: "Keep this pin", status: "todo" },
      error: null,
    };
    renderWithI18n(<Harness pathname="/acme/issues" />);
    const row = (await screen.findByText("Keep this pin")).closest("a")!;
    const pointer = { isPrimary: true, button: 0, clientX: 30, clientY: 100 };
    fireEvent.pointerDown(row, pointer);
    fireEvent.pointerMove(document, { ...pointer, clientY: 110 });
    fireEvent.pointerUp(document, { ...pointer, clientY: 110 });

    expect(fireEvent.click(row)).toBe(false);

    await new Promise((resolve) => setTimeout(resolve, 60));
    expect(fireEvent.click(row)).toBe(true);
  });

  it("renders nothing without pins", () => {
    state.pins = [];
    const { container } = renderWithI18n(<Harness pathname="/acme/issues" />);
    expect(container).toBeEmptyDOMElement();
  });

  it("renders the V1 section header, chevron, and settings trigger when variant='v1'", async () => {
    state.detail = {
      isPending: false,
      isError: false,
      data: { identifier: "MUL-123", title: "Keep this pin", status: "todo" },
      error: null,
    };
    const { container } = renderWithI18n(<Harness pathname="/acme/issues" variant="v1" />);
    await screen.findByText("Keep this pin");

    const section = container.querySelector("[data-pinned-section]");
    expect(section?.className).toContain("group/section");
    expect(screen.getByRole("region", { name: "Pinned" })).toBe(section);

    const heading = screen.getByRole("heading", { level: 3, name: "Pinned" });
    const toggleBtn = screen.getByRole("button", { name: "Pinned" });
    expect(heading).toContainElement(toggleBtn);
    expect(toggleBtn.className).toContain("text-faint-foreground");
    expect(toggleBtn.querySelector("svg")?.getAttribute("class")).toContain("icon-chevron-right");
    expect(toggleBtn.querySelector("svg")?.getAttribute("class")).toContain("size-3");

    const settingsBtn = screen.getByRole("button", { name: "Pinned display" });
    expect(heading).not.toContainElement(settingsBtn);
    expect(settingsBtn.className).toContain("text-faint-foreground");
    expect(settingsBtn.className).toContain("hover:bg-sidebar-accent");
    expect(settingsBtn.querySelector("svg")?.getAttribute("class")).toContain("size-3");
    expect(settingsBtn.querySelector("svg")?.getAttribute("class")).not.toContain("size-3.5");

    fireEvent.click(toggleBtn);
    expect(useSidebarTreeStore.getState().pinnedCollapsed).toBe(true);
    expect(screen.getByRole("heading", { level: 3, name: "Pinned" })).toContainElement(toggleBtn);
    expect(screen.getByRole("heading", { level: 3, name: "Pinned" })).not.toContainElement(settingsBtn);
    await waitFor(() => expect(screen.queryByText("Keep this pin")).toBeNull());
  });

  it("wraps pinned issue and project icons in a uniform 16px slot in variant='v1'", async () => {
    state.pins = [pin(1)];
    state.detail = {
      isPending: false,
      isError: false,
      data: { identifier: "MUL-123", title: "Pinned issue", status: "todo" },
      error: null,
    };
    const { unmount } = renderWithI18n(<Harness pathname="/acme/issues" variant="v1" />);
    const issueIconSlot = (await screen.findByText("Pinned issue")).closest("a")!.previousElementSibling;
    expect(issueIconSlot?.className).toContain("size-4");
    unmount();

    state.pins = [{ ...pin(1), item_type: "project", item_id: "project-1" }];
    state.detail = { isPending: false, isError: false, data: { title: "Rocket launch", icon: "🚀" }, error: null };
    renderWithI18n(<Harness pathname="/acme/issues" variant="v1" />);
    const projectIconSlot = (await screen.findByText("Rocket launch")).closest("a")!.previousElementSibling;
    expect(projectIconSlot?.className).toContain("size-4");
    expect(projectIconSlot).toHaveTextContent("🚀");
    expect(projectIconSlot?.firstElementChild?.className).toContain("size-3.5");
  });
});
