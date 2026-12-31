import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import PullRequestsPage from "./pull-requests-page";

// The animated digits render in a shadow root outside jsdom's text queries.
vi.mock("@multica/ui/components/ui/number-flow", () => ({
  NumberFlow: ({ value }: { value: number }) => <span>{value}</span>,
}));

const list = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", async (original) => ({
  ...(await original<typeof import("@multica/core/api")>()),
  api: { listWorkspacePullRequests: list },
}));

const task = {
  id: "one", identifier: "LAB-1", title: "Plan", project_id: "p", project_title: "Tools",
  assignee_type: "agent", assignee_id: "a",
};
const other = {
  id: "two", identifier: "LAB-2", title: "Build", project_id: "q", project_title: "Web",
  assignee_type: "member", assignee_id: "a",
};
const first = {
  id: "1", provider: "github", repo_owner: "org", repo_name: "kit", number: 5,
  title: "First", state: "open", html_url: "https://github.com/org/kit/pull/5",
  issues: [task, other], author_login: "sky", pr_updated_at: null, checks_conclusion: null,
};
const second = {
  ...first, id: "2", title: "Second", state: "draft", provider: "gitlab", author_login: null,
  html_url: "https://gitlab.example/org/kit/-/merge_requests/5", issues: [other], checks_conclusion: "failed",
};

function mount() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(workspaceKeys.list(), [{ id: "ws", slug: "demo" }]);
  client.setQueryData(workspaceKeys.members("ws"), [{ user_id: "a", name: "River" }]);
  client.setQueryData(workspaceKeys.agentNames("ws"), []);
  client.setQueryData(workspaceKeys.agents("ws"), [{ id: "a", name: "Orbit" }]);
  client.setQueryData(workspaceKeys.squads("ws"), []);
  const navigation = {
    pathname: "/demo/pull-requests", searchParams: new URLSearchParams(), hash: "",
    push: vi.fn(), replace: vi.fn(), back: vi.fn(), getShareableUrl: (path: string) => path,
  };
  renderWithI18n(
    <QueryClientProvider client={client}>
      <WorkspaceSlugProvider slug="demo">
        <NavigationProvider value={navigation}><PullRequestsPage /></NavigationProvider>
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
  return userEvent.setup();
}

beforeEach(() => { list.mockReset(); });

it("links every issue, separates providers and filters without detail reads", async () => {
  list.mockResolvedValue([first, second]);
  const user = mount();
  expect(await screen.findByRole("link", { name: /First/ })).toHaveAttribute("href", first.html_url);
  expect(screen.getByRole("link", { name: /LAB-1/ })).toHaveAttribute("href", "/demo/issues/LAB-1");
  expect(screen.getAllByRole("link", { name: /LAB-2/ })).toHaveLength(2);
  expect(screen.getByText("Unknown author", { exact: false })).toBeInTheDocument();
  expect(screen.getByText("CI unavailable")).toBeInTheDocument();
  expect(screen.getByText("Review status unavailable")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: /^Draft/ }));
  await waitFor(() => expect(screen.queryByRole("link", { name: /First/ })).toBeNull());
  expect(screen.getByRole("link", { name: /Second/ })).toHaveAttribute("href", second.html_url);
  await user.click(screen.getByRole("button", { name: "Reset" }));
  await screen.findByRole("link", { name: /First/ });
  await user.click(screen.getByRole("combobox", { name: "Repository" }));
  await user.click(await screen.findByRole("option", { name: /GitHub/ }));
  await waitFor(() => expect(screen.queryByRole("link", { name: /Second/ })).toBeNull());
  expect(await screen.findByRole("link", { name: /First/ })).toBeInTheDocument();
  expect(list).toHaveBeenCalledExactlyOnceWith("ws");
});

it("matches project and typed assignee on the same link and clears an empty filter", async () => {
  list.mockResolvedValue([first]);
  const user = mount();
  await user.click(await screen.findByRole("combobox", { name: "Project" }));
  await user.click(await screen.findByRole("option", { name: "Tools" }));
  await user.click(screen.getByRole("combobox", { name: "Assignee" }));
  await user.click(await screen.findByRole("option", { name: "River" }));
  expect(await screen.findByText("No results")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Clear filters" }));
  expect(await screen.findByRole("link", { name: /First/ })).toBeInTheDocument();
});

it("recovers from a failed request to a genuine empty state", async () => {
  list.mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce([]);
  const user = mount();
  expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load pull requests");
  await user.click(screen.getByRole("button", { name: "Retry" }));
  expect(await screen.findByText("No linked pull requests.")).toBeInTheDocument();
  expect(list).toHaveBeenCalledTimes(2);
});

it("counts each PR once, prioritizes failures and keeps stale checks out of the count", async () => {
  list.mockResolvedValue([
    first, second,
    { ...first, id: "3", state: "closed", title: "Third", snapshot_stale: true, checks_conclusion: "failed" },
    { ...first, id: "4", state: "merged", title: "Fourth", checks_conclusion: "passed" },
  ]);
  const user = mount();
  await screen.findByRole("link", { name: /First/ });
  for (const name of ["All", "Open", "Draft", "Merged", "Closed", "CI failed"]) {
    const button = screen.getByRole("button", { name: new RegExp(`^${name}`) });
    expect(button).toHaveTextContent(name === "All" ? "4" : "1");
  }
  expect(screen.getByText("CI outdated")).toBeInTheDocument();
  await user.click(screen.getByRole("combobox", { name: "Latest activity" }));
  await user.click(await screen.findByRole("option", { name: "Failures first" }));
  await waitFor(() => expect(screen.getAllByRole("listitem")[0]).toHaveTextContent("Second"));
  await user.click(screen.getByRole("button", { name: /^CI failed/ }));
  await waitFor(() => expect(screen.getAllByRole("listitem")).toHaveLength(1));
  expect(screen.getByRole("listitem")).toHaveTextContent("Second");
});
