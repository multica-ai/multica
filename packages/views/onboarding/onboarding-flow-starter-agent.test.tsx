import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../locales/en/common.json";
import enOnboarding from "../locales/en/onboarding.json";
import enWorkspace from "../locales/en/workspace.json";

const TEST_RESOURCES = {
  en: { common: enCommon, onboarding: enOnboarding, workspace: enWorkspace },
};

const {
  mockSaveQuestionnaire,
  mockCompleteOnboarding,
  mockBootstrapMutateAsync,
  mockToastError,
} = vi.hoisted(() => ({
  mockSaveQuestionnaire: vi.fn(),
  mockCompleteOnboarding: vi.fn(),
  mockBootstrapMutateAsync: vi.fn(),
  mockToastError: vi.fn(),
}));

vi.mock("sonner", () => ({
  toast: { error: (...args: unknown[]) => mockToastError(...args) },
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: unknown) => unknown) =>
    selector({
      user: {
        id: "u-1",
        email: "dev@localhost",
        name: "Dev",
        onboarding_questionnaire: {},
      },
    }),
}));

vi.mock("@multica/core/workspace", () => ({
  useWorkspaceList: () => ({ workspaces: [], ready: true }),
}));

vi.mock("@multica/core/onboarding", async () => {
  const actual = await vi.importActual<Record<string, unknown>>(
    "@multica/core/onboarding",
  );
  return {
    ...actual,
    saveQuestionnaire: (...args: unknown[]) => mockSaveQuestionnaire(...args),
    completeOnboarding: (...args: unknown[]) => mockCompleteOnboarding(...args),
    useBootstrapStarterAgent: () => ({ mutateAsync: mockBootstrapMutateAsync }),
  };
});

const NEW_WORKSPACE = { id: "ws-new", slug: "new-ws", name: "New" };
const CONNECTED_RUNTIME = {
  id: "rt-1",
  workspace_id: "ws-new",
  name: "MacBook · Claude",
  runtime_mode: "local",
  provider: "claude",
  status: "online",
};

vi.mock("./components/onboarding-logout-button", () => ({
  OnboardingLogoutButton: () => null,
}));

vi.mock("./steps/step-workspace", () => ({
  StepWorkspace: ({ onCreated }: { onCreated: (ws: unknown) => void }) => (
    <button type="button" onClick={() => onCreated(NEW_WORKSPACE)}>
      create workspace
    </button>
  ),
}));

vi.mock("./steps/step-runtime-connect", () => ({
  StepRuntimeConnect: ({
    onNext,
  }: {
    onNext: (rt: unknown, model?: string) => Promise<void>;
  }) => (
    <button
      type="button"
      onClick={() => void onNext(CONNECTED_RUNTIME, "claude-sonnet-4-6").catch(() => {})}
    >
      connect runtime
    </button>
  ),
}));

import { OnboardingFlow } from "./onboarding-flow";
import { STARTER_AGENT_INSTRUCTIONS } from "./templates";

describe("OnboardingFlow — connected runtime starter agent", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockSaveQuestionnaire.mockResolvedValue(undefined);
    mockCompleteOnboarding.mockResolvedValue(undefined);
    mockBootstrapMutateAsync.mockResolvedValue({
      agent: { id: "agent-1", name: "Assistant" },
      chatSession: { id: "session-1" },
    });
  });

  it("creates an ordinary starter agent and lands on its blank chat session", async () => {
    const onComplete = vi.fn();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <OnboardingFlow
            mode="new_workspace"
            onCancel={vi.fn()}
            onComplete={onComplete}
          />
        </I18nProvider>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "create workspace" }));
    fireEvent.click(screen.getByRole("button", { name: "connect runtime" }));

    await waitFor(() => {
      expect(onComplete).toHaveBeenCalledWith(NEW_WORKSPACE, {
        kind: "chat",
        sessionId: "session-1",
      });
    });

    expect(mockBootstrapMutateAsync).toHaveBeenCalledWith({
      workspaceId: "ws-new",
      workspaceSlug: "new-ws",
      runtimeId: "rt-1",
      model: "claude-sonnet-4-6",
      ownerId: "u-1",
      name: "Assistant",
      description:
        "General-purpose workspace assistant. Turns goals into issues, coordinates work, and helps get things done.",
      instructions: STARTER_AGENT_INSTRUCTIONS,
    });
    expect(mockCompleteOnboarding).toHaveBeenCalledWith("full", "ws-new");
  });

  it("reuses the created starter chat session when retrying after completeOnboarding fails", async () => {
    mockCompleteOnboarding
      .mockRejectedValueOnce(new Error("transient network error"))
      .mockResolvedValueOnce(undefined);

    const onComplete = vi.fn();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <OnboardingFlow
            mode="new_workspace"
            onCancel={vi.fn()}
            onComplete={onComplete}
          />
        </I18nProvider>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "create workspace" }));
    fireEvent.click(screen.getByRole("button", { name: "connect runtime" }));

    await waitFor(() => {
      expect(mockToastError).toHaveBeenCalledWith("transient network error");
    });
    expect(onComplete).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "connect runtime" }));

    await waitFor(() => {
      expect(onComplete).toHaveBeenCalledWith(NEW_WORKSPACE, {
        kind: "chat",
        sessionId: "session-1",
      });
    });
    expect(mockBootstrapMutateAsync).toHaveBeenCalledTimes(1);
  });

  it("refuses to complete onboarding and preserves retry when session id is missing", async () => {
    mockBootstrapMutateAsync
      .mockResolvedValueOnce({
        agent: { id: "agent-1", name: "Assistant" },
        chatSession: {},
      })
      .mockResolvedValueOnce({
        agent: { id: "agent-1", name: "Assistant" },
        chatSession: { id: "session-recovered" },
      });

    const onComplete = vi.fn();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <OnboardingFlow
            mode="new_workspace"
            onCancel={vi.fn()}
            onComplete={onComplete}
          />
        </I18nProvider>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "create workspace" }));
    fireEvent.click(screen.getByRole("button", { name: "connect runtime" }));

    await waitFor(() => {
      expect(mockToastError).toHaveBeenCalled();
    });
    expect(mockCompleteOnboarding).not.toHaveBeenCalled();
    expect(onComplete).not.toHaveBeenCalled();

    // Retry button stays actionable and succeeds on the second attempt.
    fireEvent.click(screen.getByRole("button", { name: "connect runtime" }));

    await waitFor(() => {
      expect(onComplete).toHaveBeenCalledWith(NEW_WORKSPACE, {
        kind: "chat",
        sessionId: "session-recovered",
      });
    });
    expect(mockBootstrapMutateAsync).toHaveBeenCalledTimes(2);
    expect(mockCompleteOnboarding).toHaveBeenCalledTimes(1);
  });
});
