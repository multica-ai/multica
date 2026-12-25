import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { ApiError } from "@multica/core/api";
import type { SystemWakeup } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { SystemWakeupChips } from "./system-wakeup-chip";

const updateSystem = vi.fn();
let rules: SystemWakeup[] = [];
vi.mock("./wakeup-condition-names", () => ({
  useConditionNames: () => ({ status: (key: string) => key, label: () => undefined, property: () => undefined, actor: (_type: string, id: string) => id }),
}));
vi.mock("../../navigation", () => ({
  AppLink: ({ href, children, ...props }: { href: string; children: ReactNode }) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ autopilots: () => "/acme/autopilots" }),
}));
vi.mock("@multica/core/issues", () => ({
  issueSystemWakeupsOptions: () => ({ queryKey: ["system"] }),
  useUpdateIssueSystemWakeup: () => ({ mutateAsync: updateSystem, isPending: false }),
}));
vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({ data: rules }),
}));
vi.mock("../../common/use-viewing-timezone", () => ({
  useViewingTimezone: () => "UTC",
}));
vi.mock("../utils/status-label", () => ({
  useStatusLabel: () => (status: string) =>
    status === "icebox" ? "Icebox" : status === "backlog" ? "Backlog" : status,
}));

const childDone = (patch: Partial<SystemWakeup> = {}): SystemWakeup => ({
  id: "rule", revision: 1, default_instruction: "Advance the next stage.", customized: false, paused_reason: null,
  rule: "child_done", timing: "closed", workspace_default: true, workspace_timing: "closed", enabled: true, instruction: "", staged: false, stage: null, total: 3, remaining: 1,
  waiting: ["MUL-7704"], target: { type: "agent", id: "a", name: "Emacs" }, blocked: "",
  ...patch,
});

beforeEach(() => {
  updateSystem.mockReset().mockResolvedValue(undefined);
  rules = [];
});

async function choose(name: string) {
  const user = userEvent.setup();
  await user.click(await screen.findByRole("combobox", { name: "When to wake" }));
  await user.click(await screen.findByRole("option", { name }));
}

