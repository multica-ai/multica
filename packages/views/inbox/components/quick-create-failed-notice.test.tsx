import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { InboxItem } from "@multica/core/types";
import en from "../../locales/en/inbox.json";

const modalOpen = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => ({ open: modalOpen }) },
}));

vi.mock("../../i18n", () => ({
  useT: () => ({
    t: (accessor: (dict: unknown) => string) => accessor(en),
  }),
}));

import { QuickCreateFailedNotice, QuickCreateResubmitButton } from "./quick-create-failed-notice";

// A real runtime failure: the daemon joins the stderr tail onto one short
// line, which still belongs under "Technical details", not in the body.
const rawError =
  "codex app-server no progress timeout after 1m0s; codex stderr: 2026-12-10T02:03:22Z ERROR codex_app_server: `[features].multi_agent` is deprecated.";

function item(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "workspace-1",
    recipient_type: "member",
    recipient_id: "member-1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "quick_create_failed",
    severity: "action_required",
    issue_id: null,
    title: "Quick create failed",
    body: rawError,
    issue_status: null,
    read: false,
    archived: false,
    created_at: "2026-12-10T02:04:00Z",
    details: {
      task_id: "task-1",
      agent_id: "agent-1",
      original_prompt: "Login page shows a blank screen\non Safari 18",
      error: rawError,
      source_context_id: "",
    },
    ...overrides,
  };
}

describe("QuickCreateFailedNotice", () => {
  beforeEach(() => modalOpen.mockReset());

  it("says in one sentence that nothing was created and the text is kept", () => {
    render(<QuickCreateFailedNotice item={item()} />);
    expect(screen.getByText(en.detail.quick_create_failed_body)).toBeTruthy();
  });

  it("keeps the raw error folded away until asked for", () => {
    render(<QuickCreateFailedNotice item={item()} />);
    const trigger = screen.getByRole("button", { name: en.detail.technical_details });
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText(/no progress timeout/)).toBeNull();

    fireEvent.click(trigger);
    expect(trigger.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText(/no progress timeout/)).toBeTruthy();
  });

  it("shows a short one-line reason directly, with no technical section", () => {
    render(
      <QuickCreateFailedNotice
        item={item({ details: { error: "an active issue already exists: JKY-30" } })}
      />,
    );
    expect(screen.getByTestId("quick-create-failed-reason").textContent).toBe(
      "an active issue already exists: JKY-30",
    );
    expect(screen.queryByRole("button", { name: en.detail.technical_details })).toBeNull();
  });

  it("falls back to the body when details carry no error", () => {
    render(<QuickCreateFailedNotice item={item({ details: {}, body: "agent is offline" })} />);
    expect(screen.getByTestId("quick-create-failed-reason").textContent).toBe("agent is offline");
  });

  it("folds a multi-line error instead of showing it as the reason", () => {
    const multi = "agent crashed\npanic: boom";
    render(<QuickCreateFailedNotice item={item({ details: { error: multi } })} />);
    expect(screen.queryByTestId("quick-create-failed-reason")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: en.detail.technical_details }));
    expect(screen.getByText(/panic: boom/)).toBeTruthy();
  });

  it("folds a long single-line error instead of showing it as the reason", () => {
    const long = `codex failed: ${"x".repeat(200)}`;
    render(<QuickCreateFailedNotice item={item({ details: { error: long } })} />);
    expect(screen.queryByTestId("quick-create-failed-reason")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: en.detail.technical_details }));
    expect(screen.getByText(long)).toBeTruthy();
  });

  it("shows no technical section when there is nothing to show", () => {
    render(<QuickCreateFailedNotice item={item({ details: {}, body: null })} />);
    expect(screen.queryByRole("button", { name: en.detail.technical_details })).toBeNull();
  });
});

describe("QuickCreateResubmitButton", () => {
  beforeEach(() => modalOpen.mockReset());

  it("opens an isolated agent create dialog with the original text and agent, without sending", () => {
    render(<QuickCreateResubmitButton item={item()} />);
    fireEvent.click(screen.getByRole("button", { name: en.detail.resubmit }));

    expect(modalOpen).toHaveBeenCalledWith("quick-create-issue", {
      isolated_draft: true,
      prompt: "Login page shows a blank screen\non Safari 18",
      agent_id: "agent-1",
    });
  });

  it("leaves the agent to the dialog's default when the notice has none", () => {
    render(
      <QuickCreateResubmitButton item={item({ details: { original_prompt: "Fix the build" } })} />,
    );
    fireEvent.click(screen.getByRole("button", { name: en.detail.resubmit }));

    expect(modalOpen).toHaveBeenCalledWith("quick-create-issue", {
      isolated_draft: true,
      prompt: "Fix the build",
    });
  });
});
