// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { MenuItemConstructorOptions } from "electron";

const electronMock = vi.hoisted(() => ({
  buildFromTemplate: vi.fn((template: MenuItemConstructorOptions[]) => ({
    template,
  })),
  setApplicationMenu: vi.fn(),
}));

vi.mock("electron", () => ({
  Menu: {
    buildFromTemplate: electronMock.buildFromTemplate,
    setApplicationMenu: electronMock.setApplicationMenu,
  },
}));

import {
  buildApplicationMenuTemplate,
  setupApplicationMenu,
  type BuildApplicationMenuOptions,
} from "./app-menu";
import { DEV_TOOLBAR_MENU_LABEL } from "./dev-toolbar-toggle";

function flatten(items: MenuItemConstructorOptions[]): MenuItemConstructorOptions[] {
  const out: MenuItemConstructorOptions[] = [];
  for (const item of items) {
    out.push(item);
    if (Array.isArray(item.submenu)) {
      out.push(...flatten(item.submenu));
    }
  }
  return out;
}

function makeOptions(
  overrides: Partial<BuildApplicationMenuOptions> = {},
): BuildApplicationMenuOptions {
  return {
    platform: "darwin",
    appName: "Multica",
    locale: "en",
    isDev: false,
    updateState: { status: "idle" },
    onCommand: vi.fn(),
    onOpenSettings: vi.fn(),
    onNewWindow: vi.fn(),
    onCloseTab: vi.fn(),
    onZoom: vi.fn(),
    onCheckForUpdates: vi.fn(),
    onInstallUpdate: vi.fn(),
    onOpenDocs: vi.fn(),
    onReportIssue: vi.fn(),
    ...overrides,
  };
}

beforeEach(() => {
  electronMock.buildFromTemplate.mockClear();
  electronMock.setApplicationMenu.mockClear();
});

