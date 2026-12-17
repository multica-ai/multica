import { act, cleanup, fireEvent, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import {
  useTrialNoticeStore,
  workspaceSubscriptionKeys,
} from "@multica/core/billing";
import { useModalStore } from "@multica/core/modals";
import { notificationPreferenceKeys } from "@multica/core/notification-preferences/queries";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import type { User, WorkspaceSubscriptionSummary } from "@multica/core/types";
import { AutoArchivePromptDialog } from "../inbox/components/auto-archive-prompt-dialog";
import { SourceBackfillModal } from "../onboarding";
import { renderWithI18n } from "../test/i18n";
import { WorkspaceTrialNotices } from "./trial-notices";

const h = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const { create } = require("zustand") as typeof import("zustand");
  return {
    workspace: { id: "ws-a", name: "Alpha Co", slug: "alpha" },
    auth: create<{ user: User | null }>(() => ({ user: null })),
    reducedMotion: false,
    captureLaunchOfferAction: vi.fn(),
    resolveAutoArchive: vi.fn(),
    saveQuestionnaire: vi.fn(),
    push: vi.fn(),
  };
});

vi.mock("@multica/core/auth", () => ({ useAuthStore: h.auth }));
vi.mock("@multica/core/appearance", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/appearance")>(
      "@multica/core/appearance",
    );
  return { ...actual, prefersReducedMotion: () => h.reducedMotion };
});

vi.mock("@multica/core/config", () => ({ useFeatureEnabled: () => true }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => h.workspace,
  useWorkspacePaths: () => ({
    settings: () => `/${h.workspace.slug}/settings`,
    chat: () => `/${h.workspace.slug}/chat`,
  }),
}));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({
    userId: "u1",
    role: "owner" as const,
    member: null,
    isLoading: false,
  }),
}));
vi.mock("@multica/core/billing", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/billing")>(
      "@multica/core/billing",
    );
  return {
    ...actual,
    captureLaunchOfferAction: (...args: unknown[]) =>
      h.captureLaunchOfferAction(...args),
  };
});
vi.mock("@multica/core/onboarding", async () => {
  const actual = await vi.importActual<
    typeof import("@multica/core/onboarding")
  >("@multica/core/onboarding");
  return {
    ...actual,
    saveQuestionnaire: (...args: unknown[]) => h.saveQuestionnaire(...args),
  };
});
vi.mock("@multica/core/notification-preferences/mutations", () => ({
  // The prompt stays open until mutateAsync settles. The fork records the
  // answer only after that promise resolves.
  useResolveAutoArchivePrompt: () => ({
    mutate: h.resolveAutoArchive,
    mutateAsync: (preferences: unknown) => {
      h.resolveAutoArchive(preferences);
      return Promise.resolve();
    },
  }),
}));
vi.mock("../navigation", () => ({
  useNavigation: () => ({
    pathname: `/${h.workspace.slug}/inbox`,
    push: h.push,
  }),
}));

const ELIGIBLE_SUMMARY = {
  entitlement: { plan: "free", status: "active", limits: {} },
  trial: null,
  availableActions: { startTrial: true },
  humanMembers: 2,
} as unknown as WorkspaceSubscriptionSummary;

const USER_NEEDS_SOURCE = {
  id: "u1",
  name: "Ada",
  email: "ada@example.com",
  onboarded_at: "2026-01-01T00:00:00Z",
  onboarding_questionnaire: { role: "engineer" },
} as unknown as User;

function openDialogCount(): number {
  return document.querySelectorAll('[role="dialog"][data-open]').length;
}

async function dismissAutoArchivePrompt() {
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    await vi.advanceTimersByTimeAsync(0);
  });
}

function makeQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
        staleTime: Infinity,
      },
    },
  });
}

function installDefaultApi(overrides: Partial<ApiClient> = {}) {
  setApiInstance({
    getWorkspaceSubscriptionSummary: vi.fn().mockResolvedValue(ELIGIBLE_SUMMARY),
    getWorkspaceSubscriptionPrices: vi
      .fn()
      .mockResolvedValue({ launchDiscount: null }),
    getMemberLimit: vi.fn().mockResolvedValue({ action: "observe" }),
    getStorageUsage: vi.fn().mockResolvedValue({ action: "observe" }),
    getAutopilotQuotaUsage: vi.fn().mockResolvedValue({ action: "observe" }),
    listIssues: vi.fn().mockResolvedValue({ issues: [], total: 0 }),
    ...overrides,
  } as unknown as ApiClient);
}

