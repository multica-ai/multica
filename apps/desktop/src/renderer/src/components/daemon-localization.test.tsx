import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { RESOURCES } from "@multica/views/locales";
import type { DaemonStatus } from "../../../shared/daemon-types";
import { DaemonPanel } from "./daemon-panel";
import { DaemonSettingsTab } from "./daemon-settings-tab";

vi.mock("sonner", () => ({
  toast: { error: vi.fn(), success: vi.fn() },
}));

vi.mock("../platform/daemon-reauth", () => ({
  reauthenticateDaemon: vi.fn(),
}));

let emitLogLine: (line: string) => void = () => {};

function installDaemonAPI(status: DaemonStatus) {
  Object.defineProperty(window, "daemonAPI", {
    configurable: true,
    value: {
      getPrefs: vi.fn().mockResolvedValue({ autoStart: true, autoStop: false }),
      setPrefs: vi.fn().mockResolvedValue({ autoStart: true, autoStop: false }),
      isCliInstalled: vi.fn().mockResolvedValue(true),
      codexHooks: vi.fn(async (_profile: string, enabled = false) => ({ enabled, managed: false })),
      restart: vi.fn().mockResolvedValue({ success: true }),
      getStatus: vi.fn().mockResolvedValue(status),
      onStatusChange: vi.fn(() => () => {}),
      startLogStream: vi.fn(),
      stopLogStream: vi.fn(),
      onLogLine: vi.fn((handler: (line: string) => void) => {
        emitLogLine = handler;
        return () => {};
      }),
    },
  });
}

function renderInSimplifiedChinese(element: ReactNode) {
  return render(
    <I18nProvider locale="zh-Hans" resources={RESOURCES}>
      {element}
    </I18nProvider>,
  );
}

function openAdvanced() {
  fireEvent.click(screen.getByRole("button", { name: "高级" }));
}

beforeEach(() => {
  emitLogLine = () => {};
});

describe("Desktop daemon localization with real zh-Hans resources", () => {
  it("lets the locale own the externally managed sentence ending", async () => {
    installDaemonAPI({ state: "running", externallyManaged: true });

    renderInSimplifiedChinese(<DaemonSettingsTab />);

    expect(
      await screen.findByText("启动应用时自动运行"),
    ).toBeInTheDocument();
    expect(
      screen.queryByText("打开桌面端时自动启动守护进程。"),
    ).not.toBeInTheDocument();
    const command = await screen.findByText("multica daemon stop");
    expect(command.closest("p")).toHaveTextContent(/multica daemon stop。$/);
  });

  it("keeps the main card to everyday switches until Advanced is opened", async () => {
    installDaemonAPI({ state: "running", profile: "desktop-local", codexInheritUserHooks: false });
    renderInSimplifiedChinese(<DaemonSettingsTab />);
    expect(await screen.findByText("退出应用时自动停止")).toBeInTheDocument();
    await waitFor(() => expect(window.daemonAPI.isCliInstalled).toHaveBeenCalled());
    expect(screen.queryByText("CLI 状态")).not.toBeInTheDocument();
    expect(screen.queryByText("继承 Codex 用户级 Hooks")).not.toBeInTheDocument();
    openAdvanced();
    expect(await screen.findByText("继承 Codex 用户级 Hooks")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "复制诊断信息" })).toBeInTheDocument();
  });

  it("surfaces a missing CLI without opening Advanced", async () => {
    installDaemonAPI({ state: "stopped" });
    vi.mocked(window.daemonAPI.isCliInstalled).mockResolvedValue(false);
    renderInSimplifiedChinese(<DaemonSettingsTab />);
    expect(await screen.findByRole("button", { name: "安装指南" })).toBeInTheDocument();
  });

  it("saves the active Codex profile without restarting during a run", async () => {
    installDaemonAPI({ state: "running", profile: "desktop-local", activeTaskCount: 1, codexInheritUserHooks: false });
    renderInSimplifiedChinese(<DaemonSettingsTab />);
    openAdvanced();
    const toggle = await waitFor(() => {
      const row = screen.getByRole("switch", { name: "继承 Codex 用户级 Hooks" });
      expect(row).not.toHaveAttribute("data-disabled");
      return row;
    });
    fireEvent.click(toggle);
    expect(await screen.findByText(/待守护进程空闲后重启生效/)).toBeInTheDocument();
    expect(window.daemonAPI.codexHooks).toHaveBeenCalledWith("desktop-local", true);
    expect(toggle).toHaveAttribute("aria-checked", "true");
    expect(screen.queryByRole("button", { name: /重启/ })).not.toBeInTheDocument();
    expect(window.daemonAPI.restart).not.toHaveBeenCalled();
  });

  it("shows the environment override as read-only", async () => {
    installDaemonAPI({ state: "running", profile: "desktop-local", codexInheritUserHooks: true, codexHooksEnvOverride: true });
    vi.mocked(window.daemonAPI.codexHooks).mockResolvedValue({ enabled: true, managed: true });
    renderInSimplifiedChinese(<DaemonSettingsTab />);
    openAdvanced();
    expect(await screen.findByText("MULTICA_CODEX_INHERIT_USER_HOOKS")).toBeInTheDocument();
    const toggle = screen.getByRole("switch", { name: "继承 Codex 用户级 Hooks" });
    expect(toggle).toHaveAttribute("data-disabled");
    expect(toggle).toHaveAttribute("aria-checked", "true");
  });

  it("renders repeated log messages with corner quotes", async () => {
    installDaemonAPI({ state: "running" });
    renderInSimplifiedChinese(
      <DaemonPanel
        open
        onOpenChange={vi.fn()}
        status={{ state: "running" }}
        runtimeCount={0}
      />,
    );

    await act(async () => {
      emitLogLine("12:00:00.000 INF poll complete component=daemon");
      emitLogLine("12:00:01.000 INF poll complete component=daemon");
    });

    expect(
      await screen.findByText('另有 1 条"poll complete"——点击展开'),
    ).toBeInTheDocument();
  });
});
