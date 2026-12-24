import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "@multica/core/api";
import { childIssuesOptions, issueKeys } from "@multica/core/issues/queries";
import { useExecutionLogStore, type IssueSidebarSection } from "@multica/core/issues/stores";
import type { AgentTask, Issue } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { ExecutionLogSection } from "./execution-log-section";
import { IssueSidebarSectionsInOrder } from "./issue-sidebar-loading";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));

const shown = (id: IssueSidebarSection) =>
  !document.querySelector(`[data-issue-sidebar-section="${id}"]`)!.classList.contains("invisible");
const checkbox = () => screen.getByRole("checkbox", { name: "Include sub-issues" });
const child = { id: "child-issue" } as Issue;

// The issue page's own reading of the sub-issue list.
function Log() {
  const { data = [] } = useQuery(childIssuesOptions("ws-1", "issue-1"));
  return <ExecutionLogSection issueId="issue-1" hasChildren={data.length > 0} />;
}

// The issue's own runs are cached; the rest answers on demand unless given.
function renderSidebar({ subIssues, subIssueRuns }: { subIssues?: Issue[]; subIssueRuns?: AgentTask[] } = {}) {
  const client = new ApiClient("https://api.example.test");
  setApiInstance(client);
  let answerRuns!: (tasks: AgentTask[]) => void;
  let answerSubIssues!: (response: { issues: Issue[] }) => void;
  let failSubIssues!: (error: Error) => void;
  const listRuns = vi.spyOn(client, "listTasksByIssue").mockImplementation(() => new Promise((resolve) => { answerRuns = resolve; }));
  vi.spyOn(client, "listChildIssues").mockImplementation(() => new Promise((resolve, reject) => {
    answerSubIssues = resolve;
    failSubIssues = reject;
  }));
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  queryClient.setQueryData(issueKeys.tasks("issue-1"), []);
  if (subIssues) queryClient.setQueryData(issueKeys.children("ws-1", "issue-1"), subIssues);
  if (subIssueRuns) queryClient.setQueryData(issueKeys.subtreeTasks("issue-1"), subIssueRuns);
  renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <IssueSidebarSectionsInOrder
        issueId="issue-1"
        available={["execution_log", "metadata"]}
        loading={{}}
        sections={{
          execution_log: <Log />,
          metadata: <section>metadata</section>,
        } as Record<IssueSidebarSection, React.ReactNode>}
      />
    </QueryClientProvider>,
  );
  return {
    queryClient,
    listRuns,
    answerRuns: () => act(async () => answerRuns([])),
    answerSubIssues: (issues: Issue[]) => act(async () => answerSubIssues({ issues })),
    failSubIssues: () => act(async () => failSubIssues(new Error("unavailable"))),
  };
}

const isWatched = (queryClient: QueryClient) =>
  queryClient.getQueryCache().find({ queryKey: issueKeys.subtreeTasks("issue-1"), exact: true })?.isActive() ?? false;

describe("execution log in the issue sidebar", () => {
  beforeEach(() => useExecutionLogStore.setState({ includeSubIssues: false }));
  afterEach(() => vi.restoreAllMocks());

  it("waits for the sub-issue runs when the saved choice includes them", async () => {
    useExecutionLogStore.setState({ includeSubIssues: true });
    const { listRuns, answerRuns } = renderSidebar({ subIssues: [child] });
    expect(listRuns).toHaveBeenCalledExactlyOnceWith("issue-1", true, { view: "timeline" });
    expect(shown("execution_log")).toBe(false);
    expect(shown("metadata")).toBe(false);
    await answerRuns();
    await waitFor(() => expect(shown("execution_log")).toBe(true));
    expect(shown("metadata")).toBe(true);
  });

  it("waits for a sub-issue list that arrives after both lists of runs", async () => {
    useExecutionLogStore.setState({ includeSubIssues: true });
    const { answerSubIssues } = renderSidebar({ subIssueRuns: [] });
    expect(shown("execution_log")).toBe(false);
    await answerSubIssues([child]);
    await waitFor(() => expect(shown("execution_log")).toBe(true));
    expect(checkbox()).toBeChecked();
  });

  it("does not wait for a sub-issue list that failed to load", async () => {
    useExecutionLogStore.setState({ includeSubIssues: true });
    const { failSubIssues } = renderSidebar({ subIssueRuns: [] });
    expect(shown("metadata")).toBe(false);
    await failSubIssues();
    await waitFor(() => expect(shown("metadata")).toBe(true));
  });

  it("stops following sub-issue runs without sub-issues or once the box is unticked", async () => {
    useExecutionLogStore.setState({ includeSubIssues: true });
    const { queryClient, answerSubIssues } = renderSidebar({ subIssueRuns: [] });
    expect(isWatched(queryClient)).toBe(true);
    await answerSubIssues([]);
    await waitFor(() => expect(isWatched(queryClient)).toBe(false));

    act(() => { queryClient.setQueryData(issueKeys.children("ws-1", "issue-1"), [child]); });
    await waitFor(() => expect(isWatched(queryClient)).toBe(true));
    fireEvent.click(checkbox());
    expect(isWatched(queryClient)).toBe(false);
  });

  it("stays in place while a newly ticked box loads the sub-issue runs", () => {
    const { listRuns } = renderSidebar({ subIssues: [child] });
    expect(listRuns).not.toHaveBeenCalled();
    fireEvent.click(checkbox());
    expect(listRuns).toHaveBeenCalledOnce();
    expect(screen.getByRole("status", { name: "Loading runs..." })).toBeInTheDocument();
    expect(shown("execution_log")).toBe(true);
    expect(shown("metadata")).toBe(true);
  });

  it("stays in place while the first sub-issue's runs load", async () => {
    useExecutionLogStore.setState({ includeSubIssues: true });
    const { queryClient, listRuns } = renderSidebar({ subIssues: [] });
    expect(listRuns).not.toHaveBeenCalled();
    act(() => { queryClient.setQueryData(issueKeys.children("ws-1", "issue-1"), [child]); });
    await waitFor(() => expect(listRuns).toHaveBeenCalledOnce());
    expect(shown("execution_log")).toBe(true);
    expect(shown("metadata")).toBe(true);
  });
});
