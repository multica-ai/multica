import { useState } from "react";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";

const state = vi.hoisted(() => ({ role: "member" as string, create: vi.fn() }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/permissions", () => ({ useCurrentMember: () => ({ role: state.role }) }));
vi.mock("@multica/core/quick-actions", () => ({ useCreateQuickAction: () => ({ mutateAsync: state.create }) }));
vi.mock("../../autopilots/components/pickers/agent-picker", () => ({ AgentPicker: () => null }));
import type { QuickAction } from "@multica/core/types";
import { CreateQuickActionDialog, QuickActionDialog } from "./quick-action-dialog";

describe("shared quick action creation", () => {
  beforeEach(() => { state.role = "member"; state.create.mockReset(); state.create.mockResolvedValue({}); });
  function fill() {
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Review" } });
    fireEvent.change(screen.getByLabelText("Prompt"), { target: { value: "Review this issue" } });
  }

  function deferred() {
    let resolve!: () => void;
    let reject!: (error: Error) => void;
    const promise = new Promise<void>((done, fail) => { resolve = done; reject = fail; });
    return { promise, resolve, reject };
  }

  function ReopeningDialog() {
    const [open, setOpen] = useState(true);
    return <>
      <button onClick={() => setOpen(true)}>New quick action</button>
      <QuickActionDialog open={open} action={null} onOpenChange={setOpen} onSubmit={state.create} />
    </>;
  }

  it("keeps a reopened draft when an earlier save finishes", async () => {
    const first = deferred();
    state.create.mockReturnValueOnce(first.promise);
    renderWithI18n(<ReopeningDialog />);
    fill();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    fireEvent.click(await screen.findByRole("button", { name: "New quick action" }));
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Second action" } });
    fireEvent.change(screen.getByLabelText("Prompt"), { target: { value: "Keep this draft" } });

    await act(async () => { first.resolve(); await first.promise; });
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.getByLabelText("Name")).toHaveValue("Second action");
    expect(screen.getByLabelText("Prompt")).toHaveValue("Keep this draft");
  });

  it("lets the new draft save independently of an earlier request", async () => {
    const first = deferred();
    const second = deferred();
    state.create.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
    renderWithI18n(<ReopeningDialog />);
    fill();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    fireEvent.click(await screen.findByRole("button", { name: "New quick action" }));
    fill();
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(state.create).toHaveBeenCalledTimes(2);

    await act(async () => { first.resolve(); await first.promise; });
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    await act(async () => { second.resolve(); await second.promise; });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  const savedAction: QuickAction = {
    id: "qa-1", workspace_id: "ws-1", name: "Review", description: "",
    assignee_type: "", assignee_id: "", prompt: "Prompt A", visibility: "private",
    status: "active", created_by_id: "user-1", created_at: "", updated_at: "",
    last_used_at: null, use_count: 0, target_name: "", target_public: false, target_missing: false,
  };
  const otherAction: QuickAction = { ...savedAction, id: "qa-2", name: "Other", prompt: "Other prompt" };

  function ReopeningEditor({ submit }: { submit: (form: unknown) => Promise<void> }) {
    const [editing, setEditing] = useState<QuickAction | null>(savedAction);
    return <>
      <button onClick={() => setEditing(savedAction)}>Edit first</button>
      <button onClick={() => setEditing(otherAction)}>Edit second</button>
      <QuickActionDialog open={editing !== null} action={editing} onOpenChange={(open) => { if (!open) setEditing(null); }} onSubmit={submit} />
    </>;
  }

  it("keeps a reopened edit of the same action locked until its earlier save finishes", async () => {
    // The list still holds the pre-save snapshot, so a second save from the
    // reopened editor would write Prompt A back over the earlier save.
    const first = deferred();
    const submit = vi.fn().mockReturnValueOnce(first.promise);
    renderWithI18n(<ReopeningEditor submit={submit} />);
    fireEvent.change(screen.getByLabelText("Prompt"), { target: { value: "Prompt B" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    fireEvent.click(await screen.findByRole("button", { name: "Edit first" }));
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Renamed" } });
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(submit).toHaveBeenCalledTimes(1);

    await act(async () => { first.resolve(); await first.promise; });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("lets another action save while an earlier edit is still pending", async () => {
    const first = deferred();
    const submit = vi.fn().mockReturnValueOnce(first.promise).mockResolvedValueOnce(undefined);
    renderWithI18n(<ReopeningEditor submit={submit} />);
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    fireEvent.click(await screen.findByRole("button", { name: "Edit second" }));
    expect(screen.getByLabelText("Name")).toHaveValue("Other");
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Other renamed" } });

    await act(async () => { first.resolve(); await first.promise; });
    expect(screen.getByLabelText("Name")).toHaveValue("Other renamed");
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(submit).toHaveBeenLastCalledWith(expect.objectContaining({ name: "Other renamed" }));
  });

  describe("when saves of two actions are both pending and the first is reopened", () => {
    async function reopenFirstWithBothPending() {
      const first = deferred();
      const second = deferred();
      const submit = vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
      renderWithI18n(<ReopeningEditor submit={submit} />);
      fireEvent.click(screen.getByRole("button", { name: "Save" }));
      fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
      fireEvent.click(await screen.findByRole("button", { name: "Edit second" }));
      fireEvent.click(screen.getByRole("button", { name: "Save" }));
      fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
      fireEvent.click(await screen.findByRole("button", { name: "Edit first" }));
      expect(submit).toHaveBeenCalledTimes(2);
      expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();

      // The other action's save must neither close nor unlock this editor.
      await act(async () => { second.resolve(); await second.promise; });
      expect(screen.getByLabelText("Name")).toHaveValue("Review");
      expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
      return first;
    }

    it("closes once the first save succeeds", async () => {
      const first = await reopenFirstWithBothPending();
      await act(async () => { first.resolve(); await first.promise; });
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    });

    it("unlocks once the first save fails", async () => {
      const first = await reopenFirstWithBothPending();
      await act(async () => { first.reject(new Error("Save failed")); await first.promise.catch(() => {}); });
      expect(screen.getByRole("dialog")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
    });
  });

  it("unlocks the same action once its earlier save has settled", async () => {
    const first = deferred();
    const submit = vi.fn().mockReturnValueOnce(first.promise);
    renderWithI18n(<ReopeningEditor submit={submit} />);
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await act(async () => { first.resolve(); await first.promise; });
    fireEvent.click(await screen.findByRole("button", { name: "Edit first" }));
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("does not close another host dialog after its own unmount", async () => {
    const pending = deferred();
    state.create.mockReturnValueOnce(pending.promise);
    const close = vi.fn();
    const view = renderWithI18n(<CreateQuickActionDialog onClose={close} />);
    fill();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    view.unmount();

    await act(async () => { pending.resolve(); await pending.promise; });
    expect(close).not.toHaveBeenCalled();
  });
  it("lets a member create a private action and closes after success", async () => {
    const close = vi.fn();
    renderWithI18n(<CreateQuickActionDialog onClose={close} />);
    expect(screen.queryByRole("button", { name: /Team/ })).not.toBeInTheDocument();
    fill();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(close).toHaveBeenCalledOnce());
    expect(state.create).toHaveBeenCalledWith(expect.objectContaining({ visibility: "private", name: "Review", prompt: "Review this issue" }));
  });
  it("allows an admin to choose a team action", async () => {
    state.role = "admin";
    renderWithI18n(<CreateQuickActionDialog onClose={vi.fn()} />);
    fill();
    fireEvent.click(screen.getByRole("button", { name: /Team/ }));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(state.create).toHaveBeenCalledWith(expect.objectContaining({ visibility: "public" })));
  });
  it("preserves the draft after a failed creation", async () => {
    state.create.mockRejectedValue(new Error("Save failed"));
    const close = vi.fn();
    renderWithI18n(<CreateQuickActionDialog onClose={close} />);
    fill();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Save" })).toBeEnabled());
    expect(close).not.toHaveBeenCalled();
    expect(screen.getByLabelText("Prompt")).toHaveValue("Review this issue");
  });
  it("blocks empty and template prompts before submission", () => {
    renderWithI18n(<CreateQuickActionDialog onClose={vi.fn()} />);
    const save = screen.getByRole("button", { name: "Save" });
    expect(save).toBeDisabled();
    fill();
    expect(save).toBeEnabled();
    fireEvent.change(screen.getByLabelText("Prompt"), { target: { value: "Review {{issue.title}}" } });
    expect(save).toBeDisabled();
    fireEvent.click(save);
    expect(state.create).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText("Prompt"), { target: { value: "   " } });
    expect(save).toBeDisabled();
  });

  it("preserves saved visibility when editing and resets a reopened new draft", async () => {
    const existing: QuickAction = {
      id: "qa-1", workspace_id: "ws-1", name: "Existing action", description: "",
      assignee_type: "", assignee_id: "", prompt: "Existing prompt", visibility: "public",
      status: "active", created_by_id: "user-1", created_at: "", updated_at: "",
      last_used_at: null, use_count: 0, target_name: "", target_public: false, target_missing: false,
    };
    const submit = vi.fn().mockResolvedValue(undefined);
    const change = vi.fn();
    const view = renderWithI18n(<QuickActionDialog open action={existing} onOpenChange={change} onSubmit={submit} />);
    expect(screen.getByRole("button", { name: /Team/ })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByLabelText("Name")).toHaveValue("Existing action");
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({ visibility: "public" })));
    await waitFor(() => expect(change).toHaveBeenCalledWith(false));
    view.rerender(<QuickActionDialog open={false} action={null} onOpenChange={change} onSubmit={submit} />);
    view.rerender(<QuickActionDialog open action={null} onOpenChange={change} onSubmit={submit} />);
    expect(screen.getByLabelText("Name")).toHaveValue("");
    expect(screen.getByRole("button", { name: /Just me/ })).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(submit).toHaveBeenCalledTimes(1);
  });

});
