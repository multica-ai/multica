import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { onlineManager, QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { issueKeys } from "@multica/core/issues/queries";
import { useUnsavedIssueTextStore } from "@multica/core/issues/stores/unsaved-issue-text-store";
import type { Issue, UpdateIssueRequest } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { signInForTest, signOutForTest } from "../../test/session";
import { IssueTitle } from "./issue-title";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));

const ISSUE = { id: "issue-1", workspace_id: "ws-1", title: "Saved title", description: "", revision: 1, labels: [] } as unknown as Issue;
const updateIssue = vi.fn<(id: string, data: UpdateIssueRequest) => Promise<Issue>>();
let server: Issue;

function Page() {
  const { data } = useQuery<Issue>({ queryKey: issueKeys.detail("ws-1", "issue-1"), queryFn: async () => server, staleTime: Infinity });
  return data ? <IssueTitle issue={data} /> : null;
}

async function editTitle(text: string) {
  if (!document.querySelector(".title-editor")) fireEvent.click(screen.getByRole("button", { name: "Saved title" }));
  const field = await waitFor(() => {
    const el = document.querySelector<HTMLElement & { editor: { commands: { setContent: (text: string) => void } } }>(".title-editor");
    expect(el).not.toBeNull();
    return el!;
  });
  act(() => field.focus());
  act(() => { field.editor.commands.setContent(text); });
  await act(async () => field.blur());
}
const title = () => document.querySelector('[data-mc="issue-title"]')!;

beforeEach(() => {
  signInForTest({ workspaceId: "ws-1" });
  server = ISSUE;
  updateIssue.mockReset();
  useUnsavedIssueTextStore.getState().clearDraft();
  setApiInstance({ updateIssue, getIssue: vi.fn(async () => server) } as unknown as ApiClient);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  client.setQueryData(issueKeys.detail("ws-1", "issue-1"), ISSUE);
  renderWithI18n(<QueryClientProvider client={client}><Page /></QueryClientProvider>);
});
afterEach(() => {
  onlineManager.setOnline(true);
  signOutForTest();
});

describe("IssueTitle", () => {
  it("keeps a title that failed to save, says so in plain words, and saves it on retry", async () => {
    updateIssue.mockRejectedValueOnce(new Error("raw server text"));
    await editTitle("New title");
    expect(await screen.findByRole("alert")).toHaveTextContent("Title not saved");
    expect(title()).toHaveTextContent("New title");
    expect(document.body).not.toHaveTextContent("raw server text");

    updateIssue.mockResolvedValue({ ...ISSUE, title: "New title", revision: 2 });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
    expect(updateIssue).toHaveBeenLastCalledWith("issue-1", expect.objectContaining({ title: "New title", title_base: "Saved title" }));
    expect(title()).toHaveTextContent("New title");
  });

  it("goes back to the saved title when the failed one is dropped", async () => {
    updateIssue.mockRejectedValueOnce(new Error("boom"));
    await editTitle("New title");
    fireEvent.click(await screen.findByRole("button", { name: "Restore original title" }));
    await waitFor(() => expect(title()).toHaveTextContent("Saved title"));
    expect(updateIssue).toHaveBeenCalledOnce();
  });

  it("says when a title waits for the connection", async () => {
    onlineManager.setOnline(false);
    updateIssue.mockResolvedValue({ ...ISSUE, title: "New title", revision: 2 });
    await editTitle("New title");
    expect(await screen.findByRole("status")).toHaveTextContent("You're offline");
    expect(updateIssue).not.toHaveBeenCalled();
    act(() => onlineManager.setOnline(true));
    await waitFor(() => expect(updateIssue).toHaveBeenCalledOnce());
    await waitFor(() => expect(screen.queryByRole("status")).not.toBeInTheDocument());
  });

  it("compares the two versions when someone else changed the title meanwhile", async () => {
    server = { ...ISSUE, title: "Their title", revision: 2 };
    updateIssue.mockRejectedValueOnce(new ApiError("stale", 409, "Conflict", { code: "revision_conflict" }));
    await editTitle("My title");
    expect(await screen.findByText("Their title")).toBeVisible();
    updateIssue.mockResolvedValue({ ...ISSUE, title: "My title", revision: 3 });
    fireEvent.click(screen.getByRole("button", { name: "Keep my version" }));
    await waitFor(() =>
      expect(updateIssue).toHaveBeenLastCalledWith("issue-1", expect.objectContaining({ title: "My title", title_base: "Their title" })),
    );
  });

  it("saves nothing for an emptied title", async () => {
    await editTitle("");
    expect(title()).toHaveTextContent("Saved title");
    expect(updateIssue).not.toHaveBeenCalled();
  });
});
