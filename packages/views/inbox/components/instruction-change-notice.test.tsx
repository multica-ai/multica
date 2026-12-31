import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { InboxItem, InstructionChange } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { InstructionChangeNotice, visibleLine } from "./instruction-change-notice";

const api = vi.hoisted(() => ({
  getInstructionChange: vi.fn(),
  confirmInstructionChange: vi.fn(),
  rejectInstructionChange: vi.fn(),
}));
const CancelledError = vi.hoisted(() => class SecondFactorCancelledError extends Error {});

vi.mock("@multica/core/api", () => ({ api, SecondFactorCancelledError: CancelledError }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (_type: string, id: string) => ({ "agent-1": "Atlas", "agent-2": "Nova" })[id] ?? "Unknown Agent",
  }),
}));

const item: InboxItem = {
  id: "inbox-1",
  workspace_id: "ws-1",
  recipient_type: "member",
  recipient_id: "member-1",
  actor_type: "agent",
  actor_id: "agent-2",
  type: "instruction_change_requested",
  severity: "action_required",
  issue_id: null,
  title: "Confirm new instructions for Atlas",
  body: "Fallback body",
  issue_status: null,
  read: false,
  archived: false,
  created_at: "2026-12-30T00:00:00Z",
  details: { change_id: "change-1", agent_id: "agent-1" },
};

const change: InstructionChange = {
  id: "change-1",
  agent_id: "agent-1",
  agent_name: "Atlas",
  submitted_by_agent_id: "agent-2",
  before: "Be brief.\nReply in English.",
  after: "Be brief.\nReply in Spanish.",
  outdated: false,
};

function renderNotice() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <InstructionChangeNotice item={item} />
    </QueryClientProvider>,
  );
}

const confirm = () => screen.queryByRole("button", { name: "Confirm" });
const reject = () => screen.queryByRole("button", { name: "Reject" });

beforeEach(() => {
  for (const fn of Object.values(api)) fn.mockReset();
  api.getInstructionChange.mockResolvedValue(change);
  api.confirmInstructionChange.mockResolvedValue(undefined);
  api.rejectInstructionChange.mockResolvedValue(undefined);
});

describe("InstructionChangeNotice", () => {
  it("shows whose instructions change, and how, before anything is decided", async () => {
    const { container } = renderNotice();
    expect(await screen.findByText("Nova wants to change Atlas's instructions.")).toBeVisible();
    expect(container.querySelector("del")).toHaveTextContent("Reply in English.");
    expect(container.querySelector("ins")).toHaveTextContent("Reply in Spanish.");
    expect(screen.getByText("Be brief.")).toBeVisible();
    expect(api.confirmInstructionChange).not.toHaveBeenCalled();
  });

  it("confirms the stored change by its id", async () => {
    renderNotice();
    await screen.findByText(/wants to change/);
    await userEvent.click(confirm()!);
    expect(await screen.findByRole("status")).toHaveTextContent("Atlas uses the new instructions from its next run.");
    expect(api.confirmInstructionChange).toHaveBeenCalledExactlyOnceWith("change-1");
    expect(confirm()).toBeNull();
  });

  it("rejects it", async () => {
    renderNotice();
    await screen.findByText(/wants to change/);
    await userEvent.click(reject()!);
    expect(await screen.findByRole("status")).toHaveTextContent("Atlas keeps its current instructions.");
    expect(api.rejectInstructionChange).toHaveBeenCalledExactlyOnceWith("change-1");
    expect(api.confirmInstructionChange).not.toHaveBeenCalled();
  });

  it("only offers to reject a change the instructions have moved on from", async () => {
    api.confirmInstructionChange.mockRejectedValue(new Error("409"));
    renderNotice();
    await screen.findByText(/wants to change/);
    api.getInstructionChange.mockResolvedValue({ ...change, outdated: true });
    await userEvent.click(confirm()!);
    expect(await screen.findByText(/can't be confirmed anymore/)).toBeVisible();
    expect(confirm()).toBeNull();
    expect(reject()).toBeEnabled();
  });

  it("offers nothing once the change no longer waits", async () => {
    api.getInstructionChange.mockResolvedValue(null);
    renderNotice();
    expect(await screen.findByText(/no longer waits for you/)).toBeVisible();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("can be loaded again after a failure", async () => {
    api.getInstructionChange.mockRejectedValueOnce(new Error("offline"));
    renderNotice();
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't load the change.");
    expect(confirm()).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText(/wants to change/)).toBeVisible();
  });

  it("says when the answer was not saved, but not when the person cancelled the second step", async () => {
    renderNotice();
    await screen.findByText(/wants to change/);
    api.confirmInstructionChange.mockRejectedValueOnce(new CancelledError("cancelled"));
    await userEvent.click(confirm()!);
    await waitFor(() => expect(confirm()).toBeEnabled());
    expect(screen.queryByRole("alert")).toBeNull();

    api.confirmInstructionChange.mockRejectedValueOnce(new Error("500"));
    await userEvent.click(confirm()!);
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't save your answer.");
  });
});

describe("visibleLine", () => {
  it("writes out characters that would not show, and leaves ordinary text alone", () => {
    expect(visibleLine("a\u200bb\u202ec\u{e0041}d\ufeff")).toBe("a[U+200B]b[U+202E]c[U+E0041]d[U+FEFF]");
    for (const text of ["\tReply in 日本語 👩‍💻, ok?\r", "Ne pas répondre…", "می‌خواهم"]) expect(visibleLine(text)).toBe(text);
  });
});
