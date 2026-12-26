import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { InboxItem } from "@multica/core/types";
import en from "../../locales/en/inbox.json";

const modalOpen = vi.hoisted(() => vi.fn());
const getAttachment = vi.hoisted(() => vi.fn());
const getIssue = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => ({ open: modalOpen }) },
}));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: { getAttachment: getAttachment, getIssue: getIssue },
}));

vi.mock("../../i18n", () => ({
  useT: () => ({
    t: (accessor: (dict: unknown) => string) => accessor(en),
  }),
}));

import { ApiError } from "@multica/core/api";
import { setCurrentWorkspace } from "@multica/core/platform";
import { QuickCreateCancelledNotice, QuickCreateFailedNotice, QuickCreateResubmitButton } from "./quick-create-failed-notice";
import { openQuickCreateFullForm, resubmitQuickCreate } from "./quick-create-recovery";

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

  it("opens an isolated unified create dialog with the original text and agent, without sending", () => {
    render(<QuickCreateResubmitButton item={item()} />);
    fireEvent.click(screen.getByRole("button", { name: en.detail.resubmit }));

    expect(modalOpen).toHaveBeenCalledWith("create-issue", {
      isolated_draft: true,
      initial_description: "Login page shows a blank screen\non Safari 18",
      assignee_type: "agent",
      assignee_id: "agent-1",
    });
  });

  it("leaves the agent to the dialog's default when the notice has none", () => {
    render(
      <QuickCreateResubmitButton item={item({ details: { original_prompt: "Fix the build" } })} />,
    );
    fireEvent.click(screen.getByRole("button", { name: en.detail.resubmit }));

    expect(modalOpen).toHaveBeenCalledWith("create-issue", {
      isolated_draft: true,
      initial_description: "Fix the build",
    });
  });
});

// #12639: recovery used to keep only the prompt and agent.
const fullDetails = {
  task_id: "task-1",
  agent_id: "leader-1",
  original_prompt: "Add the export button ![](/api/attachments/att-1/download)",
  source_context_id: "",
  project_id: "project-1",
  parent_issue_id: "parent-1",
  squad_id: "squad-1",
  priority: "high",
  due_date: "2026-12-31",
};

