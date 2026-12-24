// @vitest-environment jsdom

import { describe, expect, it, vi } from "vitest";
import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { AgentDetail } from "@multica/core/types";
import { renderWithI18n } from "../../../test/i18n";
import { AgentInstructionsSection } from "../agent-instructions-section";
import { InstructionsTab } from "./instructions-tab";

const baseAgent: AgentDetail = {
  id: "agent-1",
  workspace_id: "ws-1",
  runtime_id: "runtime-1",
  name: "Reviewer",
  description: "",
  instructions: "Review carefully.",
  conversation_starters: [{ label: "Review a PR", prompt: "Review it." }],
  avatar_url: null,
  runtime_mode: "local",
  runtime_config: {},
  custom_args: [],
  visibility: "workspace",
  permission_mode: "public_to",
  invocation_targets: [{ target_type: "workspace", target_id: null }],
  status: "idle",
  max_concurrent_tasks: 1,
  model: "",
  owner_id: "user-1",
  skills: [],
  created_at: "2026-08-24T00:00:00Z",
  updated_at: "2026-08-24T00:00:00Z",
  archived_at: null,
  archived_by: null,
};

function tab(agent: AgentDetail, onSave = vi.fn().mockResolvedValue(undefined)) {
  return <InstructionsTab agent={agent} onSave={onSave} />;
}

async function typeInstructions(text: string) {
  const user = userEvent.setup();
  const field = screen.getByLabelText("Instructions");
  await user.clear(field);
  await user.type(field, text);
  return user;
}

