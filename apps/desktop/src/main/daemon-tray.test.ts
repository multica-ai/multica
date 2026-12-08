// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { MenuItemConstructorOptions } from "electron";

const electronMock = vi.hoisted(() => {
  const instances: Array<{
    image: unknown;
    title: string;
    tooltip: string;
    menu: unknown;
    destroyed: boolean;
    listeners: Map<string, () => void>;
    setImage: ReturnType<typeof vi.fn>;
    setTitle: ReturnType<typeof vi.fn>;
    setToolTip: ReturnType<typeof vi.fn>;
    setContextMenu: ReturnType<typeof vi.fn>;
    destroy: ReturnType<typeof vi.fn>;
    isDestroyed: () => boolean;
    on: (event: string, listener: () => void) => void;
  }> = [];

  class FakeTray {
    image: unknown;
    title = "";
    tooltip = "";
    menu: unknown = null;
    destroyed = false;
    listeners = new Map<string, () => void>();
    setImage = vi.fn((img: unknown) => {
      this.image = img;
    });
    setTitle = vi.fn((title: string) => {
      this.title = title;
    });
    setToolTip = vi.fn((tip: string) => {
      this.tooltip = tip;
    });
    setContextMenu = vi.fn((menu: unknown) => {
      this.menu = menu;
    });
    destroy = vi.fn(() => {
      this.destroyed = true;
    });
    isDestroyed = () => this.destroyed;
    on = (event: string, listener: () => void) => {
      this.listeners.set(event, listener);
    };

    constructor(image: unknown) {
      this.image = image;
      instances.push(this);
    }
  }

  return {
    instances,
    FakeTray,
    createFromPath: vi.fn((filePath: string) => ({
      filePath,
      template: false,
      setTemplateImage(value: boolean) {
        this.template = value;
      },
    })),
    buildFromTemplate: vi.fn((template: MenuItemConstructorOptions[]) => ({
      template,
    })),
  };
});

vi.mock("electron", () => ({
  Tray: electronMock.FakeTray,
  nativeImage: {
    createFromPath: electronMock.createFromPath,
  },
  Menu: {
    buildFromTemplate: electronMock.buildFromTemplate,
  },
}));

import { sanitizeTrayActiveTasks, type TrayActiveTaskSummary } from "../shared/daemon-tray";
import {
  buildDaemonTrayMenuTemplate,
  resolveTrayVisualState,
  setupDaemonTray,
} from "./daemon-tray";

beforeEach(() => {
  electronMock.instances.length = 0;
  electronMock.createFromPath.mockClear();
  electronMock.buildFromTemplate.mockClear();
});

const SAMPLE_TASK: TrayActiveTaskSummary = {
  taskId: "task-1",
  agentName: "Lambda",
  identifier: "MUL-10800",
  title: "Desktop native menu & tray",
  workspaceSlug: "acme",
  path: "/acme/issues/MUL-10800",
};

describe("sanitizeTrayActiveTasks", () => {
  it("validates workspace-scoped paths, deduplicates, and rejects cross-workspace paths", () => {
    const result = sanitizeTrayActiveTasks([
      SAMPLE_TASK,
      SAMPLE_TASK, // duplicate taskId
      {
        ...SAMPLE_TASK,
        taskId: "task-bad",
        path: "/other-workspace/issues/MUL-1", // mismatched slug
      },
      {
        ...SAMPLE_TASK,
        taskId: "task-2",
        agentName: "Emacs",
        title: "  Review   PR  ",
        identifier: "",
        path: "/acme/issues/MUL-10799",
      },
    ]);

    expect(result).toEqual([
      SAMPLE_TASK,
      {
        taskId: "task-2",
        agentName: "Emacs",
        title: "Review PR",
        workspaceSlug: "acme",
        path: "/acme/issues/MUL-10799",
      },
    ]);
  });

  it("returns null for non-array payloads", () => {
    expect(sanitizeTrayActiveTasks("bad")).toBeNull();
    expect(sanitizeTrayActiveTasks(null)).toBeNull();
  });
});

