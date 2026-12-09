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
    listeners: Map<string, (...args: unknown[]) => void>;
    setImage: ReturnType<typeof vi.fn>;
    setTitle: ReturnType<typeof vi.fn>;
    setToolTip: ReturnType<typeof vi.fn>;
    setContextMenu: ReturnType<typeof vi.fn>;
    popUpContextMenu: ReturnType<typeof vi.fn>;
    destroy: ReturnType<typeof vi.fn>;
    isDestroyed: () => boolean;
    on: (event: string, listener: (...args: unknown[]) => void) => void;
  }> = [];

  class FakeTray {
    image: unknown;
    title = "";
    tooltip = "";
    menu: unknown = null;
    destroyed = false;
    listeners = new Map<string, (...args: unknown[]) => void>();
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
    popUpContextMenu = vi.fn((menu: unknown) => {
      this.menu = menu;
    });
    destroy = vi.fn(() => {
      this.destroyed = true;
    });
    isDestroyed = () => this.destroyed;
    on = (event: string, listener: (...args: unknown[]) => void) => {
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

import {
  calculateTrayPopoverBounds,
  mergeDaemonAndRendererTasks,
  sanitizeTrayActiveTasks,
  type TrayActiveTaskSummary,
} from "../shared/daemon-tray";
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
  it("keeps unread inbox items distinct from the optional activity count", () => {
    const status = { state: "running", activeTaskCount: 2 } as const;
    expect(resolveTrayVisualState(status, [], "darwin", false, false, 3).title).toBe("✉︎ 3");
    expect(resolveTrayVisualState(status, [], "darwin", false, true, 3).title).toBe("2 · ✉︎ 3");
    expect(resolveTrayVisualState(status, [], "darwin", false, true, 0).title).toBe("2");
    expect(resolveTrayVisualState(status, [], "linux", false, true, 3).title).toBe("");
    expect(resolveTrayVisualState({ state: "auth_expired" }, [], "darwin", false, true, 3).title).toBe("");
  });

  it("hides macOS active count by default and shows it only when showTaskCount is enabled", () => {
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

    // Default (showTaskCount = false): active count is tracked, but menu bar title stays empty.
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
      title: "",
      activeCount: 2,
    });

    // Opted in (showTaskCount = true): displays monospaced active count beside the icon.
    expect(
      resolveTrayVisualState(
        { state: "running", activeTaskCount: 2 },
        [SAMPLE_TASK],
        "darwin",
        true,
        true,
      ),
    ).toEqual({
      iconFile: "trayTemplate.png",
      isTemplate: true,
      title: "2",
      activeCount: 2,
    });

    // Authoritative `/health` 0 overrides lagging renderer snapshot even with showTaskCount = true.
    expect(
      resolveTrayVisualState(
        { state: "running", activeTaskCount: 0 },
        [SAMPLE_TASK],
        "darwin",
        false,
        true,
      ),
    ).toEqual({
      iconFile: "trayTemplate.png",
      isTemplate: true,
      title: "",
      activeCount: 0,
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
    // Default showTaskCount is false: title stays empty.
    expect(tray.setTitle).not.toHaveBeenCalled();

    // Turning showTaskCount on immediately shows the count; turning off clears it.
    controller.setShowTaskCount(true);
    expect(tray.setTitle).toHaveBeenCalledWith("1", { fontType: "monospacedDigit" });

    controller.setActiveTasksForWindow(101, [SAMPLE_TASK]);
    controller.clearWindowTasks(101);
    controller.setStatus({ state: "running", activeTaskCount: 0, agents: ["claude"] });
    expect(tray.setTitle).toHaveBeenLastCalledWith("", { fontType: "monospacedDigit" });

    controller.destroy();
    controller.destroy(); // idempotent
    expect(tray.destroy).toHaveBeenCalledTimes(1);
  });

  it("wires left-click popover toggle, right-click quick menu, and merges daemon tasks", () => {
    const onTogglePopover = vi.fn();
    const onHidePopover = vi.fn();
    const onStateChange = vi.fn();

    const controller = setupDaemonTray({
      platform: "darwin",
      appName: "Multica",
      initialLocale: "zh-Hans",
      initialIsDark: true,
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
      onTogglePopover,
      onHidePopover,
      onStateChange,
    });

    const tray = electronMock.instances[0]!;
    // In popover mode, setContextMenu must NOT be attached so left-click triggers popover.
    expect(tray.setContextMenu).not.toHaveBeenCalled();

    controller.setStatus({
      state: "running",
      deviceName: "MacBook Pro",
      agents: ["claude", "codex"],
      activeTaskCount: 1,
      activeTasks: [
        {
          taskId: "t-daemon-1",
          agentName: "Lambda",
          provider: "claude",
          kind: "issue",
          title: "Optimize menu bar",
          issueId: "issue-uuid",
          issueIdentifier: "MUL-10894",
          workspaceSlug: "multica-ai",
          phase: "running",
          startedAt: "2026-12-09T14:00:00Z",
        },
      ],
      recentTasks: [
        {
          taskId: "t-recent-1",
          agentName: "Emacs",
          provider: "codex",
          kind: "issue",
          title: "Fix sidebar scroll",
          issueId: "issue-uuid-2",
          issueIdentifier: "MUL-10887",
          workspaceSlug: "multica-ai",
          phase: "completed",
          startedAt: "2026-12-09T13:50:00Z",
          completedAt: "2026-12-09T13:52:00Z",
          durationMs: 120_000,
        },
      ],
    });
    controller.setUnreadInboxCount(3);
    controller.setCanStopTask(true);

    const state = controller.getPopoverState();
    expect(state.activeCount).toBe(1);
    expect(state.activeTasks[0]).toMatchObject({
      taskId: "t-daemon-1",
      identifier: "MUL-10894",
      title: "Optimize menu bar",
      path: "/multica-ai/issues/MUL-10894",
      provider: "claude",
    });
    expect(state.recentTasks[0]).toMatchObject({
      taskId: "t-recent-1",
      identifier: "MUL-10887",
      phase: "completed",
    });
    expect(state.unreadInboxCount).toBe(3);
    expect(state.canStopTask).toBe(true);

    const clickBounds = { x: 800, y: 0, width: 28, height: 24 };
    tray.listeners.get("click")?.({}, clickBounds);
    expect(onTogglePopover).toHaveBeenCalledWith(clickBounds);

    tray.listeners.get("right-click")?.();
    expect(onHidePopover).toHaveBeenCalledTimes(1);
    expect(tray.popUpContextMenu).toHaveBeenCalledTimes(1);
  });

  it("keeps native context menu and focus-on-click on Linux/Windows when popover is disabled", () => {
    const onFocusApp = vi.fn();
    setupDaemonTray({
      platform: "linux",
      appName: "Multica",
      initialLocale: "en",
      initialIsDark: false,
      onFocusApp,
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
    expect(tray.setContextMenu).toHaveBeenCalled();
    tray.listeners.get("click")?.();
    expect(onFocusApp).toHaveBeenCalledTimes(1);
  });
});

describe("mergeDaemonAndRendererTasks & calculateTrayPopoverBounds", () => {
  it("prefers daemon tasks and falls back to renderer tasks when daemon tasks are absent", () => {
    expect(mergeDaemonAndRendererTasks(undefined, [SAMPLE_TASK])).toEqual([SAMPLE_TASK]);

    const merged = mergeDaemonAndRendererTasks(
      [
        {
          taskId: "task-1",
          agentName: "Lambda",
          provider: "claude",
          kind: "issue",
          title: "",
          issueId: "id-1",
          workspaceSlug: "acme",
          phase: "running",
          startedAt: "2026-12-09T14:00:00Z",
        },
      ],
      [SAMPLE_TASK],
    );
    expect(merged[0]).toMatchObject({
      taskId: "task-1",
      title: "Desktop native menu & tray",
      identifier: "MUL-10800",
      provider: "claude",
    });
  });

  it("anchors below menu bar on macOS, above taskbar on Windows, and clamps inside workArea", () => {
    // macOS top right corner — clamped to right margin.
    expect(
      calculateTrayPopoverBounds({
        trayBounds: { x: 1410, y: 0, width: 24, height: 24 },
        workArea: { x: 0, y: 25, width: 1440, height: 875 },
        width: 356,
        height: 320,
        platform: "darwin",
      }),
    ).toEqual({ x: 1076, y: 33 });

    // Windows bottom taskbar — placed above tray bounds.
    expect(
      calculateTrayPopoverBounds({
        trayBounds: { x: 1200, y: 860, width: 24, height: 40 },
        workArea: { x: 0, y: 0, width: 1440, height: 860 },
        width: 356,
        height: 300,
        platform: "win32",
      }),
    ).toEqual({ x: 1034, y: 552 });
  });
});
