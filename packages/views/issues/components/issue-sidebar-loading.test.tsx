import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "@multica/core/api";
import { issueKeys } from "@multica/core/issues/queries";
import { useExecutionLogStore, type IssueSidebarSection } from "@multica/core/issues/stores";
import type { AgentTask } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { ExecutionLogSection } from "./execution-log-section";
import { IssueSidebarSectionsInOrder } from "./issue-sidebar-loading";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));

const shown = (id: IssueSidebarSection) =>
  !document.querySelector(`[data-issue-sidebar-section="${id}"]`)!.classList.contains("invisible");

// The issue's own runs are cached; its sub-issues' runs answer on demand.
function renderSidebar() {
  const client = new ApiClient("https://api.example.test");
  setApiInstance(client);
  let answer!: (tasks: AgentTask[]) => void;
  const list = vi.spyOn(client, "listTasksByIssue").mockImplementation(() => new Promise((resolve) => { answer = resolve; }));
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(issueKeys.tasks("issue-1"), []);
  renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <IssueSidebarSectionsInOrder
        issueId="issue-1"
        available={["execution_log", "metadata"]}
        loading={{}}
        sections={{
          execution_log: <ExecutionLogSection issueId="issue-1" hasChildren />,
          metadata: <section>metadata</section>,
        } as Record<IssueSidebarSection, React.ReactNode>}
      />
    </QueryClientProvider>,
  );
  return { list, answer: () => act(async () => answer([])) };
}

describe("execution log in the issue sidebar", () => {
  beforeEach(() => useExecutionLogStore.setState({ includeSubIssues: false }));
  afterEach(() => vi.restoreAllMocks());

  it("waits for the sub-issue runs when the saved choice includes them", async () => {
    useExecutionLogStore.setState({ includeSubIssues: true });
    const { list, answer } = renderSidebar();
    expect(list).toHaveBeenCalledExactlyOnceWith("issue-1", true, { view: "timeline" });
    expect(shown("execution_log")).toBe(false);
    expect(shown("metadata")).toBe(false);
    await answer();
    await waitFor(() => expect(shown("execution_log")).toBe(true));
    expect(shown("metadata")).toBe(true);
  });

  it("stays in place while a newly ticked box loads the sub-issue runs", () => {
    const { list } = renderSidebar();
    expect(list).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("checkbox", { name: "Include sub-issues" }));
    expect(list).toHaveBeenCalledOnce();
    expect(screen.getByRole("status", { name: "Loading runs..." })).toBeInTheDocument();
    expect(shown("execution_log")).toBe(true);
    expect(shown("metadata")).toBe(true);
  });
});
