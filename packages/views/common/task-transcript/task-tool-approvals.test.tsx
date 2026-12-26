import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import type { TaskMessagePayload } from "@multica/core/types";
import { afterEach, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { TaskToolApprovals } from "./task-tool-approvals";

vi.mock("@multica/core/api", () => ({ api: { getTaskToolApprovals: vi.fn(), decideTaskToolApproval: vi.fn() } }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
afterEach(() => { cleanup(); vi.resetAllMocks(); });

const request: TaskMessagePayload = {
  type: "tool_use", content: "agents-api:approval-request", seq: 1, task_id: "task", issue_id: "",
  tool: "Bash", input: { command: "pwd" }, call_id: "call",
};
function renderRequests(messages = [request]) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(<QueryClientProvider client={client}><TaskToolApprovals taskId="task" messages={messages} /></QueryClientProvider>);
}

it.each([["Allow once", "allow"], ["Deny once", "deny"]])("submits %s for the original call and refreshes it", async (label, decision) => {
  vi.mocked(api.getTaskToolApprovals).mockResolvedValueOnce({ pending: ["call"], can_decide: true })
    .mockResolvedValue({ pending: [], can_decide: true });
  renderRequests();
  const button = await screen.findByRole("button", { name: label });
  expect(screen.getByText("Bash")).toBeVisible();
  expect(screen.getByText(/"command": "pwd"/)).toBeVisible();
  fireEvent.click(button);
  await waitFor(() => expect(screen.queryByRole("button")).toBeNull());
  expect(api.decideTaskToolApproval).toHaveBeenCalledExactlyOnceWith("task", "call", decision);
});

it("shows a read-only request and removes it when the result arrives", async () => {
  vi.mocked(api.getTaskToolApprovals).mockResolvedValue({ pending: ["call"], can_decide: false });
  const view = renderRequests();
  expect(await screen.findByText("Waiting for approval")).toBeVisible();
  expect(screen.queryByRole("button")).toBeNull();
  view.unmount();
  renderRequests([request, { ...request, type: "tool_result", seq: 2 }]);
  expect(screen.queryByText("Waiting for approval")).toBeNull();
  expect(api.getTaskToolApprovals).toHaveBeenCalledTimes(1);
});
