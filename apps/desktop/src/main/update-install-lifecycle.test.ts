// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

type Health = {
  status: string;
  pid: number;
  active_task_count: number;
  cli_version: string;
  has_active_environments?: boolean;
};
type Handler = (...args: unknown[]) => void;
type IpcHandler = (...args: unknown[]) => unknown;

const ctx = vi.hoisted(() => ({
  listeners: new Map<string, Handler[]>(),
  updaterListeners: new Map<string, Handler[]>(),
  ipc: new Map<string, IpcHandler>(),
  health: null as Health | null,
  reads: 0,
  busyFromRead: Infinity,
  stopFails: false,
  processAlive: true,
  autoStop: false,
  confirmQuitWhenIdle: true,
  quits: 0,
  stops: 0,
  starts: 0,
  holdStart: false,
  finishStart: null as null | (() => void),
  quit: vi.fn(),
  show: vi.fn(),
  install: vi.fn(),
}));

vi.mock("electron", () => ({
  app: {
    on: (name: string, listener: Handler) => {
      ctx.listeners.set(name, [...(ctx.listeners.get(name) ?? []), listener]);
    },
    quit: ctx.quit,
    getPath: () => "/review-only/user-data",
    getAppPath: () => "/review-only/app",
    getVersion: () => "0.7.0",
    getPreferredSystemLanguages: () => ["en"],
  },
  BrowserWindow: { getAllWindows: () => [] },
  dialog: { showMessageBox: ctx.show },
  ipcMain: {
    handle: (name: string, fn: IpcHandler) => ctx.ipc.set(name, fn),
    on: vi.fn(),
  },
  shell: { openPath: vi.fn() },
}));

vi.mock("electron-updater", () => ({
  autoUpdater: {
    autoInstallOnAppQuit: true,
    quitAndInstall: ctx.install,
    checkForUpdates: vi.fn(async () => null),
    downloadUpdate: vi.fn(),
    on: (name: string, fn: Handler) => {
      ctx.updaterListeners.set(name, [...(ctx.updaterListeners.get(name) ?? []), fn]);
    },
  },
}));

vi.mock("./updater-preferences", () => ({
  DEFAULT_UPDATER_PREFERENCES: { automaticUpdates: false },
  updaterPreferencesPath: () => "/review-only/updater-preferences.json",
  loadUpdaterPreferences: async () => ({ automaticUpdates: false }),
  saveUpdaterPreferences: vi.fn(),
}));

vi.mock("./cli-bootstrap", () => ({
  managedCliPath: () => "/review-only/managed-cli",
  ensureManagedCli: vi.fn(async () => "/review-only/managed-cli"),
}));

vi.mock("fs", () => ({
  existsSync: () => true,
  watchFile: vi.fn(),
  unwatchFile: vi.fn(),
}));
vi.mock("fs/promises", () => ({
  readFile: vi.fn(async (path: string) => {
    if (path.endsWith("desktop_prefs.json")) {
      return JSON.stringify({
        autoStart: true,
        autoStop: ctx.autoStop,
        confirmQuitWhenIdle: ctx.confirmQuitWhenIdle,
      });
    }
    if (path.endsWith("daemon.pid")) return "4242";
    return JSON.stringify({ server_url: "https://review.invalid" });
  }),
  writeFile: vi.fn(),
  mkdir: vi.fn(),
  rm: vi.fn(),
  open: vi.fn(),
  stat: vi.fn(),
}));
vi.mock("./daemon-port", () => ({
  probeProfileHealth: vi.fn(async () => {
    if (++ctx.reads >= ctx.busyFromRead && ctx.health) ctx.health.active_task_count = 1;
    return ctx.health && { ...ctx.health };
  }),
  readDaemonPortRecord: vi.fn(async () => null),
}));
vi.mock("child_process", () => ({
  execFile: vi.fn((_file: string, args: string[], _opts: unknown, cb: (err: Error | null, stdout: string) => void) => {
    if (args[0] === "version") cb(null, '{"version":"0.7.0"}');
    else if (args[0] === "daemon" && args[1] === "stop") {
      ctx.stops++;
      if (ctx.stopFails) return cb(new Error("stop refused"), "");
      ctx.health = null;
      // CLI success and /health disappearing do not prove that PID 4242 exited.
      cb(null, "");
    } else if (args[0] === "daemon" && args[1] === "start") {
      ctx.starts++;
      ctx.health = { status: "starting", pid: 4343, active_task_count: 0, cli_version: "0.7.0" };
      if (ctx.holdStart) ctx.finishStart = () => cb(null, "");
      else cb(null, "");
    } else cb(null, "");
  }),
}));

