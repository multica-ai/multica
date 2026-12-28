import { render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { describe, expect, it, vi } from "vitest";
import { issueKeys, issueListOptions } from "@multica/core/issues/queries";
import { IssueDetailPage } from "./issue-detail-page";

const member = vi.hoisted(() => ({ role: "member" as string | null }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "acme" }));
vi.mock("@multica/core/permissions", () => ({ useCurrentMember: () => member }));
vi.mock("@multica/views/issues/components", () => ({ IssueDetailRoute: () => null }));

const id = "d6bdf77f-cdde-482e-b4a4-cfe36373173f";

function openIssue(role: string | null, workspace = "acme", route = id, cached = false) {
  member.role = role;
  const qc = new QueryClient();
  const prefetch = vi.spyOn(qc, "prefetchQuery").mockResolvedValue(undefined);
  qc.setQueryData([...issueListOptions(workspace).queryKey], {
    byStatus: { unstarted: { issues: [{ id }], total: 1 } },
  });
  if (cached) qc.setQueryData(issueKeys.detail(workspace, id), { id });
  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[`/issues/${route}`]}>
        <Routes>
          <Route path="/issues/:id" element={<IssueDetailPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return prefetch.mock.calls.map(([options]) => options.queryKey);
}

describe("desktop issue landing", () => {
  it("starts timeline and task reads together on a cold UUID from the workspace list", () => {
    expect(openIssue("member")).toEqual([issueKeys.timeline(id), issueKeys.tasks(id)]);
  });

  it("leaves unknown roles, guests, other workspaces and cached or unresolved routes alone", () => {
    expect(openIssue(null)).toEqual([]);
    expect(openIssue("guest")).toEqual([]);
    expect(openIssue("member", "other")).toEqual([]);
    expect(openIssue("member", "acme", "MUL-1")).toEqual([]);
    expect(openIssue("member", "acme", id, true)).toEqual([]);
  });
});
