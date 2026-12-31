// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { MenuItemConstructorOptions } from "electron";

const electronMock = vi.hoisted(() => {
  const instances: Array<{
    image: unknown;
    title: string;
    tooltip: string;
    menu: { template: MenuItemConstructorOptions[] } | null;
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
    menu: { template: MenuItemConstructorOptions[] } | null = null;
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
    setContextMenu = vi.fn((menu: { template: MenuItemConstructorOptions[] }) => {
      this.menu = menu;
    });
    popUpContextMenu = vi.fn((menu: { template: MenuItemConstructorOptions[] }) => {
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
  mergeDaemonAndRendererTasks,
  sanitizeTrayActiveTasks,
  type TrayActiveTaskSummary,
} from "../shared/daemon-tray";
import {
  buildDaemonTrayMenuTemplate,
  formatCompactDuration,
  resolveTrayVisualState,
  setupDaemonTray,
  stopDaemonConfirmationOptions,
  type BuildDaemonTrayMenuOptions,
} from "./daemon-tray";

beforeEach(() => {
  electronMock.instances.length = 0;
  electronMock.createFromPath.mockClear();
  electronMock.buildFromTemplate.mockClear();
});

const SAMPLE_TASK: TrayActiveTaskSummary = {
  taskId: "task-1",
  agentName: "Lambda",
  provider: "claude",
  identifier: "MUL-10800",
  title: "Desktop native menu & tray",
  workspaceSlug: "acme",
  path: "/acme/issues/MUL-10800",
};

function makeMenuOptions(
  overrides: Partial<BuildDaemonTrayMenuOptions> = {},
): BuildDaemonTrayMenuOptions {
  return {
    platform: "darwin",
    appName: "Multica",
    locale: "en",
    status: {
      state: "running",
      deviceName: "MacBook Pro",
      agents: ["claude", "codex"],
      activeTaskCount: 0,
    },
    activeTasks: [],
    recentTasks: [],
    unreadInboxCount: 0,
    updateState: { status: "idle" },
    onFocusApp: vi.fn(),
    onNewIssue: vi.fn(),
    onOpenInbox: vi.fn(),
    onOpenTask: vi.fn(),
    onOpenDaemonLogs: vi.fn(),
    onOpenDaemonSettings: vi.fn(),
    onNewWorkspaceWindow: vi.fn(),
    onStartDaemon: vi.fn(),
    onRestartDaemon: vi.fn(),
    onStopDaemon: vi.fn(),
    onCheckForUpdates: vi.fn(),
    onInstallUpdate: vi.fn(),
    onQuit: vi.fn(),
    ...overrides,
  };
}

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
        provider: undefined,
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

  it.each([
    ["running", "trayLinux.png"],
    ["stopped", "trayMutedLinux.png"],
    ["starting", "trayMutedLinux.png"],
    ["stopping", "trayMutedLinux.png"],
    ["installing_cli", "trayMutedLinux.png"],
    ["auth_expired", "trayAlertLinux.png"],
    ["recovery_paused", "trayAlertLinux.png"],
    ["cli_not_found", "trayAlertLinux.png"],
  ] as const)("uses the same Linux %s icon for both themes", (state, iconFile) => {
    for (const isDark of [false, true]) {
      expect(
        resolveTrayVisualState(
          { state, activeTaskCount: 3 },
          [],
          "linux",
          isDark,
          true,
        ),
      ).toEqual({
        iconFile,
        isTemplate: false,
        title: "",
        activeCount: state === "running" ? 3 : 0,
      });
    }
  });

  it("picks light/dark non-template assets on Windows and hides title", () => {
    expect(
      resolveTrayVisualState({ state: "running" }, [], "win32", false),
    ).toMatchObject({ iconFile: "trayTemplate.png", isTemplate: false });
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

describe("formatCompactDuration", () => {
  it("formats seconds, minutes, and hours cleanly", () => {
    expect(formatCompactDuration(undefined)).toBe("");
    expect(formatCompactDuration(0)).toBe("");
    expect(formatCompactDuration(42_000)).toBe("42s");
    expect(formatCompactDuration(84_000)).toBe("1m 24s");
    expect(formatCompactDuration(120_000)).toBe("2m");
    expect(formatCompactDuration(3_900_000)).toBe("1h 5m");
  });
});

describe("buildDaemonTrayMenuTemplate", () => {
  it("uses macOS section headers, sublabels, caps active tasks at 5, and passes activeCount to onStopDaemon", () => {
    const onOpenTask = vi.fn();
    const onOpenDaemonLogs = vi.fn();
    const onOpenDaemonSettings = vi.fn();
    const onNewIssue = vi.fn();
    const onOpenInbox = vi.fn();
    const onRestartDaemon = vi.fn();
    const onStopDaemon = vi.fn();
    const tasks: TrayActiveTaskSummary[] = Array.from({ length: 6 }, (_, i) => ({
      ...SAMPLE_TASK,
      taskId: `task-${i + 1}`,
      identifier: `MUL-${10800 + i}`,
      path: `/acme/issues/MUL-${10800 + i}`,
      ...(i === 1 ? { phase: "waiting_local_directory" as const } : {}),
    }));

    const items = buildDaemonTrayMenuTemplate(
      makeMenuOptions({
        platform: "darwin",
        status: {
          state: "running",
          deviceName: "MacBook Pro",
          agents: ["claude", "codex"],
          activeTaskCount: 6,
        },
        activeTasks: tasks,
        unreadInboxCount: 3,
        onOpenTask,
        onOpenDaemonLogs,
        onOpenDaemonSettings,
        onNewIssue,
        onOpenInbox,
        onRestartDaemon,
        onStopDaemon,
      }),
    );

    // macOS section headers use native `type: "header"`.
    expect(items[0]).toEqual({
      type: "header",
      label: "Local Daemon · MacBook Pro",
    });
    expect(
      items.some((i) => i.type === "header" && i.label === "Active Tasks"),
    ).toBe(true);

    // Active task uses native sublabel on macOS and stays 1-click clickable.
    const firstTaskItem = items.find((i) => i.label?.includes("MUL-10800"));
    expect(firstTaskItem).toMatchObject({
      label: "MUL-10800 · Desktop native menu & tray",
      sublabel: "Lambda · claude",
    });
    const waitingTaskItem = items.find((i) => i.label?.includes("MUL-10801"));
    expect(waitingTaskItem?.sublabel).toBe(
      "Lambda · claude · Waiting for local directory",
    );

    // Caps at 5 + overflow link.
    expect(items.some((i) => i.label?.includes("MUL-10805"))).toBe(false);
    const moreItem = items.find((i) => i.label === "+1 more active…");
    expect(moreItem).toBeDefined();
    moreItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    expect(onOpenDaemonLogs).toHaveBeenCalledTimes(1);

    firstTaskItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    expect(onOpenTask).toHaveBeenCalledWith(tasks[0]);

    // Quick actions & conditional Inbox unread row.
    const newIssueItem = items.find((i) => i.label === "New Issue…");
    const inboxItem = items.find((i) => i.label === "Inbox (3 unread)");
    const logsItem = items.find((i) => i.label === "View Daemon Logs…");
    const settingsItem = items.find((i) => i.label === "Daemon Settings…");
    expect(newIssueItem).toBeDefined();
    expect(inboxItem).toBeDefined();
    expect(logsItem).toBeDefined();
    expect(settingsItem).toBeDefined();

    newIssueItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    inboxItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    settingsItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    expect(onNewIssue).toHaveBeenCalledTimes(1);
    expect(onOpenInbox).toHaveBeenCalledTimes(1);
    expect(onOpenDaemonSettings).toHaveBeenCalledTimes(1);

    const restartItem = items.find((i) => i.label === "Restart Local Daemon");
    const stopItem = items.find((i) => i.label === "Stop Local Daemon");
    restartItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    stopItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    expect(onRestartDaemon).toHaveBeenCalledTimes(1);
    expect(onStopDaemon).toHaveBeenCalledWith(6);
  });

  it("renders Recent Runs submenu with completion/failure sublabels and hides unread inbox when 0", () => {
    const onOpenTask = vi.fn();
    const recentTasks: TrayActiveTaskSummary[] = [
      {
        taskId: "r-1",
        agentName: "Lambda",
        identifier: "MUL-10958",
        title: "Add daemon health tests",
        workspaceSlug: "acme",
        path: "/acme/issues/MUL-10958",
        phase: "completed",
        durationMs: 84_000,
      },
      {
        taskId: "r-2",
        agentName: "Emacs",
        identifier: "MUL-10912",
        title: "CSV export formatting",
        workspaceSlug: "acme",
        path: "/acme/issues/MUL-10912",
        phase: "failed",
        durationMs: 42_000,
      },
      {
        taskId: "r-3",
        agentName: "Lambda",
        title: "",
        kind: "chat",
        workspaceSlug: "acme",
        path: "/acme/chat",
        phase: "cancelled",
      },
    ];

    const items = buildDaemonTrayMenuTemplate(
      makeMenuOptions({
        platform: "darwin",
        locale: "zh-Hans",
        recentTasks,
        unreadInboxCount: 0,
        onOpenTask,
      }),
    );

    expect(items.some((i) => i.label?.includes("收件箱"))).toBe(false);

    const recentItem = items.find((i) => i.label === "最近运行");
    expect(recentItem).toBeDefined();
    const submenu = recentItem?.submenu as MenuItemConstructorOptions[];
    expect(submenu).toHaveLength(3);
    expect(submenu[0]).toMatchObject({
      label: "MUL-10958 · Add daemon health tests",
      sublabel: "Lambda · 已完成 · 1m 24s",
    });
    expect(submenu[1]).toMatchObject({
      label: "MUL-10912 · CSV export formatting",
      sublabel: "Emacs · 失败 · 42s",
    });
    expect(submenu[2]).toMatchObject({
      label: "对话会话",
      sublabel: "Lambda · 已取消",
    });

    submenu[0]?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    expect(onOpenTask).toHaveBeenCalledWith(recentTasks[0]);
  });

  it("falls back to disabled headers and inline agent labels on Windows/Linux", () => {
    const items = buildDaemonTrayMenuTemplate(
      makeMenuOptions({
        platform: "win32",
        status: {
          state: "running",
          deviceName: "Workstation",
          activeTaskCount: 1,
        },
        activeTasks: [SAMPLE_TASK],
      }),
    );

    expect(items[0]).toEqual({
      label: "Local Daemon · Workstation",
      enabled: false,
    });
    const taskItem = items.find((i) => i.label?.includes("MUL-10800"));
    expect(taskItem?.sublabel).toBeUndefined();
    expect(taskItem?.label).toBe(
      "MUL-10800 · Desktop native menu & tray  (Lambda · claude)",
    );
  });

  it("places Sign In to Reconnect directly under status when auth_expired and hides unread inbox", () => {
    const onFocusApp = vi.fn();
    const items = buildDaemonTrayMenuTemplate(
      makeMenuOptions({
        status: { state: "auth_expired" },
        unreadInboxCount: 5,
        onFocusApp,
      }),
    );

    const reconnectMatches = items.filter(
      (i) => i.label === "Sign In to Reconnect…",
    );
    expect(reconnectMatches).toHaveLength(1);
    expect(items[2]?.label).toBe("Sign In to Reconnect…");
    expect(items.some((i) => i.label?.includes("Inbox"))).toBe(false);

    items[2]?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    expect(onFocusApp).toHaveBeenCalledTimes(1);
  });

  it("disables lifecycle actions when daemon is externally managed (WSL2)", () => {
    const items = buildDaemonTrayMenuTemplate(
      makeMenuOptions({
        status: { state: "running", externallyManaged: true },
      }),
    );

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
    const items = buildDaemonTrayMenuTemplate(
      makeMenuOptions({
        locale: "zh-Hans",
        status: { state: "stopped" },
        updateState: { status: "downloaded", version: "0.15.0" },
        onStartDaemon,
        onInstallUpdate,
      }),
    );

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

describe("stopDaemonConfirmationOptions", () => {
  it("builds a localized native confirmation dialog with Cancel as default", () => {
    const en = stopDaemonConfirmationOptions("en", 2, "darwin");
    expect(en).toMatchObject({
      type: "warning",
      title: "Stop Local Daemon",
      message: "2 tasks are currently running on this device.",
      buttons: ["Cancel", "Stop Daemon"],
      defaultId: 0,
      cancelId: 0,
    });

    const zh = stopDaemonConfirmationOptions("zh-Hans", 1, "darwin");
    expect(zh).toMatchObject({
      title: "停止本地 Daemon",
      message: "当前有 1 个任务正在此设备上运行。",
      buttons: ["取消", "仍然停止"],
    });
  });

  it("puts the confirming button first on Windows and still defaults to Cancel", () => {
    expect(stopDaemonConfirmationOptions("en", 2, "win32")).toMatchObject({
      buttons: ["Stop Daemon", "Cancel"],
      defaultId: 1,
      cancelId: 1,
      noLink: true,
    });
  });
});

describe("setupDaemonTray", () => {
  const baseHandlers = () => ({
    onFocusApp: vi.fn(),
    onNewIssue: vi.fn(),
    onOpenInbox: vi.fn(),
    onOpenTask: vi.fn(),
    onOpenDaemonLogs: vi.fn(),
    onOpenDaemonSettings: vi.fn(),
    onNewWorkspaceWindow: vi.fn(),
    onStartDaemon: vi.fn(),
    onRestartDaemon: vi.fn(),
    onStopDaemon: vi.fn(),
    onCheckForUpdates: vi.fn(),
    onInstallUpdate: vi.fn(),
    onQuit: vi.fn(),
  });

  it("attaches native setContextMenu on macOS without click overrides, deduplicates polls, and refreshes on unread inbox changes", () => {
    const controller = setupDaemonTray({
      platform: "darwin",
      appName: "Multica",
      initialLocale: "zh-Hans",
      initialIsDark: false,
      ...baseHandlers(),
    });

    const tray = electronMock.instances[0]!;
    expect(tray).toBeDefined();
    // Native macOS menu bar mode attaches setContextMenu directly and leaves
    // click/right-click unhandled so NSStatusItem.menu handles both natively.
    expect(tray.setContextMenu).toHaveBeenCalledTimes(1);
    expect(tray.listeners.has("click")).toBe(false);
    expect(tray.listeners.has("right-click")).toBe(false);

    const runningStatus = {
      state: "running" as const,
      deviceName: "MacBook Pro",
      agents: ["claude", "codex"],
      activeTaskCount: 1,
      activeTasks: [
        {
          taskId: "t-daemon-1",
          agentName: "Lambda",
          provider: "claude",
          kind: "issue" as const,
          title: "Fix macOS menu bar",
          issueId: "issue-uuid",
          issueIdentifier: "MUL-10965",
          workspaceSlug: "multica-ai",
          phase: "running" as const,
          startedAt: "2026-12-10T09:00:00Z",
        },
      ],
      recentTasks: [
        {
          taskId: "t-recent-1",
          agentName: "Emacs",
          provider: "codex",
          kind: "issue" as const,
          title: "Fix sidebar scroll",
          issueId: "issue-uuid-2",
          issueIdentifier: "MUL-10887",
          workspaceSlug: "multica-ai",
          phase: "completed" as const,
          startedAt: "2026-12-10T08:50:00Z",
          completedAt: "2026-12-10T08:52:00Z",
          durationMs: 120_000,
        },
      ],
    };

    controller.setStatus(runningStatus);
    expect(tray.setContextMenu).toHaveBeenCalledTimes(2);
    // Default showTaskCount is false: title stays empty.
    expect(tray.setTitle).not.toHaveBeenCalled();

    // Identical 5s background poll does not rebuild or replace the native menu.
    controller.setStatus({ ...runningStatus });
    expect(tray.setContextMenu).toHaveBeenCalledTimes(2);

    // Turning showTaskCount on shows the count without rebuilding the menu.
    controller.setShowTaskCount(true);
    expect(tray.setTitle).toHaveBeenCalledWith("1", { fontType: "monospacedDigit" });
    expect(tray.setContextMenu).toHaveBeenCalledTimes(2);

    // Unread inbox update refreshes the native menu with the conditional Inbox item.
    controller.setUnreadInboxCount(3);
    expect(tray.setContextMenu).toHaveBeenCalledTimes(3);
    expect(
      tray.menu?.template.some((i) => i.label === "收件箱（3 条未读）"),
    ).toBe(true);
    expect(
      tray.menu?.template.some((i) => i.label === "MUL-10965 · Fix macOS menu bar"),
    ).toBe(true);
    expect(
      tray.menu?.template.some((i) => i.label === "最近运行"),
    ).toBe(true);

    // Clearing active tasks clears the macOS title.
    controller.setActiveTasksForWindow(101, [SAMPLE_TASK]);
    controller.clearWindowTasks(101);
    controller.setStatus({ state: "running", activeTaskCount: 0, agents: ["claude"] });
    expect(tray.setTitle).toHaveBeenLastCalledWith("", { fontType: "monospacedDigit" });

    controller.destroy();
    controller.destroy(); // idempotent
    expect(tray.destroy).toHaveBeenCalledTimes(1);
  });

  it("keeps native context menu and focus-on-click on Linux/Windows", () => {
    const handlers = baseHandlers();
    setupDaemonTray({
      platform: "linux",
      appName: "Multica",
      initialLocale: "en",
      initialIsDark: false,
      ...handlers,
    });

    const tray = electronMock.instances[0]!;
    expect(tray.setContextMenu).toHaveBeenCalled();
    tray.listeners.get("click")?.();
    expect(handlers.onFocusApp).toHaveBeenCalledTimes(1);
  });
});

describe("mergeDaemonAndRendererTasks", () => {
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
});