function emitQuit() {
  const event = {
    defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
  };
  for (const listener of ctx.listeners.get("before-quit") ?? []) listener(event);
  if (!event.defaultPrevented) {
    ctx.quits++;
    for (const listener of ctx.listeners.get("will-quit") ?? []) listener(event);
  }
  return event;
}

function downloaded() {
  for (const fn of ctx.updaterListeners.get("update-downloaded") ?? []) fn({ version: "0.7.1" });
}

async function ipc(name: string) {
  return ctx.ipc.get(name)!({});
}

const hostPlatform = process.platform;
function setPlatform(value: NodeJS.Platform) {
  Object.defineProperty(process, "platform", { value });
}

function makeSessionWindow() {
  const listeners = new Map<string, Handler[]>();
  const hooks = new Map<number, Array<(wParam: Buffer, lParam: Buffer) => void>>();
  const win = {
    isDestroyed: () => false,
    isVisible: () => true,
    setProgressBar: vi.fn(),
    on: (event: string, listener: Handler) => {
      listeners.set(event, [...(listeners.get(event) ?? []), listener]);
    },
    once: vi.fn(),
    isWindowMessageHooked: (message: number) => hooks.has(message),
    hookWindowMessage: (message: number, cb: (wParam: Buffer, lParam: Buffer) => void) => {
      hooks.set(message, [...(hooks.get(message) ?? []), cb]);
    },
    webContents: {
      isDestroyed: () => false,
      send: vi.fn(),
    },
  } as unknown as import("electron").BrowserWindow;
  return {
    win,
    emit: (event: string) => {
      for (const listener of listeners.get(event) ?? []) listener({ preventDefault: vi.fn() });
    },
    sendWmEndSession: (ending: boolean) => {
      const wParam = Buffer.alloc(8);
      if (ending) wParam[0] = 1;
      for (const cb of hooks.get(0x0016) ?? []) cb(wParam, Buffer.alloc(8));
    },
  };
}

async function setupRealGate(windows: import("electron").BrowserWindow[] = []) {
  const manager = await import("./daemon-manager");
  const { setupAutoUpdater } = await import("./updater");
  const updater = setupAutoUpdater(() => windows, {
    platform: "win32",
    daemonGate: {
      prepare: manager.prepareDaemonForUpdateInstall,
      resumeAfterAbortedInstall: manager.resumeDaemonAfterAbortedUpdateInstall,
      confirmInstallWhileBusy: async () => false,
    },
  });
  manager.setupDaemonManager(() => windows[0] ?? null, () => windows, { updater });
  await ctx.ipc.get("daemon:set-target-api-url")!({}, "https://review.invalid");
  await ipc("daemon:auto-start");
  await vi.advanceTimersByTimeAsync(0);
  return manager;
}

