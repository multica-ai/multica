import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, expect, it, vi } from "vitest";
import { issueListOptions } from "@multica/core/issues/queries";
import { IssueChip } from "./issue-chip";

const apiMock = vi.hoisted(() => ({ listIssues: vi.fn(), getIssue: vi.fn() }));
vi.mock("@multica/core/api", async (original) => ({ ...await original<object>(), api: apiMock }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({ iconOf: () => null, colorOf: () => null }),
}));

const issue = { id: "issue-1", identifier: "TES-1", title: "Mentioned issue", status: "todo" };

beforeEach(() => {
  vi.clearAllMocks();
  apiMock.listIssues.mockResolvedValue({ issues: [issue], total: 1 });
  apiMock.getIssue.mockResolvedValue(issue);
});

function renderChip(qc: QueryClient) {
  render(
    <QueryClientProvider client={qc}>
      <IssueChip issueId="issue-1" />
    </QueryClientProvider>,
  );
}

it("reads only its own issue when nothing has loaded the issue list (MUL-12118)", async () => {
  renderChip(new QueryClient());

  expect(await screen.findByText("Mentioned issue")).toBeInTheDocument();
  expect(apiMock.getIssue).toHaveBeenCalledOnce();
  expect(apiMock.listIssues).not.toHaveBeenCalled();
});

it("reuses a loaded issue list without a request", async () => {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  qc.setQueryData(issueListOptions("ws-1").queryKey, {
    byStatus: { unstarted: { issues: [issue as never], total: 1 } },
  });
  renderChip(qc);

  expect(await screen.findByText("Mentioned issue")).toBeInTheDocument();
  expect(apiMock.getIssue).not.toHaveBeenCalled();
  expect(apiMock.listIssues).not.toHaveBeenCalled();
});