describe("Quick Create failure recovery keeps the original request (#12639)", () => {
  beforeEach(() => {
    modalOpen.mockReset();
    getAttachment.mockReset();
    getIssue.mockReset();
    getIssue.mockResolvedValue({ id: "parent-1", identifier: "DEV-3" });
    setCurrentWorkspace("acme", "workspace-1");
  });

  it("refills project, parent, squad, priority and due date on Submit again", async () => {
    render(<QuickCreateResubmitButton item={item({ details: fullDetails })} />);
    fireEvent.click(screen.getByRole("button", { name: en.detail.resubmit }));

    await waitFor(() => expect(modalOpen).toHaveBeenCalledTimes(1));
    expect(getIssue).toHaveBeenCalledWith("parent-1");
    expect(modalOpen).toHaveBeenCalledWith("create-issue", {
      isolated_draft: true,
      initial_description: fullDetails.original_prompt,
      project_id: "project-1",
      parent_issue_id: "parent-1",
      parent_issue_identifier: "DEV-3",
      assignee_type: "squad",
      assignee_id: "squad-1",
      priority: "high",
      due_date: "2026-12-31",
    });
  });

  it("keeps the agent when the original request was not handed to a squad", async () => {
    const { squad_id: _squad, ...noSquad } = fullDetails;
    render(<QuickCreateResubmitButton item={item({ details: noSquad })} />);
    fireEvent.click(screen.getByRole("button", { name: en.detail.resubmit }));

    await waitFor(() => expect(modalOpen).toHaveBeenCalledTimes(1));
    expect(modalOpen).toHaveBeenCalledWith(
      "create-issue",
      expect.objectContaining({
        assignee_type: "agent",
        assignee_id: "leader-1",
        project_id: "project-1",
      }),
    );
    expect(modalOpen.mock.calls[0]?.[1]).not.toHaveProperty("squad_id");
  });

  it("opens the full form as an isolated draft with the original fields and squad", async () => {
    openQuickCreateFullForm(item({ details: fullDetails }), vi.fn());

    await waitFor(() => expect(modalOpen).toHaveBeenCalledTimes(1));
    expect(modalOpen).toHaveBeenCalledWith("create-issue", {
      isolated_draft: true,
      initial_description: fullDetails.original_prompt,
      project_id: "project-1",
      parent_issue_id: "parent-1",
      parent_issue_identifier: "DEV-3",
      priority: "high",
      due_date: "2026-12-31",
      assignee_type: "squad",
      assignee_id: "squad-1",
    });
  });

  // The server rejects a create under a parent that is gone or not visible,
  // and neither dialog would show that parent, so the user could not submit.
  it.each([404, 403])("drops a parent issue the server answers %i for", async (status) => {
    getIssue.mockRejectedValue(new ApiError("parent issue not found", status, ""));
    openQuickCreateFullForm(item({ details: fullDetails }), vi.fn());

    await waitFor(() => expect(modalOpen).toHaveBeenCalledTimes(1));
    const data = modalOpen.mock.calls[0]?.[1] as Record<string, unknown>;
    expect(data).not.toHaveProperty("parent_issue_id");
    expect(data).not.toHaveProperty("parent_issue_identifier");
    expect(data.project_id).toBe("project-1");
  });

  it("keeps the parent link when the parent lookup fails for another reason", async () => {
    getIssue.mockRejectedValue(new Error("network down"));
    render(<QuickCreateResubmitButton item={item({ details: fullDetails })} />);
    fireEvent.click(screen.getByRole("button", { name: en.detail.resubmit }));

    await waitFor(() => expect(modalOpen).toHaveBeenCalledTimes(1));
    const data = modalOpen.mock.calls[0]?.[1] as Record<string, unknown>;
    expect(data.parent_issue_id).toBe("parent-1");
    expect(data).not.toHaveProperty("parent_issue_identifier");
  });

  it("opens only the latest click when an earlier lookup resolves after it", async () => {
    let resolveFirst: (v: unknown) => void = () => {};
    getIssue.mockReturnValueOnce(new Promise((resolve) => (resolveFirst = resolve)));
    openQuickCreateFullForm(item({ details: fullDetails }), vi.fn());
    openQuickCreateFullForm(item({ details: { ...fullDetails, priority: "low" } }), vi.fn());

    await waitFor(() => expect(modalOpen).toHaveBeenCalledTimes(1));
    resolveFirst({ id: "parent-1", identifier: "DEV-3" });
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(modalOpen).toHaveBeenCalledTimes(1);
    expect(modalOpen.mock.calls[0]?.[1]).toMatchObject({ priority: "low" });
  });

  it("does not open the dialog once the user has switched workspace", async () => {
    let resolveParent: (v: unknown) => void = () => {};
    getIssue.mockReturnValueOnce(new Promise((resolve) => (resolveParent = resolve)));
    openQuickCreateFullForm(item({ details: fullDetails }), vi.fn());

    setCurrentWorkspace("other", "workspace-2");
    resolveParent({ id: "parent-1", identifier: "DEV-3" });
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(modalOpen).not.toHaveBeenCalled();
  });

  it("loads the original attachments into the recovered dialog", async () => {
    render(
      <QuickCreateResubmitButton
        item={item({ details: { ...fullDetails, attachment_ids: ["att-1", "att-gone"] } as unknown as InboxItem["details"] })}
      />,
    );
    getAttachment.mockImplementationOnce(async (id: string) => ({
      id,
      filename: "spec.png",
      url: `/uploads/${id}`,
      download_url: "",
      size_bytes: 12,
      content_type: "image/png",
    }));
    getAttachment.mockImplementationOnce(async () => {
      throw new ApiError("not found", 404, "");
    });
    fireEvent.click(screen.getByRole("button", { name: en.detail.resubmit }));

    await waitFor(() => expect(modalOpen).toHaveBeenCalledTimes(1));
    expect(getAttachment).toHaveBeenCalledWith("att-1");
    const data = modalOpen.mock.calls[0]?.[1] as { initial_attachments?: Array<{ attachment: { id: string } }> };
    expect(data.initial_attachments?.map((u) => u.attachment.id)).toEqual(["att-1"]);
  });

  it.each([
    ["agent", resubmitQuickCreate], ["manual", openQuickCreateFullForm],
  ] as const)("keeps %s recovery closed after a transient attachment failure and lets the user retry", async (_mode, recover) => {
    const onError = vi.fn();
    const notice = item({ details: { ...fullDetails, attachment_ids: ["att-1", "att-2"] } as unknown as InboxItem["details"] });
    getAttachment.mockImplementation(async (id: string) => {
      if (id === "att-2") throw new ApiError("temporary failure", 503, "");
      return { id, filename: "spec.txt", url: `/uploads/${id}`, size_bytes: 12 };
    });
    await act(async () => { recover(notice, onError); });
    expect(modalOpen).not.toHaveBeenCalled();
    expect(onError).toHaveBeenCalledTimes(1);

    getAttachment.mockImplementation(async (id: string) => ({ id, filename: "spec.txt", url: `/uploads/${id}`, size_bytes: 12 }));
    recover(notice, onError);
    await waitFor(() => expect(modalOpen).toHaveBeenCalledTimes(1));
    const data = modalOpen.mock.calls[0]?.[1] as { initial_attachments: Array<{ attachment: { id: string } }> };
    expect(data.initial_attachments.map((upload) => upload.attachment.id)).toEqual(["att-1", "att-2"]);
    expect(onError).toHaveBeenCalledTimes(1);
  });

  it.each([new TypeError("network down"), new ApiError("expired session", 401, ""), new ApiError("rate limited", 429, "")])(
    "does not confuse a temporary lookup failure with a missing attachment", async (error) => {
      const onError = vi.fn();
      getAttachment.mockRejectedValue(error);
      openQuickCreateFullForm(item({ details: { ...fullDetails, attachment_ids: ["att-1"] } as unknown as InboxItem["details"] }), onError);
      await waitFor(() => expect(onError).toHaveBeenCalledTimes(1));
      expect(modalOpen).not.toHaveBeenCalled();
    },
  );

  it.each([403, 404])("still skips an attachment that is permanently unavailable (%i)", async (status) => {
    const onError = vi.fn();
    getAttachment.mockRejectedValue(new ApiError("unavailable", status, ""));
    openQuickCreateFullForm(item({ details: { ...fullDetails, attachment_ids: ["att-gone"] } as unknown as InboxItem["details"] }), onError);
    await waitFor(() => expect(modalOpen).toHaveBeenCalledTimes(1));
    expect(modalOpen.mock.calls[0]?.[1]).not.toHaveProperty("initial_attachments");
    expect(onError).not.toHaveBeenCalled();
  });


  it.each(["workspace switch", "newer recovery"])("ignores a late attachment failure after %s", async (change) => {
    let rejectFirst!: (error: Error) => void;
    const onError = vi.fn();
    getAttachment.mockReturnValueOnce(new Promise((_resolve, reject) => { rejectFirst = reject; }));
    openQuickCreateFullForm(item({ details: { ...fullDetails, attachment_ids: ["att-1"] } as unknown as InboxItem["details"] }), onError);
    if (change === "workspace switch") setCurrentWorkspace("other", "workspace-2");
    else openQuickCreateFullForm(item({ details: {} }), vi.fn());
    await act(async () => { rejectFirst(new Error("late network error")); });
    expect(onError).not.toHaveBeenCalled();
    expect(modalOpen).toHaveBeenCalledTimes(change === "workspace switch" ? 0 : 1);
  });


  it.each(["", "different-upload"])("does not silently omit an unreadable attachment response (%s)", async (id) => {
    const onError = vi.fn();
    getAttachment.mockResolvedValue({ id, filename: "spec.txt", url: "/uploads/spec", size_bytes: 12 });
    await act(async () => {
      openQuickCreateFullForm(item({ details: { ...fullDetails, attachment_ids: ["att-1"] } as unknown as InboxItem["details"] }), onError);
    });
    expect(modalOpen).not.toHaveBeenCalled();
    expect(onError).toHaveBeenCalledTimes(1);
  });

});

