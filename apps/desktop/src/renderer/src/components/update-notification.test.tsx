import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { RESOURCES } from "@multica/views/locales";

const mocks = vi.hoisted(() => ({
  installUpdate: vi.fn(),
  openExternal: vi.fn(),
  reducedMotion: false,
}));

vi.mock("@multica/core/appearance", () => ({
  useReducedMotion: () => mocks.reducedMotion,
}));

import { UpdateNotification } from "./update-notification";

function renderWithLocale(locale: "en" | "zh-Hans" = "en") {
  return render(
    <I18nProvider locale={locale} resources={RESOURCES}>
      <UpdateNotification />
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
    mocks.reducedMotion = false;

    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: { openExternal: mocks.openExternal },
    });
    Object.defineProperty(window, "updater", {
      configurable: true,
      value: {
        onUpdateDownloaded: (listener: UpdateDownloadedListener) => {
          updateDownloaded = listener;
          return vi.fn();
        },
        installUpdate: mocks.installUpdate,
      },
    });
  });

  it("opens the downloaded version's changelog from the update prompt", () => {
    renderWithLocale();
    act(() => updateDownloaded({ version: "0.4.27" }));

    expect(screen.queryByRole("button", { name: "Later" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "See changelog" }));

    expect(mocks.openExternal).toHaveBeenCalledWith(
      "https://multica.ai/changelog#release-0-4-27",
    );
  });

  it("still installs the update immediately from the primary action", () => {
    renderWithLocale();
    act(() => updateDownloaded({ version: "0.4.27" }));

    fireEvent.click(screen.getByRole("button", { name: "Restart now" }));

    expect(mocks.installUpdate).toHaveBeenCalledOnce();
  });

  it("renders localized Chinese copy when the locale is zh-Hans", () => {
    renderWithLocale("zh-Hans");
    act(() => updateDownloaded({ version: "0.4.27" }));

    expect(screen.getByText("更新已就绪")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "查看更新日志" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "立即重启" })).toBeInTheDocument();
  });

  it("uses @multica/ui Button for every action and anchors bottom-left away from toasts and chat", () => {
    renderWithLocale();
    act(() => updateDownloaded({ version: "0.4.27" }));

    const buttons = screen.getAllByRole("button");
    expect(buttons).toHaveLength(3);
    for (const button of buttons) {
      expect(button).toHaveAttribute("data-slot", "button");
    }

    const banner = document.querySelector('[data-slot="update-notification"]');
    expect(banner).toBeInTheDocument();
    expect(banner).toHaveClass("left-4", "md:left-16", "md:bottom-10");
    expect(banner).not.toHaveClass("right-4");
  });

  it("marks the banner inert while exiting and unmounts it on dismiss", async () => {
    renderWithLocale();
    act(() => updateDownloaded({ version: "0.4.27" }));

    const banner = document.querySelector<HTMLElement>(
      '[data-slot="update-notification"]',
    )!;
    expect(banner).not.toHaveAttribute("inert");

    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));

    expect(banner).toHaveAttribute("inert");
    await waitFor(() => {
      expect(
        document.querySelector('[data-slot="update-notification"]'),
      ).toBeNull();
    });
  });

  it("dismisses immediately under reduced motion", async () => {
    mocks.reducedMotion = true;
    renderWithLocale();
    act(() => updateDownloaded({ version: "0.4.27" }));

    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));

    await waitFor(() => {
      expect(
        document.querySelector('[data-slot="update-notification"]'),
      ).toBeNull();
    });
  });
});
