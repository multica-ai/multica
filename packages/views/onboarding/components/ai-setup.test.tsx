import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { configStore } from "@multica/core/config";
import type { AgentRuntime } from "@multica/core/types";
import enCommon from "../../locales/en/common.json";
import enOnboarding from "../../locales/en/onboarding.json";

const TEST_RESOURCES = { en: { common: enCommon, onboarding: enOnboarding } };

const mocks = vi.hoisted(() => ({
  runtimes: [] as AgentRuntime[],
  agents: [] as unknown[],
  projects: [] as unknown[],
  squads: [] as unknown[],
}));

vi.mock("sonner", () => ({ toast: Object.assign(vi.fn(), { success: vi.fn(), error: vi.fn() }) }));
vi.mock("./use-runtime-picker", () => ({ useRuntimePicker: () => ({ runtimes: mocks.runtimes }) }));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    listAgents: vi.fn(async () => mocks.agents),
    listProjects: vi.fn(async () => ({ projects: mocks.projects, total: mocks.projects.length })),
    listSquads: vi.fn(async () => mocks.squads),
  },
}));

import { StepAiSetupProgress } from "./ai-setup";

function runtime(id: string, provider: string, daemonId: string): AgentRuntime {
  return { id, provider, status: "online", daemon_id: daemonId, name: provider } as unknown as AgentRuntime;
}

function renderProgress(props: Partial<React.ComponentProps<typeof StepAiSetupProgress>> = {}) {
  const onEnter = vi.fn(async () => undefined);
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <StepAiSetupProgress wsId="ws-1" wsSlug="acme" isDesktop={false} onEnter={onEnter} onBack={vi.fn()} {...props} />
      </I18nProvider>
    </QueryClientProvider>,
  );
  return { onEnter };
}

beforeEach(() => {
  configStore.getState().setDaemonConfig({ daemonSetupTarget: "cloud" });
  mocks.runtimes = [];
  mocks.agents = [];
  mocks.projects = [];
  mocks.squads = [];
});

afterEach(() => cleanup());

describe("StepAiSetupProgress", () => {
  it("waits for the computer and holds the workspace back until there is an agent", () => {
    renderProgress();
    expect(screen.getByText("Waiting for the AI to connect your computer...")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Enter workspace" })).toBeDisabled();
  });

  it("lists what the AI created in order and lets the member in once an agent exists", async () => {
    mocks.runtimes = [runtime("rt-claude", "claude", "d-1"), runtime("rt-codex", "codex", "d-1")];
    mocks.projects = [{ id: "p-1", title: "multica", description: "Main repo", created_at: "2026-12-01T10:00:00Z" }];
    mocks.agents = [
      { id: "mika", name: "Mika", system_key: "mika", runtime_id: "", description: "", created_at: "2026-12-01T09:00:00Z" },
      { id: "a-1", name: "Builder", runtime_id: "rt-codex", description: "Writes code\nand opens PRs", created_at: "2026-12-01T10:01:00Z" },
    ];
    mocks.squads = [{ id: "s-1", name: "Core", description: "", archived_at: null, created_at: "2026-12-01T10:02:00Z" }];
    const { onEnter } = renderProgress();

    expect(await screen.findByText("Agent Builder")).toBeInTheDocument();
    expect(screen.getByText("Your computer is connected")).toBeInTheDocument();
    expect(screen.getByText("Available: Claude Code, Codex")).toBeInTheDocument();
    expect(screen.getByText("Codex · Writes code")).toBeInTheDocument();
    expect(screen.queryByText("Agent Mika")).toBeNull();
    const rows = screen.getAllByRole("listitem").map((row) => row.textContent);
    expect(rows.findIndex((text) => text?.includes("Project multica"))).toBeLessThan(
      rows.findIndex((text) => text?.includes("Squad Core")),
    );

    const enter = screen.getByRole("button", { name: "Enter workspace" });
    await waitFor(() => expect(enter).toBeEnabled());
    await userEvent.click(enter);
    expect(onEnter).toHaveBeenCalledTimes(1);
  });

  it("on Desktop, counts only this computer and says Desktop runs it", async () => {
    mocks.runtimes = [runtime("rt-local", "claude", "d-local"), runtime("rt-other", "codex", "d-other")];
    renderProgress({ isDesktop: true, localDaemonId: "d-local" });
    expect(await screen.findByText("This computer is connected")).toBeInTheDocument();
    expect(screen.getByText("Run by Multica Desktop · Available: Claude Code")).toBeInTheDocument();
  });
});
