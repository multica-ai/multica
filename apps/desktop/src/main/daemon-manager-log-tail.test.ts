// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  handlers: new Map<string, (...args: unknown[]) => unknown>(),
  exists: vi.fn(),
  stat: vi.fn(),
  open: vi.fn(),
  watch: vi.fn(),
  unwatch: vi.fn(),
}));

vi.mock("electron", () => ({
  app: { on: vi.fn(), getAppPath: () => "/test/desktop" },
  BrowserWindow: { fromWebContents: (sender: { window: unknown }) => sender.window },
  ipcMain: {
    on: register,
    handle: register,
  },
}));

function register(name: string, handler: (...args: unknown[]) => unknown) {
  mocks.handlers.set(name, handler);
}

vi.mock("child_process", () => ({
  execFile: (_file: string, _args: string[], _options: unknown, callback: (error: null, output: string) => void) =>
    callback(null, '{"version":"test"}'),
}));
vi.mock("fs", async (original) => ({
  ...await original<typeof import("fs")>(),
  existsSync: mocks.exists,
  watchFile: mocks.watch,
  unwatchFile: mocks.unwatch,
}));
vi.mock("fs/promises", async (original) => ({
  ...await original<typeof import("fs/promises")>(),
  stat: mocks.stat,
  open: mocks.open,
  readFile: vi.fn(async () => '{"server_url":"https://example.test"}'),
}));
vi.mock("./daemon-port", () => ({
  probeProfileHealth: vi.fn(async () => null),
  readDaemonPortRecord: vi.fn(async () => null),
}));

function logWindow() {
  const webContents = { send: vi.fn() };
  const window = { isDestroyed: vi.fn(() => false), webContents };
  const event = { sender: Object.assign(webContents, { window }) };
  return {
    send: webContents.send,
    start: () => mocks.handlers.get("daemon:start-log-stream")!(event),
    stop: () => mocks.handlers.get("daemon:stop-log-stream")!(event),
  };
}

describe("desktop daemon log stream", () => {
  beforeEach(async () => {
    vi.resetModules();
    vi.resetAllMocks();
    vi.useFakeTimers();
    mocks.handlers.clear();
    mocks.exists.mockReturnValue(true);
    mocks.stat.mockResolvedValue({ size: 0 });
    const { setupDaemonManager } = await import("./daemon-manager");
    setupDaemonManager(() => null);
    await mocks.handlers.get("daemon:set-target-api-url")!({}, "https://example.test");
  });

  afterEach(() => {
    vi.clearAllTimers();
    vi.useRealTimers();
  });

  it("attaches when the log becomes available during an active subscription", async () => {
    const viewer = logWindow();
    mocks.exists.mockReturnValue(false);
    viewer.start();
    await vi.advanceTimersByTimeAsync(0);
    expect(mocks.watch).not.toHaveBeenCalled();

    mocks.exists.mockReturnValue(true);
    await vi.advanceTimersByTimeAsync(2_000);

    expect(mocks.watch).toHaveBeenCalledOnce();
    viewer.stop();
    expect(mocks.unwatch).toHaveBeenCalledWith(
      mocks.watch.mock.calls[0][0],
      mocks.watch.mock.calls[0][2],
    );
  });

  it("cancels a pending retry when the owner stops", async () => {
    const viewer = logWindow();
    mocks.exists.mockReturnValue(false);
    viewer.start();
    await vi.advanceTimersByTimeAsync(0);

    viewer.stop();
    mocks.exists.mockReturnValue(true);
    await vi.advanceTimersByTimeAsync(2_000);

    expect(mocks.watch).not.toHaveBeenCalled();
  });

  it("does not install a watcher when stopped during initial stat", async () => {
    const viewer = logWindow();
    let finishStat!: (stats: { size: number }) => void;
    mocks.stat.mockReturnValueOnce(new Promise((resolve) => { finishStat = resolve; }));
    viewer.start();
    await vi.advanceTimersByTimeAsync(0);
    expect(mocks.stat).toHaveBeenCalled();

    viewer.stop();
    finishStat({ size: 0 });
    await vi.advanceTimersByTimeAsync(0);

    expect(mocks.watch).not.toHaveBeenCalled();
  });

  it("keeps the new owner's watcher when the old owner's retry was pending", async () => {
    const first = logWindow();
    const second = logWindow();
    mocks.exists.mockReturnValue(false);
    first.start();
    await vi.advanceTimersByTimeAsync(0);

    mocks.exists.mockReturnValue(true);
    second.start();
    await vi.advanceTimersByTimeAsync(0);
    expect(mocks.watch).toHaveBeenCalledOnce();

    first.stop();
    await vi.advanceTimersByTimeAsync(2_000);

    expect(mocks.unwatch).not.toHaveBeenCalled();
    expect(mocks.watch).toHaveBeenCalledOnce();
    second.stop();
    expect(mocks.unwatch).toHaveBeenCalledOnce();
  });

  it("drops bytes read after the subscription has stopped", async () => {
    const viewer = logWindow();
    let finishRead!: () => void;
    mocks.open.mockResolvedValue({
      read: (buffer: Buffer) => new Promise((resolve) => {
        finishRead = () => resolve({ bytesRead: buffer.write("line\n") });
      }),
      close: vi.fn(),
    });
    viewer.start();
    await vi.advanceTimersByTimeAsync(0);
    expect(mocks.watch).toHaveBeenCalledOnce();
    const onChange = mocks.watch.mock.calls[0][2];
    onChange({ size: 5 });
    await vi.advanceTimersByTimeAsync(0);

    viewer.stop();
    finishRead();
    await vi.advanceTimersByTimeAsync(0);

    expect(viewer.send).not.toHaveBeenCalled();
  });
});