describe("InstructionsTab", () => {
  it.each(["New text", baseAgent.instructions])("keeps a late edit to %s open after saving", async (late) => {
    let finish!: () => void;
    const pending = new Promise<void>((resolve) => { finish = resolve; });
    const editor = (agent: AgentDetail) => (
      <AgentInstructionsSection agent={agent} canEdit onUpdate={() => pending} />
    );
    const view = renderWithI18n(editor(baseAgent));
    await userEvent.click(screen.getByRole("button", { name: "Edit" }));
    const user = await typeInstructions("Submitted");
    await user.click(screen.getByRole("button", { name: "Save" }));
    view.rerender(editor({ ...baseAgent, instructions: "Submitted" }));
    await typeInstructions(late ?? "");
    await act(async () => finish());
    expect(screen.getByLabelText("Instructions")).toHaveValue(late);
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("keeps restored text when a stale refetch lands before the save confirms", async () => {
    let finish!: () => void;
    const pending = new Promise<void>((resolve) => { finish = resolve; });
    const editor = (agent: AgentDetail) => (
      <AgentInstructionsSection agent={agent} canEdit onUpdate={() => pending} />
    );
    const original = baseAgent.instructions ?? "";
    const view = renderWithI18n(editor(baseAgent));
    await userEvent.click(screen.getByRole("button", { name: "Edit" }));
    const user = await typeInstructions("Submitted");
    await user.click(screen.getByRole("button", { name: "Save" }));
    view.rerender(editor({ ...baseAgent, instructions: "Submitted" }));
    await typeInstructions(original);
    // A list refetch that started before the write returns the old copy.
    view.rerender(editor(baseAgent));
    await act(async () => finish());
    view.rerender(editor(baseAgent));
    // The confirmed copy arrives after the editor finished saving.
    view.rerender(editor({ ...baseAgent, instructions: "Submitted" }));

    expect(screen.getByLabelText("Instructions")).toHaveValue(original);
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("keeps submitted edits when the rollback arrives after the failure", async () => {
    let rejectSave!: (reason?: unknown) => void;
    const onSave = vi.fn(
      () =>
        new Promise<void>((_, reject) => {
          rejectSave = reject;
        }),
    );
    const { rerender } = renderWithI18n(tab(baseAgent, onSave));
    const user = await typeInstructions("Inspect the patch.");
    await user.click(screen.getByRole("button", { name: "Save" }));

    rerender(tab({ ...baseAgent, instructions: "Inspect the patch." }, onSave));
    await act(async () => rejectSave(new Error("Update failed")));
    rerender(tab(baseAgent, onSave));

    expect(screen.getByLabelText("Instructions")).toHaveValue(
      "Inspect the patch.",
    );
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("keeps the new agent's matching draft dirty when the previous save resolves", async () => {
    let finish!: () => void;
    const pending = new Promise<void>((resolve) => { finish = resolve; });
    const onSaved = vi.fn();
    const editor = (agent: AgentDetail) => (
      <InstructionsTab agent={agent} onSave={() => pending} onSaved={onSaved} />
    );
    const { rerender } = renderWithI18n(editor(baseAgent));
    const user = await typeInstructions("Shared draft");
    await user.click(screen.getByRole("button", { name: "Save" }));

    const other = { ...baseAgent, id: "agent-2", instructions: "Original B" };
    rerender(editor(other));
    // Matching text alone must never let A's save confirm B's edit.
    await typeInstructions("Shared draft");
    await act(async () => finish());

    expect(onSaved).not.toHaveBeenCalled();
    rerender(editor({ ...other, instructions: "Updated B" }));
    expect(screen.getByLabelText("Instructions")).toHaveValue("Shared draft");
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
    await user.click(screen.getByRole("button", { name: "Discard" }));
    expect(screen.getByLabelText("Instructions")).toHaveValue("Updated B");
  });

  it("syncs another agent's server copy while an earlier save is in flight", async () => {
    let finish!: () => void;
    const onSave = vi.fn(
      () => new Promise<void>((resolve) => { finish = resolve; }),
    );
    const other: AgentDetail = { ...baseAgent, id: "agent-2", instructions: "Old B" };
    const { rerender } = renderWithI18n(tab(baseAgent, onSave));
    const user = await typeInstructions("Submitted");
    await user.click(screen.getByRole("button", { name: "Save" }));
    rerender(tab({ ...baseAgent, instructions: "Submitted" }, onSave));

    rerender(tab(other, onSave));
    rerender(tab({ ...other, instructions: "New B" }, onSave));
    await act(async () => finish());

    expect(screen.getByLabelText("Instructions")).toHaveValue("New B");
    expect(screen.queryByText("Unsaved changes")).toBeNull();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
  });

  it("saves only the instructions; starters live in General settings", async () => {
    const onSave = vi.fn().mockResolvedValue(undefined);
    renderWithI18n(tab(baseAgent, onSave));

    expect(screen.queryByText("Conversation starters")).toBeNull();
    const user = await typeInstructions("Updated instructions.");
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(onSave).toHaveBeenCalledWith({
      instructions: "Updated instructions.",
    });
  });

  it("discards unsaved edits back to the saved instructions", async () => {
    renderWithI18n(tab(baseAgent));

    const user = await typeInstructions("Scratch that.");
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Discard" }));

    expect(screen.getByLabelText("Instructions")).toHaveValue(
      "Review carefully.",
    );
    expect(screen.queryByText("Unsaved changes")).toBeNull();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
  });

  it("counts characters and previews an empty prompt without an editor", async () => {
    renderWithI18n(tab({ ...baseAgent, instructions: "" }));

    expect(screen.getByText("0 characters")).toBeInTheDocument();
    await userEvent.setup().click(screen.getByRole("tab", { name: "Preview" }));

    expect(screen.queryByLabelText("Instructions")).toBeNull();
    expect(screen.getByText("Nothing to preview yet.")).toBeInTheDocument();
  });

  it("preserves an unsaved edit when the server copy changes", async () => {
    const { rerender } = renderWithI18n(tab(baseAgent));
    await typeInstructions("Local draft.");

    rerender(tab({ ...baseAgent, instructions: "Server-side change." }));

    expect(screen.getByLabelText("Instructions")).toHaveValue("Local draft.");
  });

  it("adopts a server change while the editor is clean", () => {
    const { rerender } = renderWithI18n(tab(baseAgent));

    rerender(tab({ ...baseAgent, instructions: "Server-side change." }));

    expect(screen.getByLabelText("Instructions")).toHaveValue(
      "Server-side change.",
    );
  });

  it("keeps submitted edits when an optimistic update rolls back", async () => {
    let rejectSave!: (reason?: unknown) => void;
    const onSave = vi.fn(
      () =>
        new Promise<void>((_, reject) => {
          rejectSave = reject;
        }),
    );
    const { rerender } = renderWithI18n(tab(baseAgent, onSave));
    const user = await typeInstructions("Inspect the patch.");
    await user.click(screen.getByRole("button", { name: "Save" }));

    rerender(tab({ ...baseAgent, instructions: "Inspect the patch." }, onSave));
    rerender(tab(baseAgent, onSave));
    await act(async () => rejectSave(new Error("Update failed")));

    expect(screen.getByLabelText("Instructions")).toHaveValue(
      "Inspect the patch.",
    );
  });
});

// The agent list carries no instructions, so the section is handed the agent
// as read on its own and has nothing until that read answers.
describe("AgentInstructionsSection before the agent has loaded", () => {
  const section = (
    props: Partial<Parameters<typeof AgentInstructionsSection>[0]> = {},
  ) => (
    <AgentInstructionsSection
      agent={null}
      canEdit
      onUpdate={vi.fn()}
      {...props}
    />
  );

  it("offers no editor and no empty prompt while loading", () => {
    renderWithI18n(section());

    expect(screen.getByTestId("agent-instructions-loading")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.queryByText("No instructions yet.")).not.toBeInTheDocument();
  });

  it("says the load failed and retries it", async () => {
    const onRetry = vi.fn();
    renderWithI18n(section({ loadFailed: true, onRetry }));

    expect(screen.getByRole("alert")).toHaveTextContent(
      "Something went wrong fetching this agent.",
    );
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.queryByText("No instructions yet.")).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("shows the prompt and the editor once the agent arrives", async () => {
    const view = renderWithI18n(section());

    view.rerender(section({ agent: baseAgent }));

    expect(screen.getByText("Review carefully.")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Edit" }));
    expect(screen.getByLabelText("Instructions")).toHaveValue("Review carefully.");
  });

  it("says so when a loaded agent really has no instructions", () => {
    renderWithI18n(section({ agent: { ...baseAgent, instructions: "" } }));

    expect(screen.getByText("No instructions yet.")).toBeInTheDocument();
  });
});
