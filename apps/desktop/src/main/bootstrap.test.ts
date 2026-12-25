// @vitest-environment node
import { EventEmitter } from "node:events";
import { describe, expect, it, vi } from "vitest";
import {
  acquireDesktopSingleInstance,
  PROTOCOL,
  type DesktopLinkEvent,
  type DesktopSingleInstanceApp,
} from "./bootstrap";

class FakeApp extends EventEmitter implements DesktopSingleInstanceApp {
  isPackaged = false;
  calls: string[] = [];
  names: string[] = [];
  paths: Array<[string, string]> = [];
  protocols: string[][] = [];
  locked = true;
  quits = 0;

  constructor() {
    super();
  }
  getPath(name: string): string {
    this.calls.push(`getPath:${name}`);
    return name === "appData" ? "/appdata" : "/data";
  }
  setPath(name: string, path: string): void {
    this.calls.push(`setPath:${name}`);
    this.paths.push([name, path]);
  }
  setName(name: string): void {
    this.calls.push(`setName:${name}`);
    this.names.push(name);
  }
  setAsDefaultProtocolClient(protocol: string, path?: string, args?: string[]): boolean {
    this.calls.push(`protocol:${protocol}`);
    this.protocols.push([protocol, path ?? "", ...(args ?? [])]);
    return true;
  }
  getAppPath(): string {
    this.calls.push("getAppPath");
    return "/app";
  }
  requestSingleInstanceLock(): boolean {
    this.calls.push("requestSingleInstanceLock");
    return this.locked;
  }
  quit(): void {
    this.calls.push("quit");
    this.quits += 1;
  }
}

describe("acquireDesktopSingleInstance", () => {
  it("configures dev identity and protocol before taking the lock", () => {
    const app = new FakeApp();
    const gate = acquireDesktopSingleInstance(app, {
      isDev: true,
      defaultApp: true,
      execPath: "/electron",
      suffix: "7",
    });

    expect(gate).not.toBeNull();
    expect(app.names).toEqual(["Multica Canary 7"]);
    expect(app.paths).toEqual([["userData", "/appdata/Multica Canary 7"]]);
    expect(app.protocols).toEqual([["multica", "/electron", "/app"]]);
    expect(app.calls.indexOf("protocol:multica")).toBeLessThan(
      app.calls.indexOf("requestSingleInstanceLock"),
    );
  });

  it("pins production identity and registers the packaged protocol", () => {
    const app = new FakeApp();
    app.isPackaged = true;
    acquireDesktopSingleInstance(app, {
      isDev: false,
      defaultApp: false,
      execPath: "/electron",
    });
    expect(app.names).toEqual(["Multica"]);
    expect(app.paths).toEqual([]);
    expect(app.protocols).toEqual([[PROTOCOL, ""]]);
  });

  it("quits a second instance without registering link listeners", () => {
    const app = new FakeApp();
    app.locked = false;
    const gate = acquireDesktopSingleInstance(app, {
      isDev: false,
      defaultApp: false,
      execPath: "/electron",
    });
    expect(gate).toBeNull();
    expect(app.quits).toBe(1);
    expect(app.eventNames()).toEqual([]);
  });

  it("queues early links, replays them in order, and delivers later events live", () => {
    const app = new FakeApp();
    const gate = acquireDesktopSingleInstance(app, {
      isDev: false,
      defaultApp: false,
      execPath: "/electron",
    })!;
    const openUrl = (url: string) => {
      const event = { preventDefault: vi.fn() };
      app.emit("open-url", event, url);
      return event;
    };

    const early = openUrl("multica://open/issue?url=one");
    app.emit("second-instance", {}, ["multica.exe", "multica://open/issue?url=two"]);

    const seen: DesktopLinkEvent[] = [];
    gate.onEvent((event) => seen.push(event));
    expect(seen).toEqual([
      { type: "open-url", url: "multica://open/issue?url=one" },
      { type: "second-instance", argv: ["multica.exe", "multica://open/issue?url=two"] },
    ]);
    expect(early.preventDefault).toHaveBeenCalledTimes(1);

    const lateEvent = openUrl("multica://open/issue?url=three");
    expect(lateEvent.preventDefault).toHaveBeenCalledTimes(1);
    expect(seen.at(-1)).toEqual({
      type: "open-url",
      url: "multica://open/issue?url=three",
    });
  });
});
