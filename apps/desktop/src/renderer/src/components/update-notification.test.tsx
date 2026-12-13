import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import { RESOURCES } from "@multica/views/locales";
import type {
  UpdatePromptState,
  UpdaterDownloadState,
} from "../../../shared/updater-types";

const mocks = vi.hoisted(() => ({
  installUpdate: vi.fn(),
  openExternal: vi.fn(),
  getDownloadState: vi.fn<() => Promise<UpdaterDownloadState>>(),
  getPromptState: vi.fn<() => Promise<UpdatePromptState>>(),
  dismissPrompt: vi.fn<(version: string) => Promise<void>>(),
  reducedMotion: false,
  isCompact: false,
  quietMoment: true,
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

vi.mock("@multica/views/common/quiet-moment", () => ({
  isQuietMoment: () => mocks.quietMoment,
}));

import {
  UPDATE_PROMPT_RETRY_MS,
  UPDATE_PROMPT_SETTLE_MS,
  UpdateNotification,
} from "./update-notification";

function renderWithLocale(locale: "en" | "zh-Hans" = "en") {
  return render(
    <I18nProvider locale={locale} resources={RESOURCES}>
      <TooltipProvider>
        <UpdateNotification />
      </TooltipProvider>
    </I18nProvider>,
  );
}

/**
 * Mounts with the mocked `getPromptState` hydration and returns the rail
 * trigger once it can be clicked. Base UI's PopoverTrigger first renders with
 * a placeholder floating context and only picks up the real one in a
 * re-render driven by its store subscription, which React runs as a passive
 * effect. `findByRole` can resolve between that commit and its passive
 * effects on a loaded runner, and a click there never reaches `onOpenChange`.
 * Awaiting the hydration inside `act` flushes the render and its effects first.
 */
async function renderHydrated() {
  await act(async () => {
    renderWithLocale();
  });
  return screen.getByRole("button", { name: "Update ready" });
}

type PromptStateListener = (state: UpdatePromptState) => void;

describe("UpdateNotification", () => {
  let promptStateListener: PromptStateListener;

  beforeEach(() => {
    vi.useFakeTimers();
    mocks.installUpdate.mockReset().mockResolvedValue(undefined);
    mocks.openExternal.mockReset().mockResolvedValue(undefined);
    mocks.getDownloadState.mockReset().mockResolvedValue({ status: "idle" });
    mocks.getPromptState
      .mockReset()
      .mockResolvedValue({ version: null, shouldAutoOpen: false });
    mocks.dismissPrompt.mockReset().mockResolvedValue(undefined);
    mocks.reducedMotion = true;
    mocks.isCompact = false;
    mocks.quietMoment = true;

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

  it("auto-opens anchored to the rail after a quiet settle, then folds into the rail green dot on Later", async () => {
    renderWithLocale();
    expect(screen.queryByRole("button", { name: "Update ready" })).toBeNull();

    act(() =>
      promptStateListener({ version: "0.4.27", shouldAutoOpen: true }),
    );

    const trigger = screen.getByRole("button", { name: "Update ready" });
    expect(trigger).toHaveAttribute("data-slot", "update-notification-trigger");
    expect(
      trigger.querySelector('[data-slot="update-ready-dot"]'),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Restart now" })).toBeNull();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });

    const changelogButton = screen.getByRole("button", { name: "See changelog" });
    const laterButton = screen.getByRole("button", { name: "Later" });
    const restartButton = screen.getByRole("button", { name: "Restart now" });
    expect(changelogButton).toHaveAttribute("data-slot", "button");
    expect(laterButton).toHaveAttribute("data-slot", "button");
    expect(restartButton).toHaveAttribute("data-slot", "button");

    fireEvent.click(changelogButton);
    expect(mocks.openExternal).toHaveBeenCalledWith(
      "https://multica.ai/changelog#release-0-4-27",
    );

    laterButton.focus();
    fireEvent.click(laterButton);
    expect(mocks.dismissPrompt).toHaveBeenCalledExactlyOnceWith("0.4.27");
    expect(screen.queryByRole("button", { name: "Restart now" })).toBeNull();
    expect(
      screen.getByRole("button", { name: "Update ready" }),
    ).toBeInTheDocument();
    // Auto-opened prompt must not yank focus back onto the rail trigger on close.
    expect(document.activeElement).not.toBe(trigger);

    // Manually clicking the rail icon re-opens without dismissing again on close.
    fireEvent.click(trigger);
    expect(
      screen.getByRole("button", { name: "Restart now" }),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Restart now" }));
    expect(mocks.installUpdate).toHaveBeenCalledOnce();
  });

  it("waits while busy and retries until a quiet moment before auto-opening", async () => {
    mocks.quietMoment = false;
    renderWithLocale();

    act(() =>
      promptStateListener({ version: "0.14.3", shouldAutoOpen: true }),
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(screen.queryByRole("button", { name: "Restart now" })).toBeNull();

    mocks.quietMoment = true;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_RETRY_MS);
    });
    expect(
      screen.getByRole("button", { name: "Restart now" }),
    ).toBeInTheDocument();
  });

  it("stays silent in the rail when hydrated with shouldAutoOpen=false until clicked", async () => {
    vi.useRealTimers();
    mocks.getPromptState.mockResolvedValue({
      version: "0.14.2",
      shouldAutoOpen: false,
    });
    const trigger = await renderHydrated();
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

  it("closes an auto-opened popover when another window dismisses the prompt", async () => {
    renderWithLocale();

    act(() =>
      promptStateListener({ version: "0.14.3", shouldAutoOpen: true }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      screen.getByRole("button", { name: "Restart now" }),
    ).toBeInTheDocument();

    act(() =>
      promptStateListener({ version: "0.14.3", shouldAutoOpen: false }),
    );
    expect(screen.queryByRole("button", { name: "Restart now" })).toBeNull();
    expect(
      screen.getByRole("button", { name: "Update ready" }),
    ).toBeInTheDocument();
  });

  it("renders a compact floating fallback card when AppRail is hidden below md", async () => {
    mocks.isCompact = true;
    renderWithLocale();

    act(() =>
      promptStateListener({ version: "0.14.3", shouldAutoOpen: true }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });

    const compactCard = document.querySelector(
      '[data-slot="update-notification-compact"]',
    );
    expect(compactCard).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Restart now" }),
    ).toBeInTheDocument();

    fireEvent.keyDown(document, { key: "Escape" });
    expect(mocks.dismissPrompt).toHaveBeenCalledExactlyOnceWith("0.14.3");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
    expect(
      document.querySelector('[data-slot="update-notification-compact"]'),
    ).toBeNull();
  });

  it("renders localized Chinese copy when the locale is zh-Hans", async () => {
    renderWithLocale("zh-Hans");
    act(() =>
      promptStateListener({ version: "0.4.27", shouldAutoOpen: true }),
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

  it("closes an auto-opened popover on Escape without moving focus to the rail trigger", async () => {
    renderWithLocale();
    act(() =>
      promptStateListener({ version: "0.4.27", shouldAutoOpen: true }),
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(UPDATE_PROMPT_SETTLE_MS);
    });
    expect(
      screen.getByRole("button", { name: "Restart now" }),
    ).toBeInTheDocument();

    const trigger = screen.getByRole("button", { name: "Update ready" });
    fireEvent.keyDown(document, { key: "Escape" });

    expect(mocks.dismissPrompt).toHaveBeenCalledExactlyOnceWith("0.4.27");
    expect(screen.queryByRole("button", { name: "Restart now" })).toBeNull();
    expect(trigger).toBeInTheDocument();
    expect(document.activeElement).not.toBe(trigger);
  });

  it("syncs dismissal when clicking Later from a manually opened secondary window", async () => {
    vi.useRealTimers();
    mocks.getPromptState.mockResolvedValue({
      version: "0.14.3",
      shouldAutoOpen: false,
    });
    const trigger = await renderHydrated();
    fireEvent.click(trigger);
    fireEvent.click(await screen.findByRole("button", { name: "Later" }));

    expect(mocks.dismissPrompt).toHaveBeenCalledExactlyOnceWith("0.14.3");
  });
});
