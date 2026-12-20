import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, within } from "@testing-library/react";
import type { Intent, IntentCard, IntentWarTable } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { WarTablePage } from "./war-table-page";

const mocks = vi.hoisted(() => ({
  board: undefined as IntentWarTable | undefined,
  pending: false,
  error: false,
  flag: true,
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey?: readonly unknown[]; enabled?: boolean }) => ({
    data: options.queryKey?.[3] === "war-table" && options.enabled !== false ? mocks.board : undefined,
    isPending: mocks.pending,
    isError: mocks.error,
    refetch: vi.fn(),
  }),
  useQueryClient: () => ({ invalidateQueries: vi.fn() }),
  useMutation: () => ({ mutate: vi.fn(), mutateAsync: vi.fn(), isPending: false }),
  queryOptions: (options: unknown) => options,
}));
vi.mock("@multica/core/api", () => ({ api: {} }));
vi.mock("@multica/core/config", () => ({ useFeatureEnabled: () => mocks.flag }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", slug: "acme" }),
  useWorkspacePaths: () => ({
    intents: () => "/acme/intents",
    intentDetail: (id: string) => `/acme/intents/${id}`,
    issueDetail: (ref: string) => `/acme/issues/${ref}`,
  }),
  issueRouteRef: (issue: { identifier: string }) => issue.identifier,
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => `Agent ${id}` }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));

function intent(id: string, title: string, parent: string | null = null): Intent {
  return {
    id,
    workspace_id: "ws-1",
    title,
    measure: `Measure for ${title}`,
    status: "on_track",
    status_changed_at: new Date(Date.now() - 3 * 86_400_000).toISOString(),
    owner_id: null,
    target_date: null,
    parent_intent_id: parent,
    position: 0,
    created_by_type: "member",
    created_by_id: "u-1",
    created_at: "",
    updated_at: "",
  };
}

function card(value: Intent | null, patch: Partial<IntentCard> = {}): IntentCard {
  return {
    intent: value,
    counts: { todo: 0, in_progress: 0, in_review: 0, blocked: 0, done_7d: 0, open: 0 },
    active_runs: [],
    last_movement: null,
    waiting: [],
    stuck: { blocked: 0, stalled_runs: 0, stale_reviews: 0 },
    tokens_7d: null,
    children: [],
    ...patch,
  };
}

function renderPage() {
  const adapter: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/intents",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
  };
  renderWithI18n(
    <NavigationProvider value={adapter}>
      <WarTablePage />
    </NavigationProvider>,
  );
}

beforeEach(() => {
  mocks.pending = false;
  mocks.error = false;
  mocks.flag = true;
  mocks.board = {
    generated_at: "",
    viewer_id: "u-1",
    intents: [
      card(intent("i-1", "Checkout flow converts on mobile"), {
        counts: { todo: 2, in_progress: 1, in_review: 1, blocked: 1, done_7d: 0, open: 5 },
        waiting: [
          {
            issue_id: "x-1", issue_identifier: "ACME-12", issue_title: "Approve the copy", kind: "decision",
            assignee_type: "member", assignee_id: "u-2", since: "2026-11-01T00:00:00Z", for_viewer: false,
          },
          {
            issue_id: "x-2", issue_identifier: "ACME-14", issue_title: "Review the layout", kind: "review",
            assignee_type: "member", assignee_id: "u-1", since: "2026-11-02T00:00:00Z", for_viewer: true,
          },
        ],
        active_runs: [
          { task_id: "t-1", agent_id: "a-1", issue_id: "x-3", issue_identifier: "ACME-15", issue_title: "Build", status: "running", started_at: null, last_progress_at: null, stalled: true },
        ],
        stuck: { blocked: 1, stalled_runs: 1, stale_reviews: 0 },
      }),
      card(intent("i-2", "Search answers in under a second", "i-1")),
    ],
    unassigned: card(null),
  };
});

describe("WarTablePage", () => {
  it("shows each intent with its bar, live agents, and waiting-on-you first", () => {
    renderPage();
    const article = screen.getByRole("link", { name: "Open Checkout flow converts on mobile" }).closest("article")!;
    const scope = within(article);
    expect(scope.getByRole("img", { name: /Issues by state: In review: 1, In progress: 1, To do: 2, Blocked: 1/ })).toBeInTheDocument();
    expect(scope.getByText("Agent a-1")).toBeInTheDocument();
    expect(scope.getByText("stalled")).toBeInTheDocument();
    const waitingLinks = scope.getAllByRole("link").filter((link) => link.getAttribute("href")?.startsWith("/acme/issues/"));
    expect(waitingLinks.map((link) => link.getAttribute("href"))).toEqual(["/acme/issues/ACME-14", "/acme/issues/ACME-12"]);
    expect(scope.getByText("Blocked: 1")).toBeInTheDocument();
    expect(scope.queryByText(/Reviews older than/)).not.toBeInTheDocument();
    expect(scope.getByText("for 3 d")).toBeInTheDocument();
  });

  it("nests sub-intents under their parent", () => {
    renderPage();
    const group = screen.getByRole("region", { name: "Sub-intents of Checkout flow converts on mobile" });
    expect(within(group).getByRole("link", { name: "Open Search answers in under a second" })).toBeInTheDocument();
  });

  it("hides empty sections and the unassigned card when it has no issues", () => {
    renderPage();
    const empty = screen.getByRole("link", { name: "Open Search answers in under a second" }).closest("article")!;
    expect(within(empty).queryByRole("img")).not.toBeInTheDocument();
    expect(within(empty).queryByText("Working now")).not.toBeInTheDocument();
    expect(within(empty).queryByText("Waiting on a person")).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Open No intent" })).not.toBeInTheDocument();
  });

  it("shows the unassigned card last when it has issues", () => {
    mocks.board!.unassigned = card(null, { counts: { todo: 3, in_progress: 0, in_review: 0, blocked: 0, done_7d: 0, open: 3 } });
    renderPage();
    const links = screen.getAllByRole("link", { name: /^Open / });
    expect(links.at(-1)).toHaveAccessibleName("Open No intent");
  });

  it("leads with the summary strip", () => {
    renderPage();
    const strip = screen.getByRole("region", { name: "At a glance" });
    expect(within(strip).getByText("Waiting on you").nextSibling).toHaveTextContent("1");
    expect(within(strip).getByText("Live runs").nextSibling).toHaveTextContent("1");
  });

  it("offers to create the first intent on an empty board", () => {
    mocks.board = { generated_at: "", viewer_id: "u-1", intents: [], unassigned: card(null) };
    renderPage();
    expect(screen.getByText("No intents yet")).toBeInTheDocument();
    // The header keeps its icon button; the empty state adds a labelled one.
    expect(screen.getAllByRole("button", { name: "New intent" })).toHaveLength(2);
  });

  it("says the feature is off instead of asking the server when the flag is off", () => {
    mocks.flag = false;
    renderPage();
    expect(screen.getByText("Intents aren't turned on for this workspace.")).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "At a glance" })).not.toBeInTheDocument();
  });
});