beforeEach(() => {
  vi.useFakeTimers();
  h.workspace = { id: "ws-a", name: "Alpha Co", slug: "alpha" };
  h.reducedMotion = false;
  h.captureLaunchOfferAction.mockReset();
  h.resolveAutoArchive.mockReset();
  h.saveQuestionnaire.mockReset();
  h.push.mockReset();
  useTrialNoticeStore.setState({ seen: [] });
  useModalStore.setState({
    modal: null,
    data: null,
    limitRecoveryWorkspaceId: null,
  });
  useSessionPromptStore.setState({
    prompted: false,
    deckDealt: false,
    surveyPending: false,
    activeDialogs: [],
    corner: null,
  });
  h.auth.setState({ user: USER_NEEDS_SOURCE });
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("LaunchOfferDialog coordination with sibling dialogs", () => {
  it("keeps SourceBackfillModal first across cached workspace switches and tracks shown only after the survey closes", async () => {
    const qc = makeQueryClient();
    const listIssues = vi.fn(({ workspace_id }: { workspace_id: string }) =>
      Promise.resolve({ issues: [], total: workspace_id === "ws-b" ? 3 : 0 }),
    );
    installDefaultApi({ listIssues: listIssues as unknown as ApiClient["listIssues"] });
    h.saveQuestionnaire.mockImplementation(async () => {
      h.auth.setState({
        user: {
          ...USER_NEEDS_SOURCE,
          onboarding_questionnaire: { source: [], source_skipped: true },
        } as unknown as User,
      });
    });

    const tree = () => (
      <QueryClientProvider client={qc}>
        {/* Same mount order as DashboardLayout: trial notices before source survey. */}
        <WorkspaceTrialNotices />
        <SourceBackfillModal />
      </QueryClientProvider>
    );

    const { rerender } = renderWithI18n(tree());
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });

    // Workspace A has 0 completed agent issues, so LaunchOfferDialog opens immediately.
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Introducing Multica plans",
    );
    fireEvent.click(screen.getByRole("button", { name: "Later" }));
    expect(openDialogCount()).toBe(0);

    // Enter Workspace B (eligible for both survey and launch offer).
    h.workspace = { id: "ws-b", name: "Beta Co", slug: "beta" };
    rerender(tree());
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(openDialogCount()).toBe(0);

    // Within the survey's 700ms entrance delay, switch back to A then return to B.
    // Both B's billing summary and agent-done count are now cached.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(200);
    });
    h.workspace = { id: "ws-a", name: "Alpha Co", slug: "alpha" };
    rerender(tree());
    expect(openDialogCount()).toBe(0);

    h.workspace = { id: "ws-b", name: "Beta Co", slug: "beta" };
    rerender(tree());
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });

    // LaunchOfferDialog must NOT sneak open ahead of the pending survey or report shown.
    expect(openDialogCount()).toBe(0);
    expect(
      h.captureLaunchOfferAction.mock.calls.filter(
        ([event]) => event?.workspaceId === "ws-b" && event?.action === "shown",
      ),
    ).toHaveLength(0);

    // Survey opens after its 700ms timer; still at most one dialog and no launch-offer shown.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(700);
    });
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "How did you hear about Multica?",
    );
    expect(
      h.captureLaunchOfferAction.mock.calls.filter(
        ([event]) => event?.workspaceId === "ws-b" && event?.action === "shown",
      ),
    ).toHaveLength(0);

    // Closing the survey lets LaunchOfferDialog open once and report shown once.
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Skip" }));
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Introducing Multica plans",
    );
    expect(
      h.captureLaunchOfferAction.mock.calls.filter(
        ([event]) => event?.workspaceId === "ws-b" && event?.action === "shown",
      ),
    ).toHaveLength(1);

    fireEvent.click(screen.getByRole("button", { name: "Later" }));
    expect(openDialogCount()).toBe(0);
    expect(
      h.captureLaunchOfferAction.mock.calls.filter(
        ([event]) => event?.workspaceId === "ws-b" && event?.action === "shown",
      ),
    ).toHaveLength(1);
  });

  it("yields to AutoArchivePromptDialog when billing resolves mid-dialog and opens once after it closes", async () => {
    const qc = makeQueryClient();
    h.workspace = { id: "ws-b", name: "Beta Co", slug: "beta" };
    let resolveSummary!: (value: WorkspaceSubscriptionSummary) => void;
    const summaryPromise = new Promise<WorkspaceSubscriptionSummary>(
      (resolve) => {
        resolveSummary = resolve;
      },
    );
    installDefaultApi({
      getWorkspaceSubscriptionSummary: vi.fn(() => summaryPromise),
    });
    qc.setQueryData(notificationPreferenceKeys.all("ws-b"), {
      workspace_id: "ws-b",
      preferences: {},
      auto_archive_prompt: true,
    });

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <WorkspaceTrialNotices />
        <AutoArchivePromptDialog wsId="ws-b" active />
      </QueryClientProvider>,
    );

    // AutoArchivePromptDialog is already open while billing summary is in flight.
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Archive notifications once you've handled them",
    );

    // Billing summary resolves while AutoArchivePromptDialog is open: still only one dialog.
    await act(async () => {
      resolveSummary(ELIGIBLE_SUMMARY);
      await Promise.resolve();
    });
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Archive notifications once you've handled them",
    );
    expect(h.captureLaunchOfferAction).not.toHaveBeenCalled();

    // Closing AutoArchivePromptDialog opens LaunchOfferDialog once and reports shown once.
    await dismissAutoArchivePrompt();
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Introducing Multica plans",
    );
    expect(
      h.captureLaunchOfferAction.mock.calls.filter(
        ([event]) => event?.workspaceId === "ws-b" && event?.action === "shown",
      ),
    ).toHaveLength(1);

    fireEvent.click(screen.getByRole("button", { name: "Later" }));
    expect(openDialogCount()).toBe(0);
    expect(
      h.captureLaunchOfferAction.mock.calls.filter(
        ([event]) => event?.workspaceId === "ws-b" && event?.action === "shown",
      ),
    ).toHaveLength(1);
  });

  it("never stacks even when AutoArchivePromptDialog and cached billing summary arrive in the same commit", async () => {
    const qc = makeQueryClient();
    h.workspace = { id: "ws-b", name: "Beta Co", slug: "beta" };
    installDefaultApi();
    qc.setQueryData(workspaceSubscriptionKeys.summary("ws-b"), ELIGIBLE_SUMMARY);
    qc.setQueryData(notificationPreferenceKeys.all("ws-b"), {
      workspace_id: "ws-b",
      preferences: {},
      auto_archive_prompt: true,
    });

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <WorkspaceTrialNotices />
        <AutoArchivePromptDialog wsId="ws-b" active />
      </QueryClientProvider>,
    );

    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Archive notifications once you've handled them",
    );
    expect(h.captureLaunchOfferAction).not.toHaveBeenCalled();

    await dismissAutoArchivePrompt();
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Introducing Multica plans",
    );
    expect(
      h.captureLaunchOfferAction.mock.calls.filter(
        ([event]) => event?.workspaceId === "ws-b" && event?.action === "shown",
      ),
    ).toHaveLength(1);
  });

  it("yields during an in-flight trial start when AutoArchivePromptDialog opens, and stays closed on success", async () => {
    const qc = makeQueryClient();
    h.workspace = { id: "ws-b", name: "Beta Co", slug: "beta" };
    let resolveTrial!: (value: WorkspaceSubscriptionSummary) => void;
    const startWorkspaceTrial = vi.fn(
      () =>
        new Promise<WorkspaceSubscriptionSummary>((resolve) => {
          resolveTrial = resolve;
        }),
    );
    let resolvePrefs!: (value: {
      workspace_id: string;
      preferences: Record<string, string>;
      auto_archive_prompt: boolean;
    }) => void;
    const getNotificationPreferences = vi.fn(
      () =>
        new Promise<{
          workspace_id: string;
          preferences: Record<string, string>;
          auto_archive_prompt: boolean;
        }>((resolve) => {
          resolvePrefs = resolve;
        }),
    );
    installDefaultApi({
      startWorkspaceTrial,
      getNotificationPreferences:
        getNotificationPreferences as unknown as ApiClient["getNotificationPreferences"],
    });
    qc.setQueryData(workspaceSubscriptionKeys.summary("ws-b"), ELIGIBLE_SUMMARY);

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <WorkspaceTrialNotices />
        <AutoArchivePromptDialog wsId="ws-b" active />
      </QueryClientProvider>,
    );

    // Billing resolved first: LaunchOfferDialog opens.
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Introducing Multica plans",
    );

    // User clicks "Start Business trial"; request remains in flight.
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Start Business trial" }));
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(startWorkspaceTrial).toHaveBeenCalledTimes(1);

    // AutoArchivePromptDialog becomes ready while the trial request is pending:
    // LaunchOfferDialog must yield so at most one dialog is open.
    await act(async () => {
      resolvePrefs({
        workspace_id: "ws-b",
        preferences: {},
        auto_archive_prompt: true,
      });
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Archive notifications once you've handled them",
    );

    // The in-flight mutation still finishes cleanly while hidden.
    await act(async () => {
      resolveTrial({
        ...ELIGIBLE_SUMMARY,
        availableActions: { startTrial: false },
      } as unknown as WorkspaceSubscriptionSummary);
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(openDialogCount()).toBe(1);

    // Once AutoArchivePromptDialog closes, LaunchOfferDialog stays closed because the trial succeeded.
    await dismissAutoArchivePrompt();
    expect(openDialogCount()).toBe(0);
  });

  it("yields during an in-flight trial start when AutoArchivePromptDialog opens, and reopens to retry on failure", async () => {
    const qc = makeQueryClient();
    h.workspace = { id: "ws-b", name: "Beta Co", slug: "beta" };
    let rejectTrial!: (err: Error) => void;
    const startWorkspaceTrial = vi
      .fn()
      .mockImplementationOnce(
        () =>
          new Promise<WorkspaceSubscriptionSummary>((_, reject) => {
            rejectTrial = reject;
          }),
      )
      .mockResolvedValueOnce({
        ...ELIGIBLE_SUMMARY,
        availableActions: { startTrial: false },
      } as unknown as WorkspaceSubscriptionSummary);
    let resolvePrefs!: (value: {
      workspace_id: string;
      preferences: Record<string, string>;
      auto_archive_prompt: boolean;
    }) => void;
    const getNotificationPreferences = vi.fn(
      () =>
        new Promise<{
          workspace_id: string;
          preferences: Record<string, string>;
          auto_archive_prompt: boolean;
        }>((resolve) => {
          resolvePrefs = resolve;
        }),
    );
    installDefaultApi({
      startWorkspaceTrial,
      getNotificationPreferences:
        getNotificationPreferences as unknown as ApiClient["getNotificationPreferences"],
    });
    qc.setQueryData(workspaceSubscriptionKeys.summary("ws-b"), ELIGIBLE_SUMMARY);

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <WorkspaceTrialNotices />
        <AutoArchivePromptDialog wsId="ws-b" active />
      </QueryClientProvider>,
    );

    expect(openDialogCount()).toBe(1);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Start Business trial" }));
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(startWorkspaceTrial).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolvePrefs({
        workspace_id: "ws-b",
        preferences: {},
        auto_archive_prompt: true,
      });
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Archive notifications once you've handled them",
    );

    // First trial start fails while AutoArchivePromptDialog holds the screen.
    await act(async () => {
      rejectTrial(new Error("network"));
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(openDialogCount()).toBe(1);

    // Closing AutoArchivePromptDialog brings LaunchOfferDialog back so the user can retry.
    await dismissAutoArchivePrompt();
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Introducing Multica plans",
    );

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Start Business trial" }));
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(startWorkspaceTrial).toHaveBeenCalledTimes(2);
    expect(openDialogCount()).toBe(0);
  });

  it("does not report launch-offer shown prematurely under reduced motion when returning to cached workspace B", async () => {
    h.reducedMotion = true;
    const qc = makeQueryClient();
    const listIssues = vi.fn(({ workspace_id }: { workspace_id: string }) =>
      Promise.resolve({ issues: [], total: workspace_id === "ws-b" ? 3 : 0 }),
    );
    installDefaultApi({ listIssues: listIssues as unknown as ApiClient["listIssues"] });
    h.saveQuestionnaire.mockImplementation(async () => {
      h.auth.setState({
        user: {
          ...USER_NEEDS_SOURCE,
          onboarding_questionnaire: { source: [], source_skipped: true },
        } as unknown as User,
      });
    });

    // Pre-populate B's cache, simulating returning to B while the survey is unanswered.
    qc.setQueryData(workspaceSubscriptionKeys.summary("ws-b"), ELIGIBLE_SUMMARY);
    qc.setQueryData(["issues", "ws-b", "agent-done-count"], 3);

    h.workspace = { id: "ws-b", name: "Beta Co", slug: "beta" };
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <WorkspaceTrialNotices />
        <SourceBackfillModal />
      </QueryClientProvider>,
    );

    // Survey opens immediately under reduced motion; LaunchOfferDialog must neither open nor track shown.
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "How did you hear about Multica?",
    );
    expect(
      h.captureLaunchOfferAction.mock.calls.filter(
        ([event]) => event?.workspaceId === "ws-b" && event?.action === "shown",
      ),
    ).toHaveLength(0);

    // After closing the survey, LaunchOfferDialog opens once and reports shown once.
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Skip" }));
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(openDialogCount()).toBe(1);
    expect(screen.getByRole("dialog")).toHaveTextContent(
      "Introducing Multica plans",
    );
    expect(
      h.captureLaunchOfferAction.mock.calls.filter(
        ([event]) => event?.workspaceId === "ws-b" && event?.action === "shown",
      ),
    ).toHaveLength(1);
  });
});