describe("SystemWakeupChips", () => {
  it("renders nothing without a system rule", () => {
    const { container } = renderWithI18n(<SystemWakeupChips workspaceId="ws" issueId="issue" />);
    expect(container).toBeEmptyDOMElement();
  });

  it("names who is woken and keeps the rule's detail in its popover", async () => {
    rules = [childDone({ staged: true, stage: 1 })];
    renderWithI18n(<SystemWakeupChips workspaceId="ws" issueId="issue" />, { locale: "zh-Hans" });
    fireEvent.click(screen.getByRole("button", { name: "结束后唤醒 Emacs" }));
    expect(await screen.findByText("当第 1 阶段的子任务全部结束时")).toBeVisible();
    expect(screen.getByText("系统")).toBeVisible();
    expect(screen.getByText(/2\/3 已结束/)).toHaveTextContent("还差 MUL-7704");
  });

  it("says what was delivered and who still works on a sub-issue when the rule waits for delivery", async () => {
    rules = [childDone({
      timing: "delivered", total: 5, remaining: 2, undelivered: 1, not_started: 1, waiting: ["MUL-1", "MUL-2"],
      waiting_on: [{ identifier: "MUL-1", reason: "running" }, { identifier: "MUL-2", reason: "" }],
    })];
    renderWithI18n(<SystemWakeupChips workspaceId="ws" issueId="issue" />, { locale: "zh-Hans" });
    fireEvent.click(screen.getByRole("button", { name: "交付后唤醒 Emacs" }));
    expect(await screen.findByText("当子任务全部交付时")).toBeVisible();
    expect(screen.getByText("2/5 已交付 · 1 个停下但没交付 · 还差 MUL-1（运行中）, MUL-2 · 1 个未开始")).toBeVisible();
    expect(screen.getByRole("combobox", { name: "什么时候唤醒" })).toHaveTextContent("全部交付后");
    expect(screen.getByText(/工作区默认：全部关闭后。/)).toBeVisible();
  });

  it("switches this issue to waking on delivery", async () => {
    rules = [childDone()];
    renderWithI18n(<SystemWakeupChips workspaceId="ws" issueId="issue" />);
    fireEvent.click(screen.getByRole("button", { name: "Wakes Emacs when all finish" }));
    await choose("After all are delivered");
    await waitFor(() => expect(updateSystem).toHaveBeenCalledWith({ rule: "child_done", enabled: true, timing: "delivered" }));
  });

  it("turns the rule off for this issue from the popover", async () => {
    rules = [childDone()];
    renderWithI18n(<SystemWakeupChips workspaceId="ws" issueId="issue" />);
    fireEvent.click(screen.getByRole("button", { name: "Wakes Emacs when all finish" }));
    await choose("Don't wake");
    await waitFor(() => expect(updateSystem).toHaveBeenCalledWith({ rule: "child_done", enabled: false }));
  });

  it("keeps a quiet chip for a turned-off rule so it can be turned back on", async () => {
    rules = [childDone({ enabled: false, customized: true })];
    renderWithI18n(<SystemWakeupChips workspaceId="ws" issueId="issue" />);
    fireEvent.click(screen.getByRole("button", { name: "Sub-issue wakeup off" }));
    await choose("After all are closed");
    await waitFor(() => expect(updateSystem).toHaveBeenCalledWith({ rule: "child_done", enabled: true, timing: "closed" }));
  });

  it("explains in the popover why a backlog or custom parked issue wakes nobody yet", async () => {
    rules = [childDone({ blocked: "backlog" })];
    const { rerender } = renderWithI18n(<SystemWakeupChips workspaceId="ws" issueId="issue" />);
    fireEvent.click(screen.getByRole("button", { name: "Wakes Emacs when all finish" }));
    expect(await screen.findByText("Issue is in Backlog; no wakeup for now")).toBeVisible();

    rerender(<SystemWakeupChips workspaceId="ws" issueId="issue" issueStatus="icebox" />);
    expect(await screen.findByText("Issue is in Icebox; no wakeup for now")).toBeVisible();
  });

  it("says a member assignee is notified instead of woken", () => {
    rules = [childDone({ target: { type: "member", id: "u", name: "Jiayuan" }, blocked: "member_assignee" })];
    renderWithI18n(<SystemWakeupChips workspaceId="ws" issueId="issue" />);
    expect(screen.getByRole("button", { name: "Notifies Jiayuan when all finish" })).toBeVisible();
  });

  it("shows the default instruction and saves one for this issue", async () => {
    rules = [childDone()];
    renderWithI18n(<SystemWakeupChips workspaceId="ws" issueId="issue" />);
    fireEvent.click(screen.getByRole("button", { name: "Wakes Emacs when all finish" }));
    expect(await screen.findByText("Advance the next stage.")).toBeVisible();
    expect(screen.getByRole("link", { name: "Change the default" })).toHaveAttribute("href", "/acme/autopilots?tab=wakeups");
    fireEvent.click(screen.getByRole("button", { name: "Edit instruction" }));
    const input = screen.getByLabelText("What to do when woken");
    expect(input).toHaveAttribute("placeholder", "Advance the next stage.");
    fireEvent.change(input, { target: { value: "Ask Jiayuan first" } });
    fireEvent.submit(input.closest("form")!);
    await waitFor(() => expect(updateSystem).toHaveBeenCalledWith({ rule: "child_done", enabled: true, instruction: "Ask Jiayuan first" }));
  });

  it("says why someone who may not run the agent cannot change its instruction", async () => {
    updateSystem.mockRejectedValue(new ApiError("wakeup permission denied: the agent cannot be run", 403, "Forbidden", { code: "wakeup_agent_not_invocable" }));
    rules = [childDone()];
    renderWithI18n(<SystemWakeupChips workspaceId="ws" issueId="issue" />);
    fireEvent.click(screen.getByRole("button", { name: "Wakes Emacs when all finish" }));
    fireEvent.click(await screen.findByRole("button", { name: "Edit instruction" }));
    const input = screen.getByLabelText("What to do when woken");
    fireEvent.change(input, { target: { value: "Ask Jiayuan first" } });
    fireEvent.submit(input.closest("form")!);
    expect(await screen.findByRole("alert")).toHaveTextContent("You can't run this agent. Ask its owner for access.");
    expect(input).toHaveValue("Ask Jiayuan first");
  });
});
