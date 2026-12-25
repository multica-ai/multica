// @vitest-environment jsdom

import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import type {
  BatchUpdateAgentEnvRequest,
  BatchUpdateAgentEnvResponse,
} from "@multica/core/types";
import { toast } from "sonner";
import enCommon from "../../locales/en/common.json";
import enAgents from "../../locales/en/agents.json";

const TEST_RESOURCES = { en: { common: enCommon, agents: enAgents } };

const batchSpy = vi.hoisted(() =>
  vi.fn(async (_req: BatchUpdateAgentEnvRequest): Promise<BatchUpdateAgentEnvResponse> => ({
    dry_run: false,
    results: [],
  })),
);

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: { batchUpdateAgentEnv: batchSpy },
}));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => <span>avatar</span>,
}));
vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
}));

import { AgentBulkEnvDialog } from "./agent-bulk-env-dialog";
import type { AgentListRow } from "./agents-page";

function makeRow(id: string, name: string, runningCount = 0): AgentListRow {
  return {
    agent: { id, name, workspace_id: "ws-1", archived_at: null } as AgentListRow["agent"],
    runtime: null,
    presence: runningCount
      ? ({ runningCount, queuedCount: 0, capacity: 1 } as AgentListRow["presence"])
      : null,
    activity: null,
    runCount: 0,
    lastActiveDays: null,
    owner: null,
    isOwnedByMe: true,
    canManage: true,
  };
}

const ROWS = [makeRow("a1", "Atlas", 1), makeRow("a2", "Nova"), makeRow("a3", "Sage")];

// Fake server: Atlas already has API_KEY, Nova has nothing, Sage is not ours.
function fakeServer(req: BatchUpdateAgentEnvRequest): BatchUpdateAgentEnvResponse {
  const existing: Record<string, string[]> = { a1: ["API_KEY"], a2: [] };
  return {
    dry_run: !!req.dry_run,
    results: req.agent_ids.map((id) => {
      if (id === "a3") {
        return { agent_id: id, status: "skipped", reason: "forbidden", added: [], overwritten: [], removed: [] };
      }
      const has = existing[id] ?? [];
      const setKeys = Object.keys(req.set ?? {});
      const added = setKeys.filter((k) => !has.includes(k));
      const overwritten = setKeys.filter((k) => has.includes(k));
      const removed = (req.unset ?? []).filter((k) => has.includes(k));
      const changed = added.length + overwritten.length + removed.length > 0;
      return { agent_id: id, status: changed ? "updated" : "unchanged", added, overwritten, removed };
    }),
  };
}

function renderDialog() {
  const onApplied = vi.fn();
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <AgentBulkEnvDialog open onOpenChange={() => {}} rows={ROWS} onApplied={onApplied} />
      </I18nProvider>
    </QueryClientProvider>,
  );
  return { onApplied };
}

function fillRow(key: string, value?: string) {
  fireEvent.change(screen.getByLabelText("KEY"), { target: { value: key } });
  if (value !== undefined) {
    fireEvent.change(screen.getByLabelText("value"), { target: { value } });
  }
}

describe("AgentBulkEnvDialog", () => {
  beforeEach(() => {
    batchSpy.mockReset();
    batchSpy.mockImplementation(async (req) => fakeServer(req));
    vi.mocked(toast.success).mockReset();
    vi.mocked(toast.error).mockReset();
  });

  it("previews per agent from key names only, then sends the values on apply", async () => {
    const { onApplied } = renderDialog();
    fillRow("API_KEY", "sk-secret");

    await screen.findByRole("button", { name: "Apply to 2 agents" });
    const dryRun = batchSpy.mock.calls[0]![0];
    expect(dryRun).toEqual({ agent_ids: ["a1", "a2", "a3"], set: { API_KEY: "" }, dry_run: true });
    expect(JSON.stringify(batchSpy.mock.calls)).not.toContain("sk-secret");

    expect(screen.getByText("overwritten")).toBeTruthy();
    expect(screen.getByText("added")).toBeTruthy();
    expect(screen.getByText("Skipped · you can't edit this agent")).toBeTruthy();
    // Atlas has a run in progress.
    expect(screen.getByText("Running · applies from the next run")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Apply to 2 agents" }));
    await waitFor(() => expect(onApplied).toHaveBeenCalled());
    const applied = batchSpy.mock.calls.at(-1)![0];
    expect(applied).toEqual({ agent_ids: ["a1", "a2", "a3"], set: { API_KEY: "sk-secret" } });
    expect(toast.success).toHaveBeenCalledWith("Updated 2 agents");
  });

  it("removes by name in remove mode", async () => {
    const { onApplied } = renderDialog();
    fireEvent.click(screen.getByRole("tab", { name: "Remove" }));
    fillRow("API_KEY");

    const button = await screen.findByRole("button", { name: "Remove from 1 agent" });
    expect(screen.getByText("Doesn't have these variables")).toBeTruthy();
    fireEvent.click(button);
    await waitFor(() => expect(onApplied).toHaveBeenCalled());
    expect(batchSpy.mock.calls.at(-1)![0]).toEqual({ agent_ids: ["a1", "a2", "a3"], unset: ["API_KEY"] });
  });

  it("keeps the dialog and its input when some agents fail", async () => {
    const { onApplied } = renderDialog();
    fillRow("API_KEY", "sk-secret");
    const button = await screen.findByRole("button", { name: "Apply to 2 agents" });

    batchSpy.mockImplementationOnce(async (req) => ({
      dry_run: false,
      results: req.agent_ids.map((id) =>
        id === "a2"
          ? { agent_id: id, status: "failed", reason: "error", added: [], overwritten: [], removed: [] }
          : { agent_id: id, status: "updated", added: [], overwritten: ["API_KEY"], removed: [] },
      ),
    }));
    fireEvent.click(button);

    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith(
        "Updated 2; 1 failed. Your input is kept so you can retry.",
      ),
    );
    expect(onApplied).not.toHaveBeenCalled();
    expect((screen.getByLabelText("value") as HTMLInputElement).value).toBe("sk-secret");
  });

  it("shows why the preview failed and retries on request", async () => {
    batchSpy.mockRejectedValueOnce(new Error("at most 200 agents per request"));
    renderDialog();
    fillRow("API_KEY", "sk-secret");

    expect(await screen.findByText("at most 200 agents per request")).toBeTruthy();
    expect(
      (screen.getByRole("button", { name: "Apply to 0 agents" }) as HTMLButtonElement).disabled,
    ).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await screen.findByRole("button", { name: "Apply to 2 agents" });
    expect(screen.queryByText("at most 200 agents per request")).toBeNull();
  });

  it("flags an invalid name and does not ask the server", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      renderDialog();
      fillRow("1BAD-NAME", "x");

      expect(screen.getByText(/isn't a valid name/)).toBeTruthy();
      await act(async () => {
        vi.advanceTimersByTime(400);
      });
      expect(batchSpy).not.toHaveBeenCalled();
      expect(
        (screen.getByRole("button", { name: "Apply to 0 agents" }) as HTMLButtonElement).disabled,
      ).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });
});
