// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// The main entry runs in every process the OS starts for a multica:// link.
// On Windows and Linux that is a brand-new process per link, which only needs
// to hand the link to the running instance and quit. These tests pin that the
// hand-off path never loads the main application module.

const ctx = vi.hoisted(() => ({
  calls: [] as string[],
  gotLock: true,
  isPackaged: true,
  mainAppLoaded: false,
}));

vi.mock("electron", () => ({
  app: {
    get isPackaged() {
      return ctx.isPackaged;
    },
    setName: (name: string) => ctx.calls.push(`setName:${name}`),
    getPath: (name: string) => `/fake/${name}`,
    setPath: (name: string, value: string) =>
      ctx.calls.push(`setPath:${name}:${value}`),
    requestSingleInstanceLock: () => {
      ctx.calls.push("requestSingleInstanceLock");
      return ctx.gotLock;
    },
    quit: () => ctx.calls.push("quit"),
  },
}));

async function loadEntry(): Promise<void> {
  await import("./index");
  // The entry hands off to the main app through a dynamic import; let it settle.
  await vi.dynamicImportSettled();
}

describe("desktop main entry", () => {
  beforeEach(() => {
    vi.resetModules();
    // Registered per test: a hoisted vi.mock factory runs only once per file.
    vi.doMock("./main-app", () => {
      ctx.mainAppLoaded = true;
      return {};
    });
    ctx.calls = [];
    ctx.gotLock = true;
    ctx.isPackaged = true;
    ctx.mainAppLoaded = false;
    delete process.env.DESKTOP_APP_SUFFIX;
  });

  afterEach(() => {
    delete process.env.DESKTOP_APP_SUFFIX;
  });

  it("quits a second instance without loading the main app", async () => {
    ctx.gotLock = false;

    await loadEntry();

    expect(ctx.calls).toEqual([
      "setName:Multica",
      "requestSingleInstanceLock",
      "quit",
    ]);
    expect(ctx.mainAppLoaded).toBe(false);
  });

  it("loads the main app once it holds the single-instance lock", async () => {
    await loadEntry();

    expect(ctx.calls).toEqual(["setName:Multica", "requestSingleInstanceLock"]);
    expect(ctx.mainAppLoaded).toBe(true);
  });

  it("isolates dev builds before taking the lock", async () => {
    ctx.isPackaged = false;
    process.env.DESKTOP_APP_SUFFIX = "wt2";

    await loadEntry();

    expect(ctx.calls).toEqual([
      "setName:Multica Canary wt2",
      "setPath:userData:/fake/appData/Multica Canary wt2",
      "requestSingleInstanceLock",
    ]);
    expect(ctx.mainAppLoaded).toBe(true);
  });
});
