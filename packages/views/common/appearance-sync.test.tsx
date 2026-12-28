import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render } from "@testing-library/react";
import {
  APPEARANCE_STORAGE_KEY,
  DEFAULT_APPEARANCE,
  DEFAULT_THEME_ID,
  INSTALLED_THEMES_STORAGE_KEY,
  MAX_INSTALLED_THEMES,
  findBuiltInTheme,
  useAppearanceStore,
  useInstalledThemesStore,
  useThemeFolderStatus,
  useThemeSafeMode,
} from "@multica/core/appearance";
import { AppearanceSync } from "./appearance-sync";

const html = () => document.documentElement;
const sheet = () => document.getElementById("multica-appearance");
const themeCss = () => document.getElementById("multica-theme-css");
const DEFAULT_CSS = findBuiltInTheme(DEFAULT_THEME_ID)!.css;

const PAPER = {
  apiVersion: 1,
  id: "paper",
  name: "Paper",
  css: '.theme-light { --page-canvas: #f6efdf; }\n[data-mc="content"] p { hyphens: auto; }',
} as const;

describe("AppearanceSync", () => {
  beforeEach(() => {
    localStorage.clear();
    sessionStorage.clear();
    useAppearanceStore.setState(DEFAULT_APPEARANCE);
    useInstalledThemesStore.setState({
      themes: [],
      folders: {},
      fromStore: {},
      legacyBuiltInsMigrated: false,
      legacyMigratedThemeId: null,
    });
    useThemeSafeMode.setState({ active: false });
  });
  afterEach(cleanup);

  it("leaves <html> untouched for the defaults", () => {
    render(<AppearanceSync />);
    expect(html().hasAttribute("data-theme")).toBe(false);
    expect(html().getAttribute("style") ?? "").toBe("");
    expect(sheet()).toBeNull();
    expect(themeCss()?.textContent).toBe(DEFAULT_CSS);
  });

  it("marks the mode on <html> for theme CSS, following the dark class", async () => {
    const { unmount } = render(<AppearanceSync />);
    expect(html().classList.contains("theme-light")).toBe(true);
    html().classList.add("dark");
    await act(async () => {});
    expect(html().classList.contains("theme-dark")).toBe(true);
    expect(html().classList.contains("theme-light")).toBe(false);
    html().classList.remove("dark");
    await act(async () => {});
    expect(html().classList.contains("theme-light")).toBe(true);
    unmount();
    expect(html().classList.contains("theme-light")).toBe(false);
  });

  it("marks the platform and window focus on <html>", () => {
    const { unmount } = render(<AppearanceSync />);
    expect(html().classList.contains("is-web")).toBe(true);
    act(() => {
      vi.spyOn(document, "hasFocus").mockReturnValue(false);
      window.dispatchEvent(new Event("blur"));
    });
    expect(html().classList.contains("is-focused")).toBe(false);
    act(() => {
      vi.spyOn(document, "hasFocus").mockReturnValue(true);
      window.dispatchEvent(new Event("focus"));
    });
    expect(html().classList.contains("is-focused")).toBe(true);
    unmount();
    expect(html().classList.contains("is-web")).toBe(false);
    expect(html().classList.contains("is-focused")).toBe(false);
  });

  it("migrates an active retired built-in theme synchronously on first mount with zero flash", () => {
    useAppearanceStore.setState({
      theme: "pop",
      themeOptions: { pop: { signal: "mint", "status-blocks": false } },
    });
    render(<AppearanceSync />);
    expect(html().getAttribute("data-theme")).toBe("pop");
    expect(html().getAttribute("data-theme-option-signal")).toBe("mint");
    expect(html().hasAttribute("data-theme-option-status-blocks")).toBe(false);
    expect(html().getAttribute("data-theme-option-outlined-chips")).toBe("on");
    expect(themeCss()?.textContent).toContain("--button-primary:");
    expect(useInstalledThemesStore.getState().themes.map((t) => t.id)).toEqual(["pop"]);
    expect(useInstalledThemesStore.getState().fromStore).toEqual({ pop: "1.0.0" });
    expect(useInstalledThemesStore.getState().legacyBuiltInsMigrated).toBe(true);
  });

  it("mirrors the theme, its options, type and density onto <html>", () => {
    const POP_FIXTURE = {
      apiVersion: 1 as const,
      id: "pop",
      name: "Pop",
      css: '.theme-light { --button-primary: #ffe047; }\n[data-mc="issue-group-header"] { box-shadow: none; }',
      options: [
        {
          id: "signal",
          type: "select" as const,
          label: "Signal",
          default: "yellow",
          choices: [
            { value: "yellow", label: "Yellow" },
            { value: "mint", label: "Mint" },
          ],
        },
        { id: "status-blocks", type: "toggle" as const, label: "Status blocks", default: true },
        { id: "outlined-chips", type: "toggle" as const, label: "Outlined chips", default: true },
      ],
    };
    const GITHUB_FIXTURE = {
      apiVersion: 1 as const,
      id: "github",
      name: "GitHub",
      css: ".theme-light { --page-canvas: #ffffff; }",
    };
    useInstalledThemesStore.setState({
      themes: [POP_FIXTURE, GITHUB_FIXTURE],
      folders: {},
      fromStore: { pop: "1.0.0", github: "1.0.0" },
      legacyBuiltInsMigrated: true,
    });
    render(<AppearanceSync />);
    act(() => {
      const { set, setThemeOption } = useAppearanceStore.getState();
      set({ theme: "pop", highContrast: true, uiFont: "serif", fontSize: 15, contentCjkFont: "serif", density: "comfortable" });
      setThemeOption("pop", "status-blocks", false);
    });
    expect(html().getAttribute("data-theme")).toBe("pop");
    expect(html().getAttribute("data-theme-option-signal")).toBe("yellow");
    expect(html().hasAttribute("data-theme-option-status-blocks")).toBe(false);
    expect(html().getAttribute("data-theme-option-outlined-chips")).toBe("on");
    expect(html().style.getPropertyValue("--font-ui")).toBe("var(--font-ui-serif)");
    expect(html().style.getPropertyValue("--font-content-cjk")).toBe("var(--font-cjk-serif)");
    expect(html().style.getPropertyValue("--font-scale")).toBe(String(15 / 14));
    expect(html().style.getPropertyValue("--issue-row-height")).toBe("42px");
    expect(html().style.getPropertyValue("--nav-item-height")).toBe("2rem");
    expect(themeCss()?.textContent).toContain("--button-primary:");
    expect(themeCss()?.textContent).toContain('[data-mc="issue-group-header"]');
    expect(sheet()?.textContent).toContain("--muted-foreground: color-mix(");

    act(() => useAppearanceStore.getState().set({ theme: "github" }));
    expect(html().hasAttribute("data-theme-option-signal")).toBe(false);
    expect(themeCss()?.textContent).not.toContain('[data-mc="issue-group-header"]');
    expect(themeCss()!.compareDocumentPosition(sheet()!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    act(() => useAppearanceStore.getState().reset());
    expect(html().hasAttribute("data-theme")).toBe(false);
    expect(html().style.getPropertyValue("--font-ui")).toBe("");
    expect(sheet()).toBeNull();
    expect(themeCss()?.textContent).toBe(DEFAULT_CSS);
  });

  it("keeps the adjustments after a theme stylesheet created later", () => {
    useInstalledThemesStore.setState({ themes: [PAPER], folders: {}, fromStore: {}, legacyBuiltInsMigrated: true });
    useAppearanceStore.setState({ highContrast: true });
    render(<AppearanceSync />);
    act(() => useAppearanceStore.getState().set({ theme: "paper" }));
    expect(themeCss()!.compareDocumentPosition(sheet()!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("applies an installed theme's CSS, and nothing of it in safe mode", () => {
    useInstalledThemesStore.setState({ themes: [PAPER] });
    useAppearanceStore.setState({ theme: "paper" });
    render(<AppearanceSync />);
    expect(html().getAttribute("data-theme")).toBe("paper");
    expect(themeCss()?.textContent).toContain("hyphens: auto");

    act(() => useThemeSafeMode.getState().enter());
    expect(html().hasAttribute("data-theme")).toBe(false);
    expect(themeCss()?.textContent).toBe(DEFAULT_CSS);
    expect(useAppearanceStore.getState().theme).toBe("paper");

    act(() => useThemeSafeMode.getState().exit());
    expect(html().getAttribute("data-theme")).toBe("paper");
  });

  it("clears everything when the product UI unmounts", () => {
    useAppearanceStore.setState({ theme: "pop", highContrast: true, codeFont: "system" });
    const { unmount } = render(<AppearanceSync />);
    expect(html().getAttribute("data-theme")).toBe("pop");
    expect(sheet()).not.toBeNull();
    unmount();
    expect(html().hasAttribute("data-theme")).toBe(false);
    expect(html().hasAttribute("data-theme-option-signal")).toBe(false);
    expect(html().style.getPropertyValue("--font-mono")).toBe("");
    expect(sheet()).toBeNull();
    expect(themeCss()).toBeNull();
  });

  it("follows changes saved by another window", async () => {
    render(<AppearanceSync />);
    localStorage.setItem(
      INSTALLED_THEMES_STORAGE_KEY,
      JSON.stringify({ state: { themes: [PAPER] }, version: 0 }),
    );
    localStorage.setItem(
      APPEARANCE_STORAGE_KEY,
      JSON.stringify({ state: { theme: "paper" }, version: 0 }),
    );
    await act(async () => {
      window.dispatchEvent(new StorageEvent("storage", { key: INSTALLED_THEMES_STORAGE_KEY }));
      window.dispatchEvent(new StorageEvent("storage", { key: APPEARANCE_STORAGE_KEY }));
    });
    expect(html().getAttribute("data-theme")).toBe("paper");
  });

  describe("on Desktop", () => {
    const encode = (text: string) => new TextEncoder().encode(text);
    const folder = (css: string, id = "paper") => [
      { path: "manifest.json", data: encode(JSON.stringify({ apiVersion: 1, id, name: id })) },
      { path: "theme.css", data: encode(css) },
    ];
    let onChange: () => void = () => {};
    const desktop = {
      readThemeFolder: vi.fn(),
      onThemeFolderChange: vi.fn((callback: () => void) => {
        onChange = callback;
        return () => {};
      }),
      openThemeFolder: vi.fn(),
      writeThemeFolder: vi.fn(),
    };
    beforeEach(() => {
      useInstalledThemesStore.setState({ folders: {} });
      useThemeFolderStatus.setState({ path: null, problems: [] });
      (window as unknown as { desktopAPI: unknown }).desktopAPI = desktop;
    });
    afterEach(() => {
      delete (window as unknown as { desktopAPI?: unknown }).desktopAPI;
    });

    it("applies themes from the themes folder and re-reads it when it changes", async () => {
      desktop.readThemeFolder.mockResolvedValue({
        path: "/data/themes",
        entries: [
          { folder: "paper", files: folder(".theme-light { --page-canvas: #fffdf8; }") },
          { folder: "huge", error: "A theme can be at most 1024 KB and 64 files" },
        ],
      });
      useAppearanceStore.setState({ theme: "paper" });
      render(<AppearanceSync />);
      await vi.waitFor(() => expect(html().getAttribute("data-theme")).toBe("paper"));
      expect(themeCss()?.textContent).toContain("#fffdf8");
      expect(useInstalledThemesStore.getState().folders).toEqual({ paper: "paper" });
      expect(useThemeFolderStatus.getState()).toEqual({
        path: "/data/themes",
        problems: [{ folder: "huge", errors: ["A theme can be at most 1024 KB and 64 files"] }],
      });

      desktop.readThemeFolder.mockResolvedValue({
        path: "/data/themes",
        entries: [{ folder: "paper", files: folder(".theme-light { --page-canvas: #f0f0ff; }") }],
      });
      await act(async () => onChange());
      await vi.waitFor(() => expect(themeCss()?.textContent).toContain("#f0f0ff"));
      expect(useThemeFolderStatus.getState().problems).toEqual([]);

      desktop.readThemeFolder.mockResolvedValue({ path: "/data/themes", entries: [] });
      await act(async () => onChange());
      await vi.waitFor(() => expect(html().hasAttribute("data-theme")).toBe(false));
    });

    it("lists a new folder theme without switching to it, and applies saves to the theme in use", async () => {
      const paper = (canvas: string) => ({ folder: "paper", files: folder(`.theme-light { --page-canvas: ${canvas}; }`) });
      const dusk = { folder: "dusk", files: folder(".theme-light { --page-canvas: #2a2438; }", "dusk") };
      desktop.readThemeFolder.mockResolvedValue({ path: "/data/themes", entries: [paper("#fffdf8")] });
      useAppearanceStore.setState({ theme: "paper" });
      render(<AppearanceSync />);
      await vi.waitFor(() => expect(themeCss()?.textContent).toContain("#fffdf8"));

      desktop.readThemeFolder.mockResolvedValue({ path: "/data/themes", entries: [paper("#fffdf8"), dusk] });
      await act(async () => onChange());
      await vi.waitFor(() => expect(useInstalledThemesStore.getState().folders).toHaveProperty("dusk"));
      expect(useAppearanceStore.getState().theme).toBe("paper");
      expect(html().getAttribute("data-theme")).toBe("paper");

      desktop.readThemeFolder.mockResolvedValue({ path: "/data/themes", entries: [paper("#f0f0ff"), dusk] });
      await act(async () => onChange());
      await vi.waitFor(() => expect(themeCss()?.textContent).toContain("#f0f0ff"));
      expect(html().getAttribute("data-theme")).toBe("paper");
    });

    it("keeps a migrated legacy Pop theme and its options active when the themes folder already has 20 themes", async () => {
      const entries = Array.from({ length: MAX_INSTALLED_THEMES }, (_, i) => {
        const id = `folder-${i + 1}`;
        return { folder: id, files: folder(".theme-light { --page-canvas: #fffdf8; }", id) };
      });
      desktop.readThemeFolder.mockResolvedValue({ path: "/data/themes", entries });
      useAppearanceStore.setState({
        theme: "pop",
        themeOptions: { pop: { signal: "mint", "status-blocks": false } },
      });

      const { unmount } = render(<AppearanceSync />);
      await vi.waitFor(() => expect(Object.keys(useInstalledThemesStore.getState().folders)).toHaveLength(MAX_INSTALLED_THEMES));
      expect(html().getAttribute("data-theme")).toBe("pop");
      expect(html().getAttribute("data-theme-option-signal")).toBe("mint");
      expect(html().hasAttribute("data-theme-option-status-blocks")).toBe(false);
      expect(useInstalledThemesStore.getState().fromStore).toEqual({ pop: "1.0.0" });
      unmount();

      // Simulate restart: rehydrate from localStorage and remount with the same 20 folder entries.
      await useInstalledThemesStore.persist.rehydrate();
      render(<AppearanceSync />);
      await vi.waitFor(() => expect(Object.keys(useInstalledThemesStore.getState().folders)).toHaveLength(MAX_INSTALLED_THEMES));
      expect(html().getAttribute("data-theme")).toBe("pop");
      expect(html().getAttribute("data-theme-option-signal")).toBe("mint");
      expect(html().hasAttribute("data-theme-option-status-blocks")).toBe(false);
      expect(useInstalledThemesStore.getState().fromStore).toEqual({ pop: "1.0.0" });
    });
  });
});
