import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { StoreApi, UseBoundStore } from "zustand";
import { I18nProvider } from "@multica/core/i18n/react";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import { QUIET_TYPING_WINDOW_MS } from "@multica/views/common/quiet-moment";
import { RESOURCES } from "@multica/views/locales";
import type {
  UpdatePromptState,
  UpdaterDownloadState,
} from "../../../shared/updater-types";

type MockChatState = { isOpen: boolean; floatingChatEnabled: boolean };

const chatStore = vi.hoisted(() => ({
  current: null as unknown as UseBoundStore<StoreApi<MockChatState>>,
}));

vi.mock("@multica/core/chat", async () => {
  const { create: createStore } = await import("zustand");
  const store = createStore<MockChatState>(() => ({
    isOpen: false,
    floatingChatEnabled: true,
  }));
  chatStore.current = store;
  return { useChatStore: store };
});

const mocks = vi.hoisted(() => ({
  installUpdate: vi.fn(),
  openExternal: vi.fn(),
  getDownloadState: vi.fn<() => Promise<UpdaterDownloadState>>(),
  getPromptState: vi.fn<() => Promise<UpdatePromptState>>(),
  markPromptShown: vi.fn<(version: string) => Promise<void>>(),
  dismissPrompt: vi.fn<(version: string) => Promise<void>>(),
  reducedMotion: false,
  isCompact: false,
  quietMomentOverride: null as boolean | null,
  pathname: "/acme/issues",
  guest: false,
}));

vi.mock("@multica/core/appearance", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/appearance")>();
  return {
    ...actual,
    useReducedMotion: () => mocks.reducedMotion,
  };
});

vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsCompact: () => mocks.isCompact,
  useIsMobile: () => mocks.isCompact,
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", slug: "acme" }),
  useWorkspacePaths: () => ({
    chat: () => "/acme/chat",
  }),
}));

vi.mock("@multica/core/permissions", () => ({
  useIsGuest: () => mocks.guest,
}));

vi.mock("@multica/views/navigation", () => ({
  useNavigation: () => ({ pathname: mocks.pathname }),
}));

vi.mock("@multica/views/common/quiet-moment", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/views/common/quiet-moment")>();
  const effectiveQuiet = () =>
    mocks.quietMomentOverride !== null
      ? mocks.quietMomentOverride
      : actual.isQuietMoment();
  return {
    ...actual,
    isQuietMoment: effectiveQuiet,
    createQuietTypingTracker: (onActivity?: () => void) => {
      const inner = actual.createQuietTypingTracker(onActivity);
      return {
        ...inner,
        isQuiet: (windowMs?: number) =>
          effectiveQuiet() && inner.msUntilQuiet(windowMs) === 0,
      };
    },
  };
});

import {
  UPDATE_PROMPT_RETRY_MS,
  UPDATE_PROMPT_SETTLE_MS,
  UpdatePromptCornerCard,
  UpdatePromptProvider,
  UpdateRailEntry,
} from "./update-notification";

function UpdateFlowTree({
  locale = "en",
  extra,
  variant,
}: {
  locale?: "en" | "zh-Hans";
  extra?: React.ReactNode;
  variant?: React.ComponentProps<typeof UpdateRailEntry>["variant"];
}) {
  return (
    <I18nProvider locale={locale} resources={RESOURCES}>
      <TooltipProvider>
        <UpdatePromptProvider>
          <div data-testid="canvas-whitespace">Canvas whitespace</div>
          <div data-slot="chat-bar">
            <button type="button" data-chat-anchor="new">
              Ask Multica
            </button>
          </div>
          <div data-testid="rail-slot">
            <UpdateRailEntry variant={variant} />
          </div>
          <div data-testid="canvas-slot">
            <UpdatePromptCornerCard />
          </div>
          {extra}
        </UpdatePromptProvider>
      </TooltipProvider>
    </I18nProvider>
  );
}