describe("resolveTrayVisualState", () => {
  it("uses macOS template icon with monospaced active count when running", () => {
    expect(
      resolveTrayVisualState(
        { state: "running", activeTaskCount: 0 },
        [],
        "darwin",
        false,
      ),
    ).toEqual({
      iconFile: "trayTemplate.png",
      isTemplate: true,
      title: "",
      activeCount: 0,
    });

    expect(
      resolveTrayVisualState(
        { state: "running", activeTaskCount: 0 },
        [SAMPLE_TASK],
        "darwin",
        false,
      ),
    ).toEqual({
      iconFile: "trayTemplate.png",
      isTemplate: true,
      title: "",
      activeCount: 0,
    });

    expect(
      resolveTrayVisualState(
        { state: "running", activeTaskCount: 2 },
        [SAMPLE_TASK],
        "darwin",
        true,
      ),
    ).toEqual({
      iconFile: "trayTemplate.png",
      isTemplate: true,
      title: "2",
      activeCount: 2,
    });
  });

  it("switches to alert icon on auth_expired / recovery_paused / cli_not_found", () => {
    expect(
      resolveTrayVisualState({ state: "auth_expired" }, [], "darwin", false),
    ).toMatchObject({
      iconFile: "trayAlertLight.png",
      isTemplate: false,
      title: "",
    });
    expect(
      resolveTrayVisualState({ state: "recovery_paused" }, [], "darwin", true),
    ).toMatchObject({
      iconFile: "trayAlertDark.png",
      isTemplate: false,
      title: "",
    });
  });

  it("picks light/dark non-template assets on Windows and hides title", () => {
    expect(
      resolveTrayVisualState(
        { state: "running", activeTaskCount: 3 },
        [],
        "win32",
        true,
      ),
    ).toEqual({
      iconFile: "trayDark.png",
      isTemplate: false,
      title: "",
      activeCount: 3,
    });
  });
});

