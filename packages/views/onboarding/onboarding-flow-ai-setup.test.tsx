import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../locales/en/common.json";
import enOnboarding from "../locales/en/onboarding.json";
import enWorkspace from "../locales/en/workspace.json";

const TEST_RESOURCES = {
  en: { common: enCommon, onboarding: enOnboarding, workspace: enWorkspace },
};

const mocks = vi.hoisted(() => ({
  completeOnboarding: vi.fn(),
  toastError: vi.fn(),
  agents: [] as Array<{ id: string; owner_id: string | null; system_key?: string }>,
}));

vi.mock("sonner", () => ({ toast: { error: mocks.toastError } }));
vi.mock("../auth", () => ({ useLogout: () => vi.fn() }));

vi.mock("@multica/core/api", async () => ({
  ...(await vi.importActual<Record<string, unknown>>("@multica/core/api")),
  api: { listAgents: vi.fn(async () => mocks.agents) },
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector: (s: { user: unknown }) => unknown) =>
      selector({ user: { id: "u-1", name: "Ada", onboarding_questionnaire: {} } }),
    { getState: () => ({ user: { id: "u-1" } }) },
  ),
}));

vi.mock("@multica/core/workspace", () => ({
  useWorkspaceList: () => ({ workspaces: [], ready: true }),
}));

vi.mock("@multica/core/onboarding", async () => ({
  ...(await vi.importActual<Record<string, unknown>>("@multica/core/onboarding")),
  completeOnboarding: (...args: unknown[]) => mocks.completeOnboarding(...args),
}));

const NEW_WORKSPACE = { id: "ws-new", slug: "new-ws", name: "New" };
const AI_KEY = `multica:onboarding:ai-setup:${NEW_WORKSPACE.id}`;

vi.mock("./steps/step-workspace", () => ({
  StepWorkspace: ({ onCreated }: { onCreated: (ws: unknown) => void }) => (
    <button type="button" onClick={() => onCreated(NEW_WORKSPACE)}>
      create workspace
    </button>
  ),
}));

vi.mock("./steps/step-agent-setup", () => ({
  StepAgentSetup: ({ onAiSetup }: { onAiSetup?: () => void }) => (
    <button type="button" onClick={onAiSetup}>
      copy prompt
    </button>
  ),
}));

vi.mock("./components/ai-setup", () => ({
  StepAiSetupProgress: ({ onEnter, onBack }: { onEnter: () => Promise<void>; onBack: () => void }) => (
    <>
      <button type="button" onClick={() => void onEnter()}>
        enter workspace
      </button>
      <button type="button" onClick={onBack}>
        another way
      </button>
    </>
  ),
}));

import { OnboardingFlow } from "./onboarding-flow";

function renderAtAgentStep() {
  const onComplete = vi.fn();
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <OnboardingFlow mode="new_workspace" onCancel={vi.fn()} onComplete={onComplete} />
      </I18nProvider>
    </QueryClientProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "create workspace" }));
  return { onComplete };
}

beforeEach(() => {
  localStorage.clear();
  mocks.agents = [];
  mocks.completeOnboarding.mockReset().mockResolvedValue(undefined);
  mocks.toastError.mockReset();
});

afterEach(() => cleanup());

describe("OnboardingFlow — AI setup", () => {
  it("follows the AI tool's progress once the prompt is copied, and enters the workspace with the ai_setup path", async () => {
    const { onComplete } = renderAtAgentStep();

    fireEvent.click(screen.getByRole("button", { name: "copy prompt" }));
    expect(localStorage.getItem(AI_KEY)).toBe("1");

    fireEvent.click(await screen.findByRole("button", { name: "enter workspace" }));
    await waitFor(() => expect(onComplete).toHaveBeenCalledWith(NEW_WORKSPACE));
    expect(mocks.completeOnboarding).toHaveBeenCalledWith("ai_setup", NEW_WORKSPACE.id);
    expect(localStorage.getItem(AI_KEY)).toBeNull();
  });

  it("stays on the progress when completing onboarding fails", async () => {
    mocks.completeOnboarding.mockRejectedValue(new Error("network down"));
    const { onComplete } = renderAtAgentStep();
    fireEvent.click(screen.getByRole("button", { name: "copy prompt" }));
    fireEvent.click(await screen.findByRole("button", { name: "enter workspace" }));

    await waitFor(() => expect(mocks.toastError).toHaveBeenCalledWith("network down"));
    expect(onComplete).not.toHaveBeenCalled();
    expect(localStorage.getItem(AI_KEY)).toBe("1");
  });

  it("returns to the other ways and forgets the hand-off", async () => {
    renderAtAgentStep();
    fireEvent.click(screen.getByRole("button", { name: "copy prompt" }));
    fireEvent.click(await screen.findByRole("button", { name: "another way" }));

    expect(screen.getByRole("button", { name: "copy prompt" })).toBeInTheDocument();
    expect(localStorage.getItem(AI_KEY)).toBeNull();
  });

  it("resumes the progress after a reload", () => {
    localStorage.setItem(AI_KEY, "1");
    renderAtAgentStep();
    expect(screen.getByRole("button", { name: "enter workspace" })).toBeInTheDocument();
  });

  it("shows the progress, not a second agent form, when the member already has an agent here", async () => {
    mocks.agents = [{ id: "a-1", owner_id: "u-1" }];
    renderAtAgentStep();
    expect(await screen.findByRole("button", { name: "enter workspace" })).toBeInTheDocument();
  });

  it("ignores system agents and other members' agents", async () => {
    mocks.agents = [
      { id: "mika", owner_id: "u-1", system_key: "mika" },
      { id: "a-2", owner_id: "u-2" },
    ];
    renderAtAgentStep();
    await waitFor(() => expect(screen.getByRole("button", { name: "copy prompt" })).toBeInTheDocument());
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(screen.queryByRole("button", { name: "enter workspace" })).toBeNull();
  });
});
