import { beforeEach, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Toaster, toast } from "sonner";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useUpdateIssueSystemWakeup } from "@multica/core/issues";
import { renderWithI18n } from "../../test/i18n";
import { SystemWakeupDefaults } from "./system-wakeup-defaults";

vi.mock("@multica/core/api", () => ({
  api: { listWorkspaceSystemWakeups: vi.fn(), updateWorkspaceSystemWakeup: vi.fn(), updateIssueSystemWakeup: vi.fn() },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
let role = "admin";
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role, isLoading: false }),
}));

const list = vi.mocked(api.listWorkspaceSystemWakeups);
const update = vi.mocked(api.updateWorkspaceSystemWakeup);
const updateIssue = vi.mocked(api.updateIssueSystemWakeup);

/** The list row's per-issue switch, which shares the page with the card. */
function IssueRuleSwitch() {
  const turnOff = useUpdateIssueSystemWakeup("ws", "parent");
  return (
    <button onClick={() => turnOff.mutate({ rule: "child_done", enabled: false })}>Turn off on this issue</button>
  );
}

function mount(onShowCustomized = vi.fn(), extra?: ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  renderWithI18n(
    <QueryClientProvider client={client}>
      <SystemWakeupDefaults onShowCustomized={onShowCustomized} />
      {extra}
    </QueryClientProvider>,
  );
  return onShowCustomized;
}

beforeEach(() => {
  toast.dismiss();
  role = "admin";
  list.mockReset().mockResolvedValue([
    { rule: "child_done", enabled: true, timing: "closed", instruction: "", builtin_instruction: "Advance the next stage.", customized: 2 },
  ]);
  update.mockReset().mockResolvedValue(undefined);
});

const timing = () => screen.findByRole("combobox", { name: "Wake the parent's assignee" });

async function choose(name: string) {
  const user = userEvent.setup();
  await user.click(await timing());
  await user.click(await screen.findByRole("option", { name }));
}

it("changes when the workspace wakes a parent's assignee", async () => {
  mount();
  expect(await timing()).toHaveTextContent("After all are closed");
  await choose("After all are delivered");
  await waitFor(() => expect(update).toHaveBeenCalledWith("child_done", { enabled: true, timing: "delivered" }));
});

it("offers no timing to a server that would reject one", async () => {
  list.mockResolvedValue([{ rule: "child_done", enabled: false, instruction: "", builtin_instruction: "", customized: 0 }]);
  mount();
  const user = userEvent.setup();
  await user.click(await timing());
  expect((await screen.findAllByRole("option")).map((option) => option.getAttribute("aria-label"))).toEqual(["After all are closed", "Don't wake"]);
  await user.click(screen.getByRole("option", { name: "After all are closed" }));
  await waitFor(() => expect(update).toHaveBeenCalledWith("child_done", { enabled: true }));
});

it("turns the sub-issue rule's default off and saves a workspace instruction", async () => {
  mount();
  await choose("Don't wake");
  await waitFor(() => expect(update).toHaveBeenCalledWith("child_done", { enabled: false }));

  fireEvent.click(screen.getByRole("button", { name: "Edit default instruction" }));
  const input = await screen.findByRole("textbox", { name: "Default instruction" });
  expect(screen.getByText("Advance the next stage.")).toBeVisible();
  expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
  fireEvent.change(input, { target: { value: "  Wrap up in the parent.  " } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(update).toHaveBeenCalledWith("child_done", { instruction: "Wrap up in the parent." }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

it("keeps the dialog and the draft open when saving fails", async () => {
  update.mockRejectedValue(new Error("nope"));
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "Edit default instruction" }));
  const input = await screen.findByRole("textbox", { name: "Default instruction" });
  fireEvent.change(input, { target: { value: "Draft" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Could not save the default.");
  expect(screen.getByRole("textbox", { name: "Default instruction" })).toHaveValue("Draft");
});

it("shows a default toggle failure after leaving the wakeup list", async () => {
  let rejectRequest!: (error: Error) => void;
  update.mockReturnValueOnce(new Promise((_, reject) => { rejectRequest = reject; }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  renderWithI18n(<Toaster />);
  const view = renderWithI18n(
    <QueryClientProvider client={client}>
      <SystemWakeupDefaults onShowCustomized={vi.fn()} />
    </QueryClientProvider>,
  );
  await choose("Don't wake");
  await waitFor(() => expect(update).toHaveBeenCalled());
  view.unmount();

  await act(async () => { rejectRequest(new Error("offline")); });

  expect(await screen.findByText("Could not save the default.")).toBeVisible();
});

it("lists the issues that use their own setting", async () => {
  const onShowCustomized = mount();
  fireEvent.click(
    await screen.findByRole("button", { name: /2 open issues have their own setting/ }),
  );
  expect(onShowCustomized).toHaveBeenCalledOnce();
});

it("counts an issue that sets its own rule without leaving the page", async () => {
  let customized = 0;
  list.mockImplementation(async () => [
    { rule: "child_done", enabled: true, instruction: "", builtin_instruction: "Advance the next stage.", customized },
  ]);
  updateIssue.mockReset().mockImplementation(async () => {
    customized = 1;
  });
  mount(vi.fn(), <IssueRuleSwitch />);
  await timing();
  expect(screen.queryByRole("button", { name: /own setting/ })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Turn off on this issue" }));
  expect(await screen.findByRole("button", { name: /1 open issue has its own setting/ })).toBeVisible();
});

it("shows the default read-only to members who cannot change it", async () => {
  role = "member";
  mount();
  expect(await timing()).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "View default instruction" }));
  expect(await screen.findByText("Only owners and admins can change these defaults.")).toBeVisible();
  expect(screen.getByRole("textbox", { name: "Default instruction" })).toBeDisabled();
  expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
});
