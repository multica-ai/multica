import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { workspaceKeys } from "@multica/core/workspace/queries";
import userEvent from "@testing-library/user-event";
import { renderWithI18n } from "../../test/i18n";
import { HandoffLimitInput, parseHandoffLimitDraft, WorkspaceSquadHandoffLimitsSection } from "./squad-handoff-limits";

vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn() } }));

describe("parseHandoffLimitDraft", () => {
  it("reads empty as inherit and whole numbers >= 1 as values", () => {
    expect(parseHandoffLimitDraft("")).toBeNull();
    expect(parseHandoffLimitDraft(" 12 ")).toBe(12);
    expect(parseHandoffLimitDraft("100000")).toBe(100000);
  });

  it("rejects everything else", () => {
    for (const bad of ["0", "-1", "1.5", "abc", "1e3"]) {
      expect(parseHandoffLimitDraft(bad)).toBeUndefined();
    }
  });
});

describe("HandoffLimitInput", () => {
  it("shows the inherited value as a placeholder and saves on Enter", async () => {
    const onCommit = vi.fn().mockResolvedValue(undefined);
    renderWithI18n(<HandoffLimitInput label="Rounds" value={null} inherited={3} disabled={false} onCommit={onCommit} />);
    const input = screen.getByRole("textbox", { name: "Rounds" });
    expect(input).toHaveAttribute("placeholder", "3");
    await userEvent.type(input, "7{Enter}");
    expect(onCommit).toHaveBeenCalledWith(7);
  });

  it("clears to inherit when emptied", async () => {
    const onCommit = vi.fn().mockResolvedValue(undefined);
    renderWithI18n(<HandoffLimitInput label="Rounds" value={5} inherited={3} disabled={false} onCommit={onCommit} />);
    const input = screen.getByRole("textbox", { name: "Rounds" });
    await userEvent.clear(input);
    await userEvent.tab();
    expect(onCommit).toHaveBeenCalledWith(null);
  });

  it("does not save an invalid value", async () => {
    const onCommit = vi.fn().mockResolvedValue(undefined);
    renderWithI18n(<HandoffLimitInput label="Rounds" value={null} inherited={3} disabled={false} onCommit={onCommit} />);
    const input = screen.getByRole("textbox", { name: "Rounds" });
    await userEvent.type(input, "0{Enter}");
    expect(onCommit).not.toHaveBeenCalled();
    expect(input).toHaveAttribute("aria-invalid", "true");
  });

  it("waits for a slow save before taking the next edit, so restoring the old value is saved", async () => {
    let resolveFirst: () => void = () => {};
    const saves: (number | null)[] = [];
    function Field() {
      const [value, setValue] = useState<number | null>(null);
      return (
        <HandoffLimitInput
          label="Rounds"
          value={value}
          inherited={3}
          disabled={false}
          onCommit={(next) => {
            saves.push(next);
            const stored = () => setValue(next);
            if (saves.length === 1) {
              return new Promise<void>((resolve) => {
                resolveFirst = () => {
                  stored();
                  resolve();
                };
              });
            }
            stored();
            return Promise.resolve();
          }}
        />
      );
    }
    renderWithI18n(<Field />);
    const input = screen.getByRole("textbox", { name: "Rounds" });
    await userEvent.type(input, "8");
    await userEvent.tab();
    expect(saves).toEqual([8]);
    // The first response is delayed: the field takes no edit meanwhile.
    expect(input).toHaveAttribute("readonly");
    await userEvent.click(input);
    await userEvent.tab();
    expect(saves).toEqual([8]);
    expect(input).toHaveValue("8");
    await act(async () => resolveFirst());
    await waitFor(() => expect(input).not.toHaveAttribute("readonly"));
    // Back to inherit after the save landed: saved, not skipped.
    await userEvent.clear(input);
    await userEvent.tab();
    expect(saves).toEqual([8, null]);
    await waitFor(() => expect(input).toHaveValue(""));
  });

  it("does not save an unchanged value", async () => {
    const onCommit = vi.fn().mockResolvedValue(undefined);
    renderWithI18n(<HandoffLimitInput label="Rounds" value={5} inherited={3} disabled={false} onCommit={onCommit} />);
    await userEvent.click(screen.getByRole("textbox", { name: "Rounds" }));
    await userEvent.tab();
    expect(onCommit).not.toHaveBeenCalled();
  });
});

