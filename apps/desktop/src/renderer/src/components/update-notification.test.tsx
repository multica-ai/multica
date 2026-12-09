import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import { RESOURCES } from "@multica/views/locales";
import type { UpdaterDownloadState } from "../../../shared/updater-types";

const mocks = vi.hoisted(() => ({
  installUpdate: vi.fn(),
  openExternal: vi.fn(),
  getDownloadState: vi.fn<() => Promise<UpdaterDownloadState>>(),
  reducedMotion: false,
}));

vi.mock("@multica/core/appearance", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/appearance")>();
  return {
    ...actual,
    useReducedMotion: () => mocks.reducedMotion,
  };
});

import { UpdateNotification } from "./update-notification";

function renderWithLocale(locale: "en" | "zh-Hans" = "en") {
  return render(
    <I18nProvider locale={locale} resources={RESOURCES}>
      <TooltipProvider>
        <UpdateNotification />
      </TooltipProvider>
    </I18nProvider>,
  );
}

type UpdateDownloadedListener = (info: {
  version: string;
  releaseNotes?: string;
}) => void;

describe("UpdateNotification", () => {
  let updateDownloaded: UpdateDownloadedListener;

  beforeEach(() => {
    mocks.installUpdate.mockReset().mockResolvedValue(undefined);
    mocks.openExternal.mockReset().mockResolvedValue(undefined);
    mocks.getDownloadState.mockReset().mockResolvedValue({ status: "idle" });
    mocks.reducedMotion = false;

    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: { openExternal: mocks.openExternal },
    });
    Object.defineProperty(window, "updater", {
      configurable: true,
      value: {
        getDownloadState: mocks.getDownloadState,
        onUpdateDownloaded: (listener: UpdateDownloadedListener) => {
          updateDownloaded = listener;
          return vi.fn();
        },
        installUpdate: mocks.installUpdate,
      },
    });
  });

  it("stays silent in the rail with a green dot until clicked, then opens the changelog and install actions", async () => {
    renderWithLocale();
    expect(screen.queryByRole("button", { name: "Update ready" })).toBeNull();

    act(() => updateDownloaded({ version: "0.4.27" }));

    const trigger = screen.getByRole("button", { name: "Update ready" });
    expect(trigger).toHaveAttribute("data-slot", "update-notification-trigger");
    expect(trigger.querySelector('[data-slot="update-ready-dot"]')).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Restart now" })).toBeNull();

    fireEvent.click(trigger);

    const changelogButton = await screen.findByRole("button", { name: "See changelog" });
    const restartButton = screen.getByRole("button", { name: "Restart now" });
    expect(changelogButton).toHaveAttribute("data-slot", "button");
    expect(restartButton).toHaveAttribute("data-slot", "button");
    expect(screen.queryByRole("button", { name: "Later" })).toBeNull();

    fireEvent.click(changelogButton);
    expect(mocks.openExternal).toHaveBeenCalledWith(
      "https://multica.ai/changelog#release-0-4-27",
    );

    fireEvent.click(restartButton);
    expect(mocks.installUpdate).toHaveBeenCalledOnce();
  });

  it("hydrates from getDownloadState when an update finished downloading before the rail mounted", async () => {
    mocks.getDownloadState.mockResolvedValue({ status: "downloaded", version: "0.14.2" });
    renderWithLocale();

    const trigger = await screen.findByRole("button", { name: "Update ready" });
    fireEvent.click(trigger);

    expect(
      await screen.findByText("v0.14.2 will be applied on next launch."),
    ).toBeInTheDocument();
  });

  it("renders localized Chinese copy when the locale is zh-Hans", async () => {
    renderWithLocale("zh-Hans");
    act(() => updateDownloaded({ version: "0.4.27" }));

    const trigger = screen.getByRole("button", { name: "更新已就绪" });
    fireEvent.click(trigger);

    expect(await screen.findByText("更新已就绪")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "查看更新日志" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "立即重启" })).toBeInTheDocument();
  });

  it("closes the popover on Escape while keeping the rail entry available", async () => {
    mocks.reducedMotion = true;
    renderWithLocale();
    act(() => updateDownloaded({ version: "0.4.27" }));

    const trigger = screen.getByRole("button", { name: "Update ready" });
    fireEvent.click(trigger);
    expect(await screen.findByRole("button", { name: "Restart now" })).toBeInTheDocument();

    fireEvent.keyDown(document, { key: "Escape" });

    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "Restart now" })).toBeNull();
    });
    expect(screen.getByRole("button", { name: "Update ready" })).toBeInTheDocument();
  });
});