describe("QuickCreateCancelledNotice", () => {
  beforeEach(() => {
    modalOpen.mockReset();
    getAttachment.mockReset();
    getIssue.mockReset();
    getIssue.mockResolvedValue({ id: "parent-1", identifier: "DEV-3" });
    setCurrentWorkspace("acme", "workspace-1");
  });

  it("shows cancelled copy without an error section even when body carries fallback copy", () => {
    render(
      <QuickCreateCancelledNotice
        item={item({
          type: "quick_create_cancelled",
          severity: "info",
          title: "Quick create cancelled",
          body: "Issue creation was cancelled. Your original input is saved below.",
          details: {
            task_id: "task-1",
            agent_id: "agent-1",
            original_prompt: "Create the report",
            source_context_id: "",
          },
        })}
      />,
    );
    expect(screen.getByText(en.detail.quick_create_cancelled_body)).toBeTruthy();
    expect(screen.queryByTestId("quick-create-cancelled-reason")).toBeNull();
    expect(screen.queryByTestId("quick-create-cancelled-technical")).toBeNull();
    expect(screen.queryByRole("button", { name: en.detail.technical_details })).toBeNull();
  });

  it("shows short and folded server cancellation reasons from details.error", () => {
    const { rerender } = render(
      <QuickCreateCancelledNotice
        item={item({
          type: "quick_create_cancelled",
          details: { error: "runtime access was revoked" },
        })}
      />,
    );
    expect(screen.getByTestId("quick-create-cancelled-reason").textContent).toBe(
      "runtime access was revoked",
    );

    const multi = "cancelled by runtime\ndetails: locked";
    rerender(
      <QuickCreateCancelledNotice
        item={item({
          type: "quick_create_cancelled",
          details: { error: multi },
        })}
      />,
    );
    expect(screen.queryByTestId("quick-create-cancelled-reason")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: en.detail.technical_details }));
    expect(screen.getByText(/details: locked/)).toBeTruthy();
  });

  it("recovers all original fields on Submit again and Open full form for cancelled items", async () => {
    const cancelled = item({
      type: "quick_create_cancelled",
      severity: "info",
      body: "Issue creation was cancelled. Your original input is saved below.",
      details: fullDetails,
    });
    render(<QuickCreateResubmitButton item={cancelled} />);
    fireEvent.click(screen.getByRole("button", { name: en.detail.resubmit }));
    await waitFor(() => expect(modalOpen).toHaveBeenCalledTimes(1));
    expect(modalOpen).toHaveBeenCalledWith("create-issue", {
      isolated_draft: true,
      initial_description: fullDetails.original_prompt,
      project_id: "project-1",
      parent_issue_id: "parent-1",
      parent_issue_identifier: "DEV-3",
      assignee_type: "squad",
      assignee_id: "squad-1",
      priority: "high",
      due_date: "2026-12-31",
    });

    openQuickCreateFullForm(cancelled, vi.fn());
    await waitFor(() => expect(modalOpen).toHaveBeenCalledTimes(2));
    expect(modalOpen).toHaveBeenLastCalledWith("create-issue", {
      isolated_draft: true,
      initial_description: fullDetails.original_prompt,
      project_id: "project-1",
      parent_issue_id: "parent-1",
      parent_issue_identifier: "DEV-3",
      priority: "high",
      due_date: "2026-12-31",
      assignee_type: "squad",
      assignee_id: "squad-1",
    });
  });
});