beforeEach(() => {
  setPlatform("win32");
  vi.resetModules();
  vi.useFakeTimers();
  ctx.listeners.clear();
  ctx.updaterListeners.clear();
  ctx.ipc.clear();
  ctx.autoStop = false;
  ctx.confirmQuitWhenIdle = true;
  ctx.busyFromRead = Infinity;
  ctx.stopFails = false;
  ctx.quits = 0;
  ctx.stops = 0;
  ctx.starts = 0;
  ctx.processAlive = true;
  ctx.holdStart = false;
  ctx.finishStart = null;
  ctx.health = { status: "running", pid: 4242, active_task_count: 0, cli_version: "0.7.0" };
  ctx.quit.mockReset().mockImplementation(emitQuit);
  ctx.install.mockReset();
  ctx.show.mockReset().mockResolvedValue({ response: 0 });
  ctx.health.has_active_environments = false;
  // Never probe or signal a real process.
  vi.spyOn(process, "kill").mockImplementation(() => {
    if (ctx.processAlive) return true;
    throw Object.assign(new Error("No such process"), { code: "ESRCH" });
  });
});
afterEach(() => {
  setPlatform(hostPlatform);
  vi.clearAllTimers();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("Windows update and daemon lifecycle coordination", () => {
  it("cancels before stopping anything for an automatic install", async () => {
    await setupRealGate();
    downloaded();
    ctx.show.mockResolvedValue({ response: 1 });
    emitQuit();
    await vi.advanceTimersByTimeAsync(0);
    expect(ctx.show).toHaveBeenCalledOnce();
    expect(ctx.stops).toBe(0);
    expect(ctx.quits).toBe(0);
  });

  it.each([true, undefined])("defers automatic install for environment activity %s", async (active) => {
    await setupRealGate();
    downloaded();
    ctx.health!.has_active_environments = active;
    emitQuit();
    await vi.advanceTimersByTimeAsync(0);
    expect(ctx.show).toHaveBeenCalledOnce();
    expect(ctx.stops).toBe(0);
    expect(ctx.quits).toBe(1);
    expect(ctx.install).not.toHaveBeenCalled();
  });

  it("blocks repeated quits and legacy autoStop until the original PID exits", async () => {
    ctx.autoStop = true;
    await setupRealGate();
    downloaded();
    expect(emitQuit().defaultPrevented).toBe(true);
    expect(emitQuit().defaultPrevented).toBe(true);
    await vi.advanceTimersByTimeAsync(1_000);
    expect(ctx.stops).toBe(1);
    expect(ctx.quits).toBe(0);
    expect(ctx.install).not.toHaveBeenCalled();
    ctx.processAlive = false;
    await vi.advanceTimersByTimeAsync(250);
    expect(ctx.install).toHaveBeenCalledExactlyOnceWith(false);
    expect(ctx.quits).toBe(1);
    expect(ctx.stops).toBe(1);
  });

  // Whichever read first sees the run, stopping requires a dialog that said so.
  describe.each([
    { autoStop: true, update: false }, { autoStop: true, update: true }, { autoStop: false, update: true },
  ])("work arriving during an accepted quit (%o)", ({ autoStop, update }) => {
    it.each([2, 3, 4])("never interrupts a run first seen on read %i without asking", async (read) => {
      ctx.autoStop = autoStop;
      ctx.processAlive = false;
      await setupRealGate();
      if (update) downloaded();
      ctx.reads = 0;
      ctx.busyFromRead = read;
      ctx.show.mockResolvedValueOnce({ response: 0 }).mockResolvedValue({ response: 1 });
      emitQuit();
      await vi.advanceTimersByTimeAsync(20_000);
      const sawRun = ctx.reads >= read && ctx.show.mock.calls.length > 1;
      if (read === 2) expect(sawRun).toBe(true);
      if (sawRun) {
        expect(ctx.show).toHaveBeenCalledTimes(2);
        expect(ctx.stops).toBe(0);
        expect(ctx.quits).toBe(0);
        expect(ctx.health).not.toBeNull();
      } else {
        // The run never existed while the daemon was alive.
        expect(ctx.stops).toBe(1);
        expect(ctx.reads).toBeLessThan(read);
        expect(ctx.quits).toBe(1);
      }
    });
  });

  it.each(["command", "process"])("keeps the failure prompt when a quit-time install cannot confirm the %s stop", async (stage) => {
    ctx.stopFails = stage === "command";
    await setupRealGate();
    downloaded();
    ctx.show.mockResolvedValueOnce({ response: 0 }).mockResolvedValue({ response: 1 });
    emitQuit();
    await vi.advanceTimersByTimeAsync(20_000);
    expect(ctx.stops).toBe(1);
    expect(ctx.show).toHaveBeenCalledTimes(2);
    expect(ctx.show).toHaveBeenLastCalledWith(expect.objectContaining({ buttons: ["Ignore and quit", "Cancel quit"] }));
    expect(ctx.quits).toBe(0);
    expect(ctx.install).not.toHaveBeenCalled();
  });

  it("shares an ongoing stop across update clicks and quit, and blocks daemon starts", async () => {
    await setupRealGate();
    downloaded();
    ctx.install.mockImplementation(emitQuit);
    const first = ipc("updater:install");
    await vi.advanceTimersByTimeAsync(1_000);
    const second = ipc("updater:install");
    expect(emitQuit().defaultPrevented).toBe(true);
    await expect(ipc("daemon:start")).resolves.toMatchObject({ success: false });
    await expect(ipc("daemon:restart")).resolves.toMatchObject({ success: false });
    await ipc("daemon:stop");
    await vi.advanceTimersByTimeAsync(1_000);
    expect(ctx.starts).toBe(0);
    expect(ctx.stops).toBe(1);
    expect(ctx.install).not.toHaveBeenCalled();
    expect(ctx.quits).toBe(0);
    ctx.processAlive = false;
    await vi.advanceTimersByTimeAsync(250);
    await Promise.all([first, second]);
    expect(ctx.stops).toBe(1);
    expect(ctx.install).toHaveBeenCalledTimes(1);
    expect(ctx.quits).toBe(1);
  });

  it("restores daemon control if installation never quits the app", async () => {
    await setupRealGate();
    const install = ipc("updater:install");
    await vi.advanceTimersByTimeAsync(0);
    ctx.processAlive = false;
    await vi.advanceTimersByTimeAsync(250);
    await install;
    await expect(ipc("daemon:start")).resolves.toMatchObject({ success: false });
    await vi.advanceTimersByTimeAsync(10_000);
    await expect(ipc("daemon:start")).resolves.toMatchObject({ success: true });
    expect(ctx.starts).toBe(1);
  });

  it("invalidates a timed-out stop queued behind an earlier start", async () => {
    await setupRealGate();
    ctx.holdStart = true;
    const restart = ipc("daemon:restart");
    await vi.advanceTimersByTimeAsync(0);
    const stopsBeforeInstall = ctx.stops;
    const install = ipc("updater:install");
    await vi.advanceTimersByTimeAsync(15_000);
    await install;
    expect(ctx.install).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(10_000);
    ctx.health!.status = "running";
    ctx.health!.active_task_count = 1;
    ctx.finishStart!();
    await restart;
    await vi.advanceTimersByTimeAsync(0);
    expect(ctx.stops).toBe(stopsBeforeInstall);
  });

  it.each([false, true])(
    "quits without dialog or installer during Windows OS shutdown (confirmQuitWhenIdle=%s)",
    async (confirmQuitWhenIdle) => {
      ctx.confirmQuitWhenIdle = confirmQuitWhenIdle;
      const sessionWindow = makeSessionWindow();
      await setupRealGate([sessionWindow.win]);
      downloaded();

      sessionWindow.emit("query-session-end");
      sessionWindow.emit("session-end");
      const event = emitQuit();
      await vi.advanceTimersByTimeAsync(5_000);

      expect(event.defaultPrevented).toBe(false);
      expect(ctx.show).not.toHaveBeenCalled();
      expect(ctx.install).not.toHaveBeenCalled();
      expect(ctx.stops).toBe(0);
      expect(ctx.quits).toBe(1);
    },
  );

  it("resumes quit-time update installation if Windows shutdown is cancelled", async () => {
    ctx.confirmQuitWhenIdle = false;
    ctx.processAlive = false;
    const sessionWindow = makeSessionWindow();
    await setupRealGate([sessionWindow.win]);
    downloaded();

    sessionWindow.emit("query-session-end");
    sessionWindow.sendWmEndSession(false);

    expect(emitQuit().defaultPrevented).toBe(true);
    await vi.advanceTimersByTimeAsync(500);
    expect(ctx.stops).toBe(1);
    expect(ctx.install).toHaveBeenCalledExactlyOnceWith(false);
    expect(ctx.quits).toBe(1);
  });

  it("aborts an in-flight manual install without launching NSIS if Windows shutdown begins mid-stop", async () => {
    const sessionWindow = makeSessionWindow();
    await setupRealGate([sessionWindow.win]);
    downloaded();

    const install = ipc("updater:install");
    await vi.advanceTimersByTimeAsync(500);

    sessionWindow.emit("query-session-end");
    sessionWindow.emit("session-end");
    expect(emitQuit().defaultPrevented).toBe(false);

    ctx.processAlive = false;
    await vi.advanceTimersByTimeAsync(500);
    await install;

    expect(ctx.install).not.toHaveBeenCalled();
    expect(ctx.starts).toBe(0);
    expect(ctx.quits).toBeGreaterThanOrEqual(1);
  });
});
