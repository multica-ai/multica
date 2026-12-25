import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, expect, it, vi } from "vitest";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { issueTabDraft, openIssueTab, trackIssueTabs } from "@/stores/issue-tabs";
import { getActiveTab, useTabStore } from "@/stores/tab-store";
import { CreateIssueTab } from "./create-issue-tab";

const listMembers = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", () => ({ api: { listMembers } }));
vi.mock("@multica/core/auth", () => ({ useAuthStore: () => "me" }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "acme" }));
vi.mock("@multica/views/modals/create-issue", () => ({ CreateIssuePanel: () => <div>Composer</div> }));

const activeUrl = () => getActiveTab(useTabStore.getState())!.url;

beforeEach(() => {
  listMembers.mockReset();
  useTabStore.getState().reset();
  useTabStore.getState().switchWorkspace("acme");
  return trackIssueTabs();
});

function restoreDraft() {
  openIssueTab();
  const url = activeUrl();
  const store = issueTabDraft(url);
  store.getState().setDraft({ description: "Keep me" });
  const client = new QueryClient({ defaultOptions: { queries: { retry: 1, retryDelay: 0 } } });
  render(
    <QueryClientProvider client={client}>
      <WorkspaceSlugProvider slug="acme">
        <MemoryRouter initialEntries={[url]}>
          <CreateIssueTab />
        </MemoryRouter>
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
  return { url, key: store.persist.getOptions().name! };
}

it("retains the draft through a failed member lookup and retry until access is confirmed", async () => {
  listMembers.mockRejectedValue(new Error("offline"));
  const { url, key } = restoreDraft();
  const retry = await screen.findByRole("button");
  expect(listMembers).toHaveBeenCalledTimes(2);
  expect(activeUrl()).toBe(url);
  expect(localStorage.getItem(key)).toContain("Keep me");
  expect(screen.queryByText("Composer")).toBeNull();

  listMembers.mockResolvedValue([{ user_id: "me", role: "member" }]);
  fireEvent.click(retry);
  expect(await screen.findByText("Composer")).toBeVisible();
  expect(issueTabDraft(activeUrl()).getState().draft.description).toBe("Keep me");
});

it("replaces the draft with all issues for a confirmed guest", async () => {
  listMembers.mockResolvedValue([{ user_id: "me", role: "guest" }]);
  restoreDraft();
  await waitFor(() => expect(activeUrl()).toBe("/acme/issues"));
  expect(screen.queryByText("Composer")).toBeNull();
});