describe("buildDaemonTrayMenuTemplate", () => {
  it("lists clickable active tasks, caps at 5, and exposes restart/stop when running", () => {
    const onOpenTask = vi.fn();
    const onRestartDaemon = vi.fn();
    const onStopDaemon = vi.fn();
    const tasks: TrayActiveTaskSummary[] = Array.from({ length: 6 }, (_, i) => ({
      ...SAMPLE_TASK,
      taskId: `task-${i + 1}`,
      identifier: `MUL-${10800 + i}`,
      path: `/acme/issues/MUL-${10800 + i}`,
    }));

    const items = buildDaemonTrayMenuTemplate({
      appName: "Multica",
      locale: "en",
      status: {
        state: "running",
        deviceName: "MacBook Pro",
        agents: ["claude", "codex"],
        activeTaskCount: 6,
      },
      activeTasks: tasks,
      updateState: { status: "idle" },
      onFocusApp: vi.fn(),
      onOpenTask,
      onOpenDaemonMonitor: vi.fn(),
      onNewWorkspaceWindow: vi.fn(),
      onStartDaemon: vi.fn(),
      onRestartDaemon,
      onStopDaemon,
      onCheckForUpdates: vi.fn(),
      onInstallUpdate: vi.fn(),
      onQuit: vi.fn(),
    });

    const firstTaskItem = items.find((i) => i.label?.includes("MUL-10800"));
    expect(firstTaskItem).toBeDefined();
    expect(items.some((i) => i.label?.includes("MUL-10805"))).toBe(false);
    expect(items.some((i) => i.label === "+1 more active…")).toBe(true);

    firstTaskItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    expect(onOpenTask).toHaveBeenCalledWith(tasks[0]);

    const restartItem = items.find((i) => i.label === "Restart Local Daemon");
    const stopItem = items.find((i) => i.label === "Stop Local Daemon");
    restartItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    stopItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    expect(onRestartDaemon).toHaveBeenCalledTimes(1);
    expect(onStopDaemon).toHaveBeenCalledTimes(1);
  });

  it("disables lifecycle actions when daemon is externally managed (WSL2)", () => {
    const items = buildDaemonTrayMenuTemplate({
      appName: "Multica",
      locale: "en",
      status: { state: "running", externallyManaged: true },
      activeTasks: [],
      updateState: { status: "idle" },
      onFocusApp: vi.fn(),
      onOpenTask: vi.fn(),
      onOpenDaemonMonitor: vi.fn(),
      onNewWorkspaceWindow: vi.fn(),
      onStartDaemon: vi.fn(),
      onRestartDaemon: vi.fn(),
      onStopDaemon: vi.fn(),
      onCheckForUpdates: vi.fn(),
      onInstallUpdate: vi.fn(),
      onQuit: vi.fn(),
    });

    expect(
      items.some(
        (i) => i.label === "Managed externally (e.g. WSL2)" && i.enabled === false,
      ),
    ).toBe(true);
    expect(items.some((i) => i.label === "Stop Local Daemon")).toBe(false);
  });

  it("shows Start when stopped and Restart to Update when downloaded", () => {
    const onStartDaemon = vi.fn();
    const onInstallUpdate = vi.fn();
    const items = buildDaemonTrayMenuTemplate({
      appName: "Multica",
      locale: "zh-Hans",
      status: { state: "stopped" },
      activeTasks: [],
      updateState: { status: "downloaded", version: "0.15.0" },
      onFocusApp: vi.fn(),
      onOpenTask: vi.fn(),
      onOpenDaemonMonitor: vi.fn(),
      onNewWorkspaceWindow: vi.fn(),
      onStartDaemon,
      onRestartDaemon: vi.fn(),
      onStopDaemon: vi.fn(),
      onCheckForUpdates: vi.fn(),
      onInstallUpdate,
      onQuit: vi.fn(),
    });

    const startItem = items.find((i) => i.label === "启动本地 Daemon");
    const updateItem = items.find((i) => i.label === "重启以安装更新 (v0.15.0)…");
    expect(startItem).toBeDefined();
    expect(updateItem).toBeDefined();
    startItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    updateItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    expect(onStartDaemon).toHaveBeenCalledTimes(1);
    expect(onInstallUpdate).toHaveBeenCalledTimes(1);
  });
});

describe("setupDaemonTray", () => {
  it("syncs status, window tasks, and destroys cleanly on quit", () => {
    const controller = setupDaemonTray({
      platform: "darwin",
      appName: "Multica",
      initialLocale: "en",
      initialIsDark: false,
      onFocusApp: vi.fn(),
      onOpenTask: vi.fn(),
      onOpenDaemonMonitor: vi.fn(),
      onNewWorkspaceWindow: vi.fn(),
      onStartDaemon: vi.fn(),
      onRestartDaemon: vi.fn(),
      onStopDaemon: vi.fn(),
      onCheckForUpdates: vi.fn(),
      onInstallUpdate: vi.fn(),
      onQuit: vi.fn(),
    });

    const tray = electronMock.instances[0]!;
    expect(tray).toBeDefined();

    controller.setStatus({ state: "running", activeTaskCount: 1, agents: ["claude"] });
    expect(tray.setTitle).toHaveBeenCalledWith("1", { fontType: "monospacedDigit" });

    controller.setActiveTasksForWindow(101, [SAMPLE_TASK]);
    controller.clearWindowTasks(101);
    controller.setStatus({ state: "running", activeTaskCount: 0, agents: ["claude"] });
    expect(tray.setTitle).toHaveBeenLastCalledWith("", { fontType: "monospacedDigit" });

    controller.destroy();
    controller.destroy(); // idempotent
    expect(tray.destroy).toHaveBeenCalledTimes(1);
  });
});