function renderUpdateFlow(locale: "en" | "zh-Hans" = "en", extra?: React.ReactNode) {
  return render(<UpdateFlowTree locale={locale} extra={extra} />);
}

async function renderHydratedDeferred(
  variant?: React.ComponentProps<typeof UpdateRailEntry>["variant"],
) {
  await act(async () => {
    render(<UpdateFlowTree variant={variant} />);
  });
  return screen.getByRole("button", { name: "Update ready" });
}

type PromptStateListener = (state: UpdatePromptState) => void;

describe("UpdateNotification (two-stage bottom-right -> AppRail)", () => {
  let promptStateListener: PromptStateListener;

  beforeEach(() => {
    vi.useFakeTimers();
    mocks.installUpdate.mockReset().mockResolvedValue(undefined);
    mocks.openExternal.mockReset().mockResolvedValue(undefined);
    mocks.getDownloadState.mockReset().mockResolvedValue({ status: "idle" });
    mocks.getPromptState
      .mockReset()
      .mockResolvedValue({ version: null, shouldAutoOpen: false, dismissed: false });
    mocks.markPromptShown.mockReset().mockResolvedValue(undefined);
    mocks.dismissPrompt.mockReset().mockResolvedValue(undefined);
    mocks.reducedMotion = true;
    mocks.isCompact = false;
    mocks.quietMomentOverride = null;
    mocks.pathname = "/acme/issues";
    mocks.guest = false;

    useSessionPromptStore.setState({
      prompted: false,
      deckDealt: false,
      surveyPending: false,
      activeDialogs: [],
      updatePending: false,
      corner: null,
    });
    chatStore.current.setState({
      isOpen: false,
      floatingChatEnabled: true,
    });

    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: { openExternal: mocks.openExternal },
    });
    Object.defineProperty(window, "updater", {
      configurable: true,
      value: {
        getDownloadState: mocks.getDownloadState,
        getPromptState: mocks.getPromptState,
        onPromptState: (listener: PromptStateListener) => {
          promptStateListener = listener;
          return vi.fn();
        },
        markPromptShown: mocks.markPromptShown,
        dismissPrompt: mocks.dismissPrompt,
        onUpdateDownloaded: () => vi.fn(),
        installUpdate: mocks.installUpdate,
      },
    });
  });

  afterEach(() => {
    vi.clearAllTimers();
    vi.useRealTimers();
  });

  it("opens in the bottom-right corner with AppRail clean during Stage 1, reports markPromptShown, folds into AppRail on Later, and recalls beside the rail", async () => {
    renderUpdateFlow();
    expect(screen.queryByRole("button", { name: "Update ready" })).toBeNull();
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeNull();

    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );

    // Stage 1: AppRail stays clean (zero duplicate cue) and updatePending blocks lower-priority cards.
    expect(screen.queryByRole("button", { name: "Update ready" })).toBeNull();
    expect(useSessionPromptStore.getState().updatePending).toBe(true);
    expect(useSessionPromptStore.getState().claimCorner("trial")).toBe(false);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });

    const cornerCard = document.querySelector(
      '[data-slot="update-notification-corner"]',
    );
    expect(cornerCard).toBeInTheDocument();
    expect(cornerCard).toHaveClass("above-chat-launcher");
    expect(screen.queryByRole("button", { name: "Update ready" })).toBeNull();
    expect(mocks.markPromptShown).toHaveBeenCalledExactlyOnceWith("0.18.2");
    expect(useSessionPromptStore.getState().corner).toBe("update");
    // System update prompt must NOT spend the marketing session prompt budget.
    expect(useSessionPromptStore.getState().prompted).toBe(false);

    const changelogButton = screen.getByRole("button", { name: "See changelog" });
    const laterButton = screen.getByRole("button", { name: "Later" });
    const restartButton = screen.getByRole("button", { name: "Restart now" });
    expect(changelogButton).toHaveAttribute("data-slot", "button");
    expect(laterButton).toHaveAttribute("data-slot", "button");
    expect(restartButton).toHaveAttribute("data-slot", "button");

    fireEvent.click(changelogButton);
    expect(mocks.openExternal).toHaveBeenCalledWith(
      "https://multica.ai/changelog#release-0-18-2",
    );

    // Deferring closes Stage 1; corner + updatePending release after exit completes.
    fireEvent.click(laterButton);
    expect(mocks.dismissPrompt).toHaveBeenCalledExactlyOnceWith("0.18.2");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
    expect(useSessionPromptStore.getState().corner).toBeNull();
    expect(useSessionPromptStore.getState().updatePending).toBe(false);
    expect(useSessionPromptStore.getState().claimCorner("trial")).toBe(true);
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeNull();

    const railTrigger = screen.getByRole("button", { name: "Update ready" });
    expect(railTrigger).toHaveAttribute(
      "data-slot",
      "update-notification-trigger",
    );
    expect(
      railTrigger.querySelector('[data-slot="update-ready-dot"]'),
    ).toBeInTheDocument();

    // Stage 3: clicking the rail icon opens the local popover beside the rail.
    fireEvent.click(railTrigger);
    expect(
      document.querySelector('[data-slot="update-notification"]'),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Restart now" }));
    expect(mocks.installUpdate).toHaveBeenCalledOnce();
  });

  it("holds the corner until the exit animation completes so a queued card never overlaps mid-exit", async () => {
    mocks.reducedMotion = false;
    renderUpdateFlow();

    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(useSessionPromptStore.getState().corner).toBe("update");

    fireEvent.click(screen.getByRole("button", { name: "Later" }));

    // While exit animation is in flight (e.g. at 66ms), corner must remain held.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(66);
    });
    expect(useSessionPromptStore.getState().corner).toBe("update");
    expect(useSessionPromptStore.getState().updatePending).toBe(true);
    expect(useSessionPromptStore.getState().claimCorner("trial")).toBe(false);

    // Once the exit finishes, corner and updatePending release cleanly.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(150);
    });
    expect(useSessionPromptStore.getState().corner).toBeNull();
    expect(useSessionPromptStore.getState().updatePending).toBe(false);
    expect(useSessionPromptStore.getState().claimCorner("trial")).toBe(true);
  });

  it("dismisses Stage 1 on outside whitespace click on wide windows while ignoring chat-bar triggers and compact windows", async () => {
    renderUpdateFlow();
    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeInTheDocument();

    // Clicking the chat bar trigger (temporary Floating Chat yield) must NOT dismiss Stage 1.
    fireEvent.pointerDown(screen.getByRole("button", { name: "Ask Multica" }), {
      button: 0,
      pointerType: "mouse",
    });
    expect(mocks.dismissPrompt).not.toHaveBeenCalled();

    // Clicking canvas whitespace on wide window dismisses Stage 1 and folds into AppRail.
    fireEvent.pointerDown(screen.getByTestId("canvas-whitespace"), {
      button: 0,
      pointerType: "mouse",
    });
    expect(mocks.dismissPrompt).toHaveBeenCalledExactlyOnceWith("0.18.2");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeNull();
    expect(
      screen.getByRole("button", { name: "Update ready" }),
    ).toBeInTheDocument();
  });

  it("does not dismiss Stage 1 on outside click in compact mode", async () => {
    mocks.isCompact = true;
    renderUpdateFlow();
    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });

    fireEvent.pointerDown(screen.getByTestId("canvas-whitespace"), {
      button: 0,
      pointerType: "mouse",
    });
    expect(mocks.dismissPrompt).not.toHaveBeenCalled();
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeInTheDocument();
  });

  it("defers Stage 1 on Escape and moves to AppRail", async () => {
    renderUpdateFlow();
    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeInTheDocument();

    fireEvent.keyDown(document, { key: "Escape" });

    expect(mocks.dismissPrompt).toHaveBeenCalledExactlyOnceWith("0.18.2");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
    expect(useSessionPromptStore.getState().corner).toBeNull();
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeNull();
    expect(
      screen.getByRole("button", { name: "Update ready" }),
    ).toBeInTheDocument();
  });

  it("waits behind a real @multica/ui modal Dialog with custom data-slot, never defers on clicking inside it, and opens once closed", async () => {
    const view = renderUpdateFlow(
      "en",
      <Dialog open>
        <DialogContent data-slot="trial-ended">
          <DialogTitle>Trial ended</DialogTitle>
          <DialogDescription>Choose how to continue</DialogDescription>
          <button type="button">Continue with Free</button>
        </DialogContent>
      </Dialog>,
    );

    const freeButton = screen.getByRole("button", { name: "Continue with Free" });
    freeButton.focus();

    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeNull();
    expect(mocks.markPromptShown).not.toHaveBeenCalled();

    // Interacting with the business modal must not mark the update deferred.
    fireEvent.pointerDown(freeButton, { button: 0, pointerType: "mouse" });
    fireEvent.click(freeButton);
    expect(mocks.dismissPrompt).not.toHaveBeenCalled();

    // Close the real modal Dialog -> update card opens on next retry.
    view.rerender(
      <UpdateFlowTree
        extra={
          <Dialog open={false}>
            <DialogContent data-slot="trial-ended">
              <DialogTitle>Trial ended</DialogTitle>
              <DialogDescription>Choose how to continue</DialogDescription>
              <button type="button">Continue with Free</button>
            </DialogContent>
          </Dialog>
        }
      />,
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_RETRY_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeInTheDocument();
    expect(mocks.markPromptShown).toHaveBeenCalledExactlyOnceWith("0.18.2");
  });

  it("does not defer an already-open update card when the user clicks inside an overlaid business modal", async () => {
    const view = renderUpdateFlow();
    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeInTheDocument();

    // A business modal with a custom data-slot opens over the visible update card.
    view.rerender(
      <UpdateFlowTree
        extra={
          <Dialog open>
            <DialogContent data-slot="trial-ended">
              <DialogTitle>Trial ended</DialogTitle>
              <DialogDescription>Choose how to continue</DialogDescription>
              <button type="button">Continue with Free</button>
            </DialogContent>
          </Dialog>
        }
      />,
    );

    const freeButton = screen.getByRole("button", { name: "Continue with Free" });
    fireEvent.pointerDown(freeButton, { button: 0, pointerType: "mouse" });
    expect(mocks.dismissPrompt).not.toHaveBeenCalled();
  });

  it("reports markPromptShown for the new version when an already-open card upgrades in place", async () => {
    renderUpdateFlow();
    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(mocks.markPromptShown).toHaveBeenCalledExactlyOnceWith("0.18.2");

    // While 0.18.2 is still visible on screen, 0.18.3 finishes downloading.
    act(() =>
      promptStateListener({
        version: "0.18.3",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    expect(
      screen.getByText("v0.18.3 will be applied on next launch."),
    ).toBeInTheDocument();
    expect(mocks.markPromptShown).toHaveBeenNthCalledWith(2, "0.18.3");
  });

  it("coordinates with other bottom-right corner cards and claims immediately when the corner frees up", async () => {
    useSessionPromptStore.setState({ corner: "whats-new" });
    renderUpdateFlow();

    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeNull();
    expect(useSessionPromptStore.getState().corner).toBe("whats-new");

    act(() => {
      useSessionPromptStore.getState().releaseCorner("whats-new");
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(useSessionPromptStore.getState().corner).toBe("update");
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeInTheDocument();
  });

  it("yields to an open Floating Chat window and restores both when chat closes and when navigating onto the full-page /chat route", async () => {
    const view = renderUpdateFlow();
    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeInTheDocument();

    // Opening floating chat hides the corner card while keeping corner claimed and undismissed.
    act(() => {
      chatStore.current.setState({ isOpen: true });
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeNull();
    expect(useSessionPromptStore.getState().corner).toBe("update");
    expect(mocks.dismissPrompt).not.toHaveBeenCalled();

    // Pressing Escape while floating chat is open must not dismiss the hidden update card.
    fireEvent.keyDown(document, { key: "Escape" });
    expect(mocks.dismissPrompt).not.toHaveBeenCalled();

    // Navigating to full-page /chat suppresses FloatingChat even while chatStore.isOpen stays true:
    // the update card must immediately restore instead of staying invisibly hidden.
    mocks.pathname = "/acme/chat";
    view.rerender(<UpdateFlowTree />);
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeInTheDocument();
  });

  it("opens Stage 1 on the /chat route even when chatStore.isOpen was previously true", async () => {
    chatStore.current.setState({ isOpen: true, floatingChatEnabled: true });
    mocks.pathname = "/acme/chat";
    renderUpdateFlow();

    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeInTheDocument();
  });

  it("waits while busy or typing and retries until quiet before opening", async () => {
    mocks.quietMomentOverride = false;
    renderUpdateFlow();

    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeNull();

    mocks.quietMomentOverride = true;
    fireEvent.keyDown(window, { key: "a" });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeNull();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(QUIET_TYPING_WINDOW_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeInTheDocument();
  });

  it("retries after UPDATE_PROMPT_RETRY_MS when blocked by an active survey", async () => {
    useSessionPromptStore.setState({ surveyPending: true });
    renderUpdateFlow();
    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeNull();

    act(() => {
      useSessionPromptStore.setState({ surveyPending: false });
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_RETRY_MS);
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeInTheDocument();
  });

  it("stays silent in a secondary window during Stage 1 and reveals AppRail once dismissed", () => {
    renderUpdateFlow();

    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: false,
        dismissed: false,
      }),
    );
    expect(screen.queryByRole("button", { name: "Update ready" })).toBeNull();
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeNull();

    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: false,
        dismissed: true,
      }),
    );
    expect(
      screen.getByRole("button", { name: "Update ready" }),
    ).toBeInTheDocument();
  });

  it("re-arms Stage 1 and hides the AppRail icon when a newer version downloads", async () => {
    renderUpdateFlow();

    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: false,
        dismissed: true,
      }),
    );
    expect(
      screen.getByRole("button", { name: "Update ready" }),
    ).toBeInTheDocument();

    act(() =>
      promptStateListener({
        version: "0.18.3",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
    expect(screen.queryByRole("button", { name: "Update ready" })).toBeNull();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      screen.getByText("v0.18.3 will be applied on next launch."),
    ).toBeInTheDocument();
  });

  it("stays silent in the rail when hydrated as already dismissed until clicked", async () => {
    vi.useRealTimers();
    mocks.getPromptState.mockResolvedValue({
      version: "0.14.2",
      shouldAutoOpen: false,
      dismissed: true,
    });
    const trigger = await renderHydratedDeferred();
    expect(screen.queryByRole("button", { name: "Restart now" })).toBeNull();

    fireEvent.click(trigger);
    expect(
      await screen.findByText("v0.14.2 will be applied on next launch."),
    ).toBeInTheDocument();

    fireEvent.keyDown(document, { key: "Escape" });
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "Restart now" })).toBeNull();
    });
    expect(mocks.dismissPrompt).not.toHaveBeenCalled();
    expect(
      screen.getByRole("button", { name: "Update ready" }),
    ).toBeInTheDocument();
  });

  it("renders a labelled full-width row in the expanded Multica 1.0 sidebar and opens the same prompt", async () => {
    vi.useRealTimers();
    mocks.getPromptState.mockResolvedValue({
      version: "0.14.2",
      shouldAutoOpen: false,
      dismissed: true,
    });
    const trigger = await renderHydratedDeferred("v1-row");
    expect(trigger).toHaveTextContent("Update ready");
    expect(trigger).toHaveClass("w-full", "px-2");
    expect(trigger).not.toHaveClass("size-8");
    expect(trigger.closest('[data-slot="update-notification-entry"]')).not.toHaveClass(
      "justify-center",
    );
    const dot = trigger.querySelector('[data-slot="update-ready-dot"]');
    expect(dot).toHaveClass("size-1.5", "bg-success");
    expect(dot).not.toHaveClass("size-2");

    fireEvent.click(trigger);
    expect(
      await screen.findByText("v0.14.2 will be applied on next launch."),
    ).toBeInTheDocument();
  });

  it.each([
    ["shows the full label on focus and hover when it is cut off", 240, true],
    ["shows no tooltip when the label fits", 80, false],
  ])("row: %s, and still opens the prompt on click", async (_name, scrollWidth, shown) => {
    mocks.getPromptState.mockResolvedValue({
      version: "0.14.2",
      shouldAutoOpen: false,
      dismissed: true,
    });
    const trigger = await renderHydratedDeferred("v1-row");
    const label = trigger.querySelector<HTMLElement>('[data-slot="update-ready-label"]')!;
    // jsdom has no layout, so give the label the box a browser would.
    label.style.overflowX = "hidden";
    Object.defineProperties(label, {
      scrollWidth: { configurable: true, value: scrollWidth },
      clientWidth: { configurable: true, value: 120 },
    });
    const tooltip = () => document.querySelector('[data-slot="tooltip-content"]');
    const expectTooltip = () =>
      shown ? expect(tooltip()).toHaveTextContent("Update ready") : expect(tooltip()).toBeNull();

    fireEvent.keyDown(document.body, { key: "Tab" });
    act(() => trigger.focus());
    expectTooltip();
    act(() => trigger.blur());

    fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    expectTooltip();

    fireEvent.pointerDown(trigger, { pointerType: "mouse" });
    fireEvent.click(trigger);
    expect(screen.getByText("v0.14.2 will be applied on next launch.")).toBeInTheDocument();
  });

  it("uses the Multica 1.0 dot size on the collapsed rail and keeps the classic one", async () => {
    vi.useRealTimers();
    mocks.getPromptState.mockResolvedValue({
      version: "0.14.2",
      shouldAutoOpen: false,
      dismissed: true,
    });
    const v1 = await renderHydratedDeferred("v1-rail");
    expect(v1).toHaveClass("size-8");
    expect(v1).toHaveTextContent("");
    expect(v1.querySelector('[data-slot="update-ready-dot"]')).toHaveClass("size-1.5");
    cleanup();

    const classic = await renderHydratedDeferred();
    expect(classic).toHaveClass("size-8");
    expect(classic.querySelector('[data-slot="update-ready-dot"]')).toHaveClass("size-2");
  });

  it("drops above-chat-launcher clearance on the dedicated chat route", async () => {
    mocks.pathname = "/acme/chat";
    renderUpdateFlow();
    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    const cornerCard = document.querySelector(
      '[data-slot="update-notification-corner"]',
    );
    expect(cornerCard).toBeInTheDocument();
    expect(cornerCard).not.toHaveClass("above-chat-launcher");
    expect(cornerCard).toHaveClass("bottom-[var(--chat-launcher-inset)]");
  });

  it("renders localized Chinese copy when the locale is zh-Hans", async () => {
    renderUpdateFlow("zh-Hans");
    act(() =>
      promptStateListener({
        version: "0.18.2",
        shouldAutoOpen: true,
        dismissed: false,
      }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });

    expect(screen.getByText("更新已就绪")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "查看更新日志" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "稍后" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "立即重启" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "关闭" })).toBeInTheDocument();
  });
});
