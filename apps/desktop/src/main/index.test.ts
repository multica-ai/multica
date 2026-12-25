// @vitest-environment node
import { EventEmitter } from "node:events";
import { afterEach, describe, expect, it, vi } from "vitest";

const state = vi.hoisted(() => ({
  app: null as any,
  moduleLoaded: 0,
  starts: [] as unknown[],
}));

vi.mock("electron", () => ({ get app() { return state.app; } }));
vi.mock("./desktop-app", () => {
  state.moduleLoaded += 1;
  return {
    startDesktopApp: (input: unknown) => {
      state.starts.push(input);
    },
  };
});

function makeFakeApp(locked: boolean) {
  const app = new EventEmitter() as EventEmitter & Record<string, unknown>;
  app.isPackaged = true;
  app.calls = [] as string[];
  app.names = [] as string[];
  app.paths = [] as unknown[];
  app.protocols = [] as unknown[];
  app.quits = 0;
  app.getPath = () => "/appdata";
  app.setPath = (name: string, path: string) => (app.paths as unknown[]).push([name, path]);
  app.setName = (name: string) => (app.names as string[]).push(name);
  app.getAppPath = () => "/app";
  app.setAsDefaultProtocolClient = (...args: unknown[]) => {
    (app.protocols as unknown[]).push(args);
    return true;
  };
  app.requestSingleInstanceLock = () => locked;
  app.quit = () => {
    app.quits = (app.quits as number) + 1;
  };
  return app;
}

const originalArgv = process.argv;

afterEach(() => {
  process.argv = originalArgv;
  state.app = null;
  state.moduleLoaded = 0;
  state.starts = [];
});

describe("desktop main entry", () => {
  it("quits a second instance without loading the app bundle", async () => {
    vi.resetModules();
    const app = makeFakeApp(false);
    state.app = app;
    process.argv = ["electron", "multica://open/issue?url=test"];

    await import("./index");
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(app.quits).toBe(1);
    expect(state.moduleLoaded).toBe(0);
    expect(state.starts).toEqual([]);
  });

  it("loads the app bundle on the primary instance and forwards the cold-start link", async () => {
    vi.resetModules();
    const app = makeFakeApp(true);
    state.app = app;
    const link = "multica://open/issue?url=test";
    process.argv = ["electron", link];

    await import("./index");
    await vi.waitFor(() => expect(state.starts).toHaveLength(1));

    expect(app.quits).toBe(0);
    expect(state.moduleLoaded).toBe(1);
    expect(state.starts[0]).toMatchObject({ coldStartDeepLink: link });
    expect(state.starts[0]).toMatchObject({ linkGate: expect.any(Object) });
  });
});