describe("buildApplicationMenuTemplate", () => {
  it("omits Electron default Reload and DevTools in production builds", () => {
    const template = buildApplicationMenuTemplate(makeOptions({ isDev: false }));
    const all = flatten(template);

    expect(
      all.some((i) => i.role === "reload" || i.role === "forceReload"),
    ).toBe(false);
    expect(
      all.some(
        (i) =>
          typeof i.accelerator === "string" &&
          i.accelerator.toLowerCase().includes("+r"),
      ),
    ).toBe(false);
    expect(all.some((i) => i.role === "toggleDevTools")).toBe(false);
  });

  it("includes Toggle Developer Tools and Dev Toolbar checkbox only in dev", () => {
    const onToggle = vi.fn();
    const template = buildApplicationMenuTemplate(
      makeOptions({
        isDev: true,
        devToolbar: { visible: true, onToggle },
      }),
    );
    const all = flatten(template);

    expect(all.some((i) => i.role === "toggleDevTools")).toBe(true);
    const devToolbarItem = all.find((i) => i.label === DEV_TOOLBAR_MENU_LABEL);
    expect(devToolbarItem).toMatchObject({ type: "checkbox", checked: true });
    devToolbarItem?.click?.(
      { checked: false } as Electron.MenuItem,
      undefined,
      {} as Electron.KeyboardEvent,
    );
    expect(onToggle).toHaveBeenCalledWith(false);
  });

  it("wires tab, window, settings, update, and non-double-firing renderer shortcuts", () => {
    const opts = makeOptions({ platform: "darwin", locale: "en" });
    const template = buildApplicationMenuTemplate(opts);
    const all = flatten(template);

    const newTab = all.find((i) => i.accelerator === "CmdOrCtrl+T");
    const reopen = all.find((i) => i.accelerator === "CmdOrCtrl+Shift+T");
    const newWindow = all.find((i) => i.accelerator === "CmdOrCtrl+Shift+N");
    const settings = all.find((i) => i.accelerator === "CmdOrCtrl+,");
    const palette = all.find((i) => i.accelerator === "CmdOrCtrl+K");
    const sidebar = all.find((i) => i.accelerator === "CmdOrCtrl+B");
    const workflows = all.find((i) => i.label === "Workflows");
    const updates = all.find((i) => i.label === "Check for Updates…");

    expect(newTab).toBeDefined();
    expect(reopen).toBeDefined();
    expect(newWindow).toBeDefined();
    expect(settings).toBeDefined();
    expect(palette?.registerAccelerator).toBe(false);
    expect(sidebar?.registerAccelerator).toBe(false);
    expect(workflows).toBeDefined();
    expect(updates).toBeDefined();

    newTab?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    reopen?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    newWindow?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    settings?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    palette?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    workflows?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    updates?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);

    expect(opts.onCommand).toHaveBeenCalledWith("new-tab");
    expect(opts.onCommand).toHaveBeenCalledWith("reopen-closed-tab");
    expect(opts.onCommand).toHaveBeenCalledWith("open-command-palette");
    expect(opts.onCommand).toHaveBeenCalledWith("go-workflows");
    expect(opts.onNewWindow).toHaveBeenCalledTimes(1);
    expect(opts.onOpenSettings).toHaveBeenCalledTimes(1);
    expect(opts.onCheckForUpdates).toHaveBeenCalledTimes(1);
  });

  it("localizes Workflows in the zh-Hans Go menu", () => {
    const template = buildApplicationMenuTemplate(
      makeOptions({ platform: "darwin", locale: "zh-Hans" }),
    );
    const goMenu = template.find((i) => i.label === "前往");
    expect(Array.isArray(goMenu?.submenu)).toBe(true);
    const goItems = goMenu?.submenu as MenuItemConstructorOptions[];
    expect(goItems.some((i) => i.label === "工作流")).toBe(true);
  });

  it("switches Check for Updates to Restart to Update when a package is downloaded", () => {
    const opts = makeOptions({
      updateState: { status: "downloaded", version: "0.14.2" },
    });
    const all = flatten(buildApplicationMenuTemplate(opts));
    const installItem = all.find((i) => i.label === "Restart to Update (v0.14.2)…");
    expect(installItem).toBeDefined();

    installItem?.click?.({} as Electron.MenuItem, undefined, {} as Electron.KeyboardEvent);
    expect(opts.onInstallUpdate).toHaveBeenCalledTimes(1);
  });

  it("omits macOS appMenu on Windows/Linux and keeps Settings and Updates accessible", () => {
    const template = buildApplicationMenuTemplate(
      makeOptions({ platform: "win32", locale: "zh-Hans" }),
    );
    expect(template.some((i) => i.role === "appMenu")).toBe(false);
    const all = flatten(template);
    expect(all.some((i) => i.label === "设置…" && i.accelerator === "CmdOrCtrl+,")).toBe(true);
    expect(all.some((i) => i.label === "检查更新…")).toBe(true);
  });
});

describe("setupApplicationMenu", () => {
  it("rebuilds when locale or downloaded update state changes", () => {
    const controller = setupApplicationMenu({
      platform: "darwin",
      appName: "Multica",
      initialLocale: "en",
      isDev: false,
      onCommand: vi.fn(),
      onOpenSettings: vi.fn(),
      onNewWindow: vi.fn(),
      onCloseTab: vi.fn(),
      onZoom: vi.fn(),
      onCheckForUpdates: vi.fn(),
      onInstallUpdate: vi.fn(),
      onOpenDocs: vi.fn(),
      onReportIssue: vi.fn(),
    });

    expect(electronMock.setApplicationMenu).toHaveBeenCalledTimes(1);

    // Same resolved locale is a no-op.
    controller.setLocale("en-US");
    expect(electronMock.setApplicationMenu).toHaveBeenCalledTimes(1);

    controller.setLocale("zh-Hans");
    expect(electronMock.setApplicationMenu).toHaveBeenCalledTimes(2);

    controller.setUpdateState({ status: "downloaded", version: "1.2.3" });
    expect(electronMock.setApplicationMenu).toHaveBeenCalledTimes(3);
  });
});