const wsMocks = vi.hoisted(() => ({ update: vi.fn() }));
vi.mock("@multica/core/api", () => ({ api: { updateWorkspaceSquadHandoffLimits: wsMocks.update } }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", settings: { squad_handoff_daily_limit: 40, pr_merge_status: "done" } }),
}));

function deferred<T>() {
  let resolve!: (v: T) => void;
  const promise = new Promise<T>((r) => (resolve = r));
  return { promise, resolve };
}

function renderSection() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(workspaceKeys.list(), [
    {
      id: "ws-1",
      pinned_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-08T00:00:00Z",
      settings: { squad_handoff_daily_limit: 40, pr_merge_status: "done" },
    },
  ]);
  const invalidate = vi.spyOn(qc, "invalidateQueries").mockResolvedValue();
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <WorkspaceSquadHandoffLimitsSection canManage />
    </QueryClientProvider>,
  );
  const cached = () => (qc.getQueryData(workspaceKeys.list()) as Array<Record<string, unknown>>)[0]!;
  const [round, daily] = screen.getAllByRole("textbox");
  return { cached, invalidate, round: round!, daily: daily! };
}

const response = (settings: Record<string, unknown>) => ({ id: "ws-1", updated_at: "2026-12-08T00:00:01Z", settings });

describe("WorkspaceSquadHandoffLimitsSection", () => {
  it("sends only the changed limit, keeps list-only fields, and refetches when done", async () => {
    wsMocks.update.mockReset().mockResolvedValue(response({ squad_handoff_round_limit: 7, squad_handoff_daily_limit: 40 }));
    const { cached, invalidate, round } = renderSection();
    await userEvent.type(round, "7{Enter}");
    expect(wsMocks.update).toHaveBeenCalledWith("ws-1", { round_limit: 7 });
    await waitFor(() => expect(invalidate).toHaveBeenCalledWith({ queryKey: workspaceKeys.list() }));
    expect(cached()).toMatchObject({
      pinned_at: "2026-12-01T00:00:00Z",
      settings: { squad_handoff_round_limit: 7, squad_handoff_daily_limit: 40, pr_merge_status: "done" },
    });
  });

  it("does not let a late response roll back the other field", async () => {
    const roundSave = deferred<unknown>();
    const dailySave = deferred<unknown>();
    wsMocks.update.mockReset().mockReturnValueOnce(roundSave.promise).mockReturnValueOnce(dailySave.promise);
    const { cached, invalidate, round, daily } = renderSection();
    await userEvent.type(round, "7{Enter}");
    await userEvent.clear(daily);
    await userEvent.type(daily, "50{Enter}");
    expect(wsMocks.update).toHaveBeenCalledTimes(2);
    // A field waits for its own save; the other field stays editable.
    expect(round).toHaveAttribute("readonly");

    // Responses arrive in reverse order; the round response is stale for the
    // daily field.
    await act(async () => dailySave.resolve(response({ squad_handoff_daily_limit: 50 })));
    expect(invalidate).not.toHaveBeenCalled();
    await act(async () => roundSave.resolve(response({ squad_handoff_round_limit: 7, squad_handoff_daily_limit: 40 })));
    expect(cached().settings).toMatchObject({ squad_handoff_round_limit: 7, squad_handoff_daily_limit: 50 });
    expect(invalidate).toHaveBeenCalledTimes(1);
  });

  it("leaves the cache to the refetch when the response is malformed", async () => {
    wsMocks.update.mockReset().mockResolvedValue(null);
    const { cached, invalidate, round } = renderSection();
    await userEvent.type(round, "7{Enter}");
    await waitFor(() => expect(invalidate).toHaveBeenCalled());
    expect(cached().settings).toEqual({ squad_handoff_daily_limit: 40, pr_merge_status: "done" });
  });
});
