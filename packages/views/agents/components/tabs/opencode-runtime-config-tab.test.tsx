import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import enAgents from "../../../locales/en/agents.json";
import { OpencodeRuntimeConfigTab } from "./opencode-runtime-config-tab";

describe("OpenCode runtime settings", () => {
  function form(config: Record<string, unknown>, onSave: (updates: { runtime_config: Record<string, unknown> }) => Promise<void> = async () => {}, canEdit = true) {
    return (
      <I18nProvider locale="en" resources={{ en: { agents: enAgents } }}>
        <OpencodeRuntimeConfigTab agent={{ runtime_config: config }} onSave={onSave} canEdit={canEdit} />
      </I18nProvider>
    );
  }

  it("saves a custom mode and preserves unrelated configuration", async () => {
    const onSave = vi.fn(async () => {});
    render(form({ mode: "build", keep: true }, onSave));
    fireEvent.change(screen.getByLabelText("Mode"), { target: { value: " reviewer " } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(onSave).toHaveBeenCalledWith({ runtime_config: { mode: "reviewer", keep: true } }));
  });

  it("clears mode without removing unrelated configuration", async () => {
    const onSave = vi.fn(async () => {});
    render(form({ mode: "plan", keep: true }, onSave));
    fireEvent.change(screen.getByLabelText("Mode"), { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(onSave).toHaveBeenCalledWith({ runtime_config: { keep: true } }));
  });

  it("keeps a rejected draft through an optimistic prop update and rollback", async () => {
    let reject!: (error: Error) => void;
    const request = new Promise<void>((_resolve, rejectRequest) => { reject = rejectRequest; });
    const onSave = vi.fn(() => request);
    const { rerender } = render(form({ mode: "build" }, onSave));
    fireEvent.change(screen.getByLabelText("Mode"), { target: { value: "plan" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(screen.getByLabelText("Mode")).toBeDisabled();
    rerender(form({ mode: "plan" }, onSave));
    rerender(form({ mode: "build" }, onSave));
    await act(async () => reject(new Error("save denied")));
    expect(screen.getByLabelText("Mode")).toHaveValue("plan");
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("adopts incoming settings only while there is no local draft", () => {
    const { rerender } = render(form({ mode: "build" }));
    rerender(form({ mode: "plan" }));
    expect(screen.getByLabelText("Mode")).toHaveValue("plan");
    fireEvent.change(screen.getByLabelText("Mode"), { target: { value: "reviewer" } });
    rerender(form({ mode: "build" }));
    expect(screen.getByLabelText("Mode")).toHaveValue("reviewer");
  });

  it("does not allow a read-only viewer to save", () => {
    const onSave = vi.fn(async () => {});
    render(form({ mode: "plan" }, onSave, false));
    expect(screen.getByLabelText("Mode")).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    expect(onSave).not.toHaveBeenCalled();
  });
});
