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

// The shape the server writes today: the ESC byte is already gone, leaving
// bare SGR fragments around Codex's stderr lines.
const rawError =
  "codex app-server no progress timeout after 1m0s; codex stderr: [2m2026-12-10T02:03:22Z[0m [31mERROR[0m [2mcodex_app_server[0m[2m:[0m `[features].multi_agent` is deprecated.";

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

  it("strips terminal colour codes from the error, with or without the ESC byte", () => {
    const withEsc = "\u001b[31mERROR\u001b[0m boom";
    render(
      <QuickCreateFailedNotice
        item={item({ details: { error: `${rawError}\n${withEsc}` } })}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: en.detail.technical_details }));
    const pre = screen.getByText(/no progress timeout/);
    expect(pre.textContent).not.toMatch(/\[[0-9;]*m/);
    expect(pre.textContent).not.toContain("\u001b");
    expect(pre.textContent).toContain("2026-12-10T02:03:22Z ERROR codex_app_server: `[features].multi_agent`");
    expect(pre.textContent).toContain("ERROR boom");
  });

  it("falls back to the body when details carry no error", () => {
    render(<QuickCreateFailedNotice item={item({ details: {}, body: "agent is offline" })} />);
    fireEvent.click(screen.getByRole("button", { name: en.detail.technical_details }));
    expect(screen.getByText("agent is offline")).toBeTruthy();
  });

  it("shows no technical section when there is nothing to show", () => {
    render(<QuickCreateFailedNotice item={item({ details: {}, body: null })} />);
    expect(screen.queryByRole("button", { name: en.detail.technical_details })).toBeNull();
  });
});

describe("QuickCreateResubmitButton", () => {
  beforeEach(() => modalOpen.mockReset());

  it("opens the agent create dialog with the original text and agent, without sending", () => {
    render(<QuickCreateResubmitButton item={item()} />);
    fireEvent.click(screen.getByRole("button", { name: en.detail.resubmit }));

    expect(modalOpen).toHaveBeenCalledWith("quick-create-issue", {
      prompt: "Login page shows a blank screen\non Safari 18",
      agent_id: "agent-1",
    });
  });

  it("leaves the agent to the dialog's default when the notice has none", () => {
    render(
      <QuickCreateResubmitButton item={item({ details: { original_prompt: "Fix the build" } })} />,
    );
    fireEvent.click(screen.getByRole("button", { name: en.detail.resubmit }));

    expect(modalOpen).toHaveBeenCalledWith("quick-create-issue", { prompt: "Fix the build" });
  });
});
