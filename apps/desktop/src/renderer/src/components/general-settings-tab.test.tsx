import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import enSettings from "@multica/views/locales/en/settings.json";
import zhSettings from "@multica/views/locales/zh-Hans/settings.json";
import type { LoginItemState } from "../../../shared/login-item";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

import { GeneralSettingsTab } from "./general-settings-tab";

function renderTab(locale: "en" | "zh-Hans" = "en") {
  return render(
    <I18nProvider
      locale={locale}
      resources={{
        en: { settings: enSettings },
        "zh-Hans": { settings: zhSettings },
      }}
    >
      <GeneralSettingsTab />
    </I18nProvider>,
  );
}

function stubDesktopAPI(initial: LoginItemState) {
  let foregroundListener: ((foreground: boolean) => void) | null = null;
  const getLoginItemSettings = vi.fn(async () => initial);
  const setLoginItemSettings = vi.fn(async (update) => ({
    ...initial,
    ...update,
    status: (update.openAtLogin ?? initial.openAtLogin) ? "enabled" : "disabled",
  }));
  const onWindowForegroundChanged = vi.fn(
    (cb: (foreground: boolean) => void) => {
      foregroundListener = cb;
      return () => {
        foregroundListener = null;
      };
    },
  );
  Object.defineProperty(window, "desktopAPI", {
    configurable: true,
    value: {
      getLoginItemSettings,
      setLoginItemSettings,
      onWindowForegroundChanged,
    },
  });
  return {
    getLoginItemSettings,
    setLoginItemSettings,
    emitForeground: (fg: boolean) => foregroundListener?.(fg),
  };
}

describe("GeneralSettingsTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("disables silent launch until launch at login is enabled and toggles both", async () => {
    const api = stubDesktopAPI({
      openAtLogin: false,
      openAsHidden: false,
      status: "disabled",
      supported: true,
      silentLaunchSupport: "tray",
    });

    renderTab("zh-Hans");
    const loginSwitch = await screen.findByRole("switch", {
      name: "开机自动启动",
    });
    const silentSwitch = screen.getByRole("switch", {
      name: "开机时静默启动",
    });

    expect(
      screen.getByText(
        '登录系统后自动打开桌面应用。进入应用后，仍按"守护进程"中的设置决定是否自动启动本地守护进程。',
      ),
    ).toBeInTheDocument();
    expect(loginSwitch).toHaveAttribute("aria-checked", "false");
    expect(silentSwitch).toHaveAttribute("aria-disabled", "true");

    fireEvent.click(loginSwitch);
    await waitFor(() => {
      expect(api.setLoginItemSettings).toHaveBeenCalledWith({
        openAtLogin: true,
      });
    });
    await waitFor(() => {
      expect(silentSwitch).not.toHaveAttribute("aria-disabled", "true");
    });

    fireEvent.click(silentSwitch);
    await waitFor(() => {
      expect(api.setLoginItemSettings).toHaveBeenCalledWith({
        openAsHidden: true,
      });
    });
  });

  it("shows Linux minimize fallback copy when tray is unavailable", async () => {
    stubDesktopAPI({
      openAtLogin: true,
      openAsHidden: false,
      status: "enabled",
      supported: true,
      silentLaunchSupport: "minimize",
    });

    renderTab("zh-Hans");
    expect(
      await screen.findByText(
        "当前桌面环境可能未提供系统托盘，开机启动时将自动最小化到任务栏。",
      ),
    ).toBeInTheDocument();
  });

  it.each([
    ["requires-approval", "请在系统设置的登录项中允许此应用在登录时打开。"],
    [
      "disabled-by-system",
      "开机自启动已在系统设置中关闭，请在此重新开启或在系统设置中恢复。",
    ],
    [
      "unmanaged-conflict",
      "检测到同名的手动启动配置，应用不会覆盖它。如需由应用管理，请先移除原有配置。",
    ],
    [
      "unavailable",
      "当前运行环境不支持设置开机自启动，请使用正式安装的桌面应用。",
    ],
  ] as const)("renders natural status notice for %s", async (status, copy) => {
    stubDesktopAPI({
      openAtLogin: status === "requires-approval" || status === "disabled-by-system",
      openAsHidden: false,
      status,
      supported: status !== "unavailable",
      silentLaunchSupport: "tray",
    });

    renderTab("zh-Hans");
    expect(await screen.findByText(copy)).toBeInTheDocument();
  });

  it("refreshes state when window returns to foreground", async () => {
    const api = stubDesktopAPI({
      openAtLogin: false,
      openAsHidden: false,
      status: "disabled",
      supported: true,
      silentLaunchSupport: "tray",
    });

    renderTab("en");
    await screen.findByRole("switch", { name: "Launch at login" });
    expect(api.getLoginItemSettings).toHaveBeenCalledTimes(1);

    await act(async () => {
      api.emitForeground(true);
    });
    expect(api.getLoginItemSettings).toHaveBeenCalledTimes(2);
  });

  it("falls back cleanly to unavailable notice when preload bridge is missing", async () => {
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {},
    });

    renderTab("en");
    expect(
      await screen.findByText(
        "Launch at login is unavailable in this environment. Install the packaged desktop app to use it.",
      ),
    ).toBeInTheDocument();
  });
});
