import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { StoreApi, UseBoundStore } from "zustand";
import { I18nProvider } from "@multica/core/i18n/react";
import { useSessionPromptStore } from "@multica/core/session-prompt";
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
  dismissPrompt: vi.fn<(version: string) => Promise<void>>(),
  reducedMotion: false,
  quietMoment: true,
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
  return {
    ...actual,
    isQuietMoment: () => mocks.quietMoment,
    createQuietTypingTracker: (onActivity?: () => void) => {
      const inner = actual.createQuietTypingTracker(onActivity);
      return {
        ...inner,
        isQuiet: (windowMs?: number) =>
          mocks.quietMoment && inner.msUntilQuiet(windowMs) === 0,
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

function renderUpdateFlow(locale: "en" | "zh-Hans" = "en") {
  return render(
    <I18nProvider locale={locale} resources={RESOURCES}>
      <TooltipProvider>
        <UpdatePromptProvider>
          <div data-testid="rail-slot">
            <UpdateRailEntry />
          </div>
          <div data-testid="canvas-slot">
            <UpdatePromptCornerCard />
          </div>
        </UpdatePromptProvider>
      </TooltipProvider>
    </I18nProvider>,
  );
}

/**
 * Mounts with the mocked `getPromptState` hydration and returns the rail
 * trigger once it can be clicked. Base UI's PopoverTrigger first renders with
 * a placeholder floating context and only picks up the real one in a
 * re-render driven by its store subscription, which React runs as a passive
 * effect.
 */
async function renderHydratedDeferred() {
  await act(async () => {
    renderUpdateFlow();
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
    mocks.dismissPrompt.mockReset().mockResolvedValue(undefined);
    mocks.reducedMotion = true;
    mocks.quietMoment = true;
    mocks.pathname = "/acme/issues";
    mocks.guest = false;

    useSessionPromptStore.setState({
      prompted: false,
      deckDealt: false,
      surveyPending: false,
      activeDialogs: [],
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

  it("opens in the bottom-right corner with AppRail clean during Stage 1, then folds into AppRail on Later and recalls beside the rail", async () => {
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

    // Stage 1: AppRail must stay clean (zero duplicate cue) before and during bottom-right prompt.
    expect(screen.queryByRole("button", { name: "Update ready" })).toBeNull();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });

    const cornerCard = document.querySelector(
      '[data-slot="update-notification-corner"]',
    );
    expect(cornerCard).toBeInTheDocument();
    expect(cornerCard).toHaveClass("above-chat-launcher");
    expect(screen.queryByRole("button", { name: "Update ready" })).toBeNull();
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

    // Deferring closes Stage 1, releases corner slot, and reveals Stage 2 AppRail icon.
    fireEvent.click(laterButton);
    expect(mocks.dismissPrompt).toHaveBeenCalledExactlyOnceWith("0.18.2");
    expect(useSessionPromptStore.getState().corner).toBeNull();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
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
    expect(useSessionPromptStore.getState().corner).toBeNull();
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

  it("yields to an open Floating Chat window without dismissing and restores once chat closes", async () => {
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

    // Closing floating chat restores the Stage 1 bottom-right card.
    act(() => {
      chatStore.current.setState({ isOpen: false });
    });
    expect(
      document.querySelector('[data-slot="update-notification-corner"]'),
    ).toBeInTheDocument();
  });

  it("waits while busy or typing and retries until quiet before opening", async () => {
    mocks.quietMoment = false;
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

    mocks.quietMoment = true;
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
