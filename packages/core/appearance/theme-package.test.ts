// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest";
import { activeTheme, DEFAULT_APPEARANCE, useAppearanceStore } from "./index";
import {
  INSTALLED_THEMES_STORAGE_KEY,
  MAX_INSTALLED_THEMES,
  findTheme,
  migrateLegacyBuiltInTheme,
  useInstalledThemesStore,
} from "./installed-themes";
import { LEGACY_BUILT_IN_THEME_VERSION } from "./legacy-built-in-themes";
import { readZip, writeZip } from "./theme-archive";
import { parseStoredTheme, parseTheme, themeCss, themeFromFiles } from "./theme-package";

const FONT = "data:font/woff2;base64,d09GMgABAAAAAA==";
const FONT_BYTES = Uint8Array.from(atob("d09GMgABAAAAAA=="), (c) => c.charCodeAt(0));

const manifest = {
  apiVersion: 1,
  id: "paper",
  name: "Paper",
  author: "Someone",
  version: "1.2.0",
  options: [
    { id: "header", type: "select", label: { en: "Headers", "zh-Hans": "分组标题" }, default: "block", choices: [
      { value: "flat", label: "Flat" },
      { value: "block", label: "Block", swatch: "oklch(0.8 0.1 90)" },
    ] },
    { id: "hyphens", type: "toggle", label: "Hyphenate", default: true },
  ],
  extra: "ignored",
};
const css = [
  '@font-face { font-family: "Paper Serif"; src: url(fonts/serif.woff2); }',
  ".theme-light { --page-canvas: #f6efdf; --font-content-latin: \"Paper Serif\", serif; }",
  ".theme-dark { --page-canvas: oklch(0.2 0.01 60); }",
  ':root[data-theme-option-hyphens] [data-mc="content"] p { hyphens: auto; }',
].join("\n");
const paper = { manifest, css, assets: { "fonts/serif.woff2": FONT } };

const encode = (text: string) => new TextEncoder().encode(text);

describe("parseTheme", () => {
  it("rebuilds a valid package from what passes validation", () => {
    const result = parseTheme(paper);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.theme).toMatchObject({ id: "paper", name: "Paper", author: "Someone", version: "1.2.0", css });
    expect(result.theme).not.toHaveProperty("extra");
    expect(result.theme.options).toHaveLength(2);
    expect(themeCss(result.theme)).toContain(`url("${FONT}")`);
  });

  it("lists every problem instead of stopping at the first", () => {
    const result = parseTheme({
      manifest: {
        apiVersion: 2,
        id: "Bad Id",
        options: [{ id: "x", type: "select", label: "X", choices: [{ value: "a", label: "A" }] }],
      },
      css: "body { background: url(https://evil.test); }",
      assets: { "../x.woff2": FONT, "y.png": "https://evil.test/y.png" },
    });
    expect(result.ok).toBe(false);
    if (result.ok) return;
    const errors = result.errors.join("\n");
    expect(errors).toMatch(/apiVersion/);
    expect(errors).toMatch(/^id must/m);
    expect(errors).toMatch(/name is required/);
    expect(errors).toMatch(/theme\.css line 1/);
    expect(errors).toMatch(/"\.\.\/x\.woff2" must be/);
    expect(errors).toMatch(/"y\.png" must be/);
    expect(errors).toMatch(/at least two/);
  });

  it("reads every option type and rejects ones it cannot render", () => {
    const options = [
      { id: "look", type: "heading", label: "Look" },
      { id: "paper-color", type: "color", label: "Paper", default: { light: "#f6efdf", dark: "#1d1b16" } },
      { id: "ink", type: "color", label: "Ink", default: "#222" },
      { id: "page-width", type: "slider", label: "Width", default: 46, min: 30, max: 60, step: 2, unit: "rem" },
      { id: "line-height", type: "number", label: "Leading", default: 1.6, step: 0.05 },
      { id: "h1-style", type: "text", label: "H1 style", default: "italic" },
      { id: "h1-font", type: "font", label: "H1 font", default: '"Paper Serif", serif' },
      { id: "rule", type: "variable-select", label: "Rule", default: "2px", choices: [
        { value: "1px", label: "Thin" },
        { value: "2px", label: "Thick" },
      ] },
      { id: "bad-color", type: "color", label: "Bad", default: "red" },
      { id: "bad-slider", type: "slider", label: "Bad", default: 1 },
      { id: "bad-unit", type: "number", label: "Bad", default: 1, unit: "px;" },
      { id: "bad-text", type: "text", label: "Bad", default: "x; } body { display: none" },
    ];
    const result = parseTheme({ ...paper, manifest: { ...manifest, options } });
    expect(result.ok).toBe(false);
    if (result.ok) return;
    expect(result.errors.filter((e) => /^Option "bad-/.test(e))).toHaveLength(4);
    const good = parseTheme({ ...paper, manifest: { ...manifest, options: options.slice(0, 8) } });
    expect(good.ok && good.theme.options?.map((o) => o.type)).toEqual([
      "heading", "color", "color", "slider", "number", "text", "font", "variable-select",
    ]);
    expect(good.ok && good.theme.options?.[2]).toMatchObject({ default: { light: "#222", dark: "#222" } });
  });

  it("needs a theme.css and refuses to shadow Default, while allowing retired built-in ids", () => {
    expect(parseTheme({ manifest, css: undefined }).ok).toBe(false);
    expect(parseTheme({ ...paper, manifest: { ...manifest, id: "default" } }).ok).toBe(false);
    for (const id of ["pop", "github", "blueprint", "notion"]) {
      expect(parseTheme({ ...paper, manifest: { ...manifest, id } }).ok).toBe(true);
    }
  });

  it("rejects packages over the size limit", () => {
    expect(parseTheme({ ...paper, css: `/* ${"x".repeat(1024 * 1024)} */` }).ok).toBe(false);
  });
});

describe("themeFromFiles", () => {
  it("reads a theme folder, wrapped in a top-level folder or not", () => {
    const files = [
      { path: "paper/manifest.json", data: encode(JSON.stringify(manifest)) },
      { path: "paper/theme.css", data: encode(css) },
      { path: "paper/fonts/serif.woff2", data: FONT_BYTES },
      { path: "paper/README.md", data: encode("# Paper") },
      { path: "__MACOSX/paper/._theme.css", data: encode("junk") },
    ];
    const result = themeFromFiles(files);
    expect(result.ok && result.theme.assets).toEqual({ "fonts/serif.woff2": FONT });
    const flat = themeFromFiles(files.map((f) => ({ ...f, path: f.path.replace(/^paper\//, "") })));
    expect(flat.ok).toBe(true);
  });

  it("explains what is missing", () => {
    expect(themeFromFiles([{ path: "theme.css", data: encode(css) }])).toEqual({
      ok: false,
      errors: ["manifest.json is missing"],
    });
    expect(themeFromFiles([{ path: "manifest.json", data: encode("{") }])).toEqual({
      ok: false,
      errors: ["manifest.json is not valid JSON"],
    });
  });
});

/** A minimal zip writer for the reader to read. */
async function zip(
  entries: { path: string; data: Uint8Array; deflate: boolean; declaredSize?: number }[],
): Promise<Uint8Array> {
  const chunks: Uint8Array[] = [];
  const central: Uint8Array[] = [];
  let offset = 0;
  for (const entry of entries) {
    const body = entry.deflate
      ? new Uint8Array(
          await new Response(
            new ReadableStream<Uint8Array>({
              start(controller) {
                controller.enqueue(entry.data);
                controller.close();
              },
            }).pipeThrough(new CompressionStream("deflate-raw") as ReadableWritablePair<Uint8Array, Uint8Array>),
          ).arrayBuffer(),
        )
      : entry.data;
    const name = encode(entry.path);
    const local = new DataView(new ArrayBuffer(30));
    local.setUint32(0, 0x04034b50, true);
    local.setUint16(8, entry.deflate ? 8 : 0, true);
    local.setUint32(18, body.length, true);
    local.setUint32(22, entry.declaredSize ?? entry.data.length, true);
    local.setUint16(26, name.length, true);
    const header = new DataView(new ArrayBuffer(46));
    header.setUint32(0, 0x02014b50, true);
    header.setUint16(10, entry.deflate ? 8 : 0, true);
    header.setUint32(20, body.length, true);
    header.setUint32(24, entry.declaredSize ?? entry.data.length, true);
    header.setUint16(28, name.length, true);
    header.setUint32(42, offset, true);
    chunks.push(new Uint8Array(local.buffer), name, body);
    central.push(new Uint8Array(header.buffer), name);
    offset += 30 + name.length + body.length;
  }
  const size = central.reduce((n, c) => n + c.length, 0);
  const end = new DataView(new ArrayBuffer(22));
  end.setUint32(0, 0x06054b50, true);
  end.setUint16(10, entries.length, true);
  end.setUint32(12, size, true);
  end.setUint32(16, offset, true);
  const all = [...chunks, ...central, new Uint8Array(end.buffer)];
  const out = new Uint8Array(all.reduce((n, c) => n + c.length, 0));
  let at = 0;
  for (const chunk of all) {
    out.set(chunk, at);
    at += chunk.length;
  }
  return out;
}

describe("readZip", () => {
  it("reads stored and deflated entries", async () => {
    const bytes = await zip([
      { path: "paper/manifest.json", data: encode(JSON.stringify(manifest)), deflate: true },
      { path: "paper/theme.css", data: encode(css), deflate: false },
      { path: "paper/fonts/serif.woff2", data: FONT_BYTES, deflate: true },
    ]);
    const result = await readZip(bytes, 1024 * 1024);
    expect(result).toMatchObject({ ok: true });
    if (!result.ok) return;
    expect(themeFromFiles(result.files).ok).toBe(true);
  });

  it("reads back what writeZip writes, UTF-8 names included", async () => {
    const files = [
      { path: "manifest.json", data: encode(JSON.stringify(manifest)) },
      { path: "theme.css", data: encode(css) },
      { path: "fonts/文楷.woff2", data: FONT_BYTES },
    ];
    const result = await readZip(writeZip(files), 1024 * 1024);
    const plain = (list: { path: string; data: Uint8Array }[]) => list.map((f) => [f.path, Array.from(f.data)]);
    expect(result.ok && plain(result.files)).toEqual(plain(files));
  });

  it("stops at the size limit and rejects what is not a zip", async () => {
    const bytes = await zip([{ path: "big.css", data: encode("x".repeat(4096)), deflate: true }]);
    expect(await readZip(bytes, 1024)).toMatchObject({ ok: false });
    expect(await readZip(encode("not a zip at all, just some text"), 1024)).toEqual({
      ok: false,
      error: "Not a zip file",
    });
  });

  it("does not inflate an entry past the size it declares", async () => {
    const bytes = await zip([{ path: "theme.css", data: new Uint8Array(4 * 1024 * 1024).fill(65), deflate: true, declaredSize: 1 }]);
    const Native = globalThis.DecompressionStream;
    let inflated = 0;
    vi.stubGlobal(
      "DecompressionStream",
      class {
        readable: ReadableStream<Uint8Array>;
        writable: WritableStream<Uint8Array>;
        constructor(format: CompressionFormat) {
          const inner = new Native(format) as ReadableWritablePair<Uint8Array, Uint8Array>;
          this.writable = inner.writable;
          this.readable = inner.readable.pipeThrough(
            new TransformStream<Uint8Array, Uint8Array>({
              transform(chunk, controller) {
                inflated += chunk.length;
                controller.enqueue(chunk);
              },
            }),
          );
        }
      },
    );
    try {
      expect(await readZip(bytes, 1024 * 1024)).toEqual({ ok: false, error: "The zip file is damaged" });
    } finally {
      vi.unstubAllGlobals();
    }
    expect(inflated).toBeLessThan(256 * 1024);
  });

  it("rejects a stored entry whose length is not the size it declares", async () => {
    const bytes = await zip([{ path: "theme.css", data: encode("x".repeat(64)), deflate: false, declaredSize: 8 }]);
    expect(await readZip(bytes, 1024 * 1024)).toEqual({ ok: false, error: "The zip file is damaged" });
  });
});

describe("installed themes", () => {
  beforeEach(() => {
    localStorage.clear();
    useInstalledThemesStore.setState({
      themes: [],
      folders: {},
      fromStore: {},
      legacyBuiltInsMigrated: false,
      legacyMigratedThemeId: null,
    });
  });

  const theme = (id: string, version = "1.0.0") => {
    const parsed = parseTheme({ ...paper, manifest: { ...manifest, id, version } });
    if (!parsed.ok) throw new Error("fixture");
    return parsed.theme;
  };
  const ids = () => useInstalledThemesStore.getState().themes.map((t) => `${t.id}@${t.version}`);

  it("mirrors the themes folder next to imported themes", () => {
    const { install, syncFolder } = useInstalledThemesStore.getState();
    install(theme("imported"));
    syncFolder([
      { folder: "paper", result: { ok: true, theme: theme("paper") } },
      { folder: "ink.zip", result: { ok: true, theme: theme("ink") } },
    ]);
    expect(ids()).toEqual(["imported@1.0.0", "paper@1.0.0", "ink@1.0.0"]);
    expect(useInstalledThemesStore.getState().folders).toEqual({ paper: "paper", ink: "ink.zip" });

    syncFolder([{ folder: "paper", result: { ok: true, theme: theme("paper", "1.1.0") } }]);
    expect(ids()).toEqual(["imported@1.0.0", "paper@1.1.0"]);
  });

  it("keeps a folder theme's last good version while its files fail the checks", () => {
    const { syncFolder } = useInstalledThemesStore.getState();
    syncFolder([{ folder: "paper", result: { ok: true, theme: theme("paper") } }]);
    syncFolder([{ folder: "paper", result: { ok: false, errors: ["theme.css line 1: @import is not allowed"] } }]);
    expect(ids()).toEqual(["paper@1.0.0"]);
    syncFolder([]);
    expect(ids()).toEqual([]);
  });

  it("lets the folder take over an imported theme with the same id, and an import take it back", () => {
    const { install, syncFolder } = useInstalledThemesStore.getState();
    install(theme("paper"));
    syncFolder([{ folder: "paper", result: { ok: true, theme: theme("paper", "2.0.0") } }]);
    expect(ids()).toEqual(["paper@2.0.0"]);
    install(theme("paper", "3.0.0"));
    expect(useInstalledThemesStore.getState().folders).toEqual({});
    syncFolder([]);
    expect(ids()).toEqual(["paper@3.0.0"]);
  });

  it("installs, replaces by id and uninstalls", () => {
    const parsed = parseTheme(paper);
    if (!parsed.ok) throw new Error("fixture");
    const { install, uninstall } = useInstalledThemesStore.getState();
    install(parsed.theme);
    install({ ...parsed.theme, version: "1.3.0" });
    expect(useInstalledThemesStore.getState().themes).toHaveLength(1);
    expect(findTheme("paper")?.version).toBe("1.3.0");
    uninstall("paper");
    expect(findTheme("paper")).toBeUndefined();
  });

  it("checks stored packages again when loading them", async () => {
    const stored = { ...manifest, css, assets: paper.assets };
    expect(parseStoredTheme(stored).ok).toBe(true);
    localStorage.setItem(
      INSTALLED_THEMES_STORAGE_KEY,
      JSON.stringify({
        state: { themes: [stored, { ...stored, id: "tampered", css: "body { background: url(https://evil.test); }" }] },
        version: 0,
      }),
    );
    await useInstalledThemesStore.persist.rehydrate();
    expect(useInstalledThemesStore.getState().themes.map((t) => t.id)).toEqual(["paper"]);
  });

  it("drops stored folder links to themes that are not installed", async () => {
    const stored = { ...manifest, css, assets: paper.assets };
    localStorage.setItem(
      INSTALLED_THEMES_STORAGE_KEY,
      JSON.stringify({ state: { themes: [stored], folders: { paper: "paper", gone: "gone", bad: 3 } }, version: 0 }),
    );
    await useInstalledThemesStore.persist.rehydrate();
    expect(useInstalledThemesStore.getState().folders).toEqual({ paper: "paper" });
  });

  describe("legacy built-in migration", () => {
    it("migrates an active retired built-in theme into store-installed storage synchronously", async () => {
      expect(migrateLegacyBuiltInTheme("pop")).toBe(true);
      const state = useInstalledThemesStore.getState();
      expect(state.legacyBuiltInsMigrated).toBe(true);
      expect(state.themes.map((t) => t.id)).toEqual(["pop"]);
      expect(state.fromStore).toEqual({ pop: LEGACY_BUILT_IN_THEME_VERSION });
      expect(findTheme("pop")?.options?.length).toBeGreaterThan(0);

      // Persists and passes stored-package validation on reload.
      await useInstalledThemesStore.persist.rehydrate();
      expect(useInstalledThemesStore.getState().themes.map((t) => t.id)).toEqual(["pop"]);
      expect(useInstalledThemesStore.getState().fromStore).toEqual({ pop: LEGACY_BUILT_IN_THEME_VERSION });
      expect(useInstalledThemesStore.getState().legacyBuiltInsMigrated).toBe(true);
    });

    it("never resurrects a retired theme after removal or on fresh installs", () => {
      expect(migrateLegacyBuiltInTheme("default")).toBe(false);
      expect(useInstalledThemesStore.getState().themes).toEqual([]);
      expect(useInstalledThemesStore.getState().legacyBuiltInsMigrated).toBe(true);
      // Even if active theme later points to "pop" (e.g. deleted folder theme), do not re-seed legacy Pop.
      expect(migrateLegacyBuiltInTheme("pop")).toBe(false);
      expect(useInstalledThemesStore.getState().themes).toEqual([]);

      // Also verify uninstalling a migrated theme does not re-seed it.
      useInstalledThemesStore.setState({ themes: [], folders: {}, fromStore: {}, legacyBuiltInsMigrated: false });
      expect(migrateLegacyBuiltInTheme("github")).toBe(true);
      useInstalledThemesStore.getState().uninstall("github");
      expect(migrateLegacyBuiltInTheme("github")).toBe(false);
      expect(useInstalledThemesStore.getState().themes).toEqual([]);
    });

    it("does not overwrite an already-installed theme with the same id", () => {
      const custom = theme("notion", "2.5.0");
      useInstalledThemesStore.getState().install(custom);
      expect(migrateLegacyBuiltInTheme("notion")).toBe(false);
      expect(findTheme("notion")?.version).toBe("2.5.0");
      expect(useInstalledThemesStore.getState().fromStore).toEqual({});
      expect(useInstalledThemesStore.getState().legacyBuiltInsMigrated).toBe(true);
    });

    it("does not throw if storage quota is exceeded during migration", () => {
      const spy = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
        throw new DOMException("QuotaExceededError", "QuotaExceededError");
      });
      try {
        expect(() => migrateLegacyBuiltInTheme("blueprint")).not.toThrow();
        expect(findTheme("blueprint")?.id).toBe("blueprint");
      } finally {
        spy.mockRestore();
      }
    });

    it("preserves all 20 imported themes alongside a migrated legacy theme across reloads and store updates", async () => {
      const existing = Array.from({ length: MAX_INSTALLED_THEMES }, (_, i) => theme(`imported-${i + 1}`));
      for (const item of existing) useInstalledThemesStore.getState().install(item);
      expect(useInstalledThemesStore.getState().themes).toHaveLength(MAX_INSTALLED_THEMES);

      expect(migrateLegacyBuiltInTheme("pop")).toBe(true);
      const afterMigrate = useInstalledThemesStore.getState();
      expect(afterMigrate.themes).toHaveLength(MAX_INSTALLED_THEMES + 1);
      expect(afterMigrate.themes.map((t) => t.id)).toEqual([...existing.map((t) => t.id), "pop"]);
      expect(afterMigrate.fromStore).toEqual({ pop: LEGACY_BUILT_IN_THEME_VERSION });
      expect(findTheme("pop")?.options?.length).toBeGreaterThan(0);

      // Reload from persisted storage: all 20 imported themes + Pop and its store version survive.
      await useInstalledThemesStore.persist.rehydrate();
      const afterReload = useInstalledThemesStore.getState();
      expect(afterReload.themes).toHaveLength(MAX_INSTALLED_THEMES + 1);
      expect(afterReload.themes.map((t) => t.id)).toEqual([...existing.map((t) => t.id), "pop"]);
      expect(afterReload.fromStore).toEqual({ pop: LEGACY_BUILT_IN_THEME_VERSION });
      expect(afterReload.legacyMigratedThemeId).toBe("pop");

      // Updating Pop from the store also keeps all 20 existing imported themes.
      useInstalledThemesStore.getState().installFromStore(theme("pop", "1.1.0"), "1.1.0");
      expect(useInstalledThemesStore.getState().themes).toHaveLength(MAX_INSTALLED_THEMES + 1);
      expect(useInstalledThemesStore.getState().themes[0]?.id).toBe("imported-1");
      expect(useInstalledThemesStore.getState().fromStore).toEqual({ pop: "1.1.0" });

      // Removing Pop releases the reserved slot back to MAX_INSTALLED_THEMES.
      useInstalledThemesStore.getState().uninstall("pop");
      expect(useInstalledThemesStore.getState().themes).toHaveLength(MAX_INSTALLED_THEMES);
      expect(useInstalledThemesStore.getState().legacyMigratedThemeId).toBeNull();
    });

    it("preserves a migrated legacy theme alongside a full 20-entry Desktop themes folder across sync and reload", async () => {
      const folderEntries = Array.from({ length: MAX_INSTALLED_THEMES }, (_, i) => {
        const id = `folder-${i + 1}`;
        return { folder: id, result: { ok: true as const, theme: theme(id) } };
      });
      // Seed Desktop's existing 20 folder themes prior to upgrade.
      useInstalledThemesStore.getState().syncFolder(folderEntries);
      expect(useInstalledThemesStore.getState().themes).toHaveLength(MAX_INSTALLED_THEMES);

      // Upgrade boot migrates active Pop, then Desktop folder sync runs with all 20 entries.
      expect(migrateLegacyBuiltInTheme("pop")).toBe(true);
      useInstalledThemesStore.getState().syncFolder(folderEntries);

      const afterSync = useInstalledThemesStore.getState();
      expect(afterSync.themes).toHaveLength(MAX_INSTALLED_THEMES + 1);
      expect(afterSync.themes.map((t) => t.id)).toContain("pop");
      expect(Object.keys(afterSync.folders)).toHaveLength(MAX_INSTALLED_THEMES);
      expect(afterSync.fromStore).toEqual({ pop: LEGACY_BUILT_IN_THEME_VERSION });
      expect(findTheme("pop")?.options?.length).toBeGreaterThan(0);

      // Reload + second folder sync keep all 20 folder themes and Pop intact.
      await useInstalledThemesStore.persist.rehydrate();
      useInstalledThemesStore.getState().syncFolder(folderEntries);
      const afterReload = useInstalledThemesStore.getState();
      expect(afterReload.themes).toHaveLength(MAX_INSTALLED_THEMES + 1);
      expect(afterReload.themes.map((t) => t.id)).toContain("pop");
      expect(Object.keys(afterReload.folders)).toHaveLength(MAX_INSTALLED_THEMES);
      expect(afterReload.fromStore).toEqual({ pop: LEGACY_BUILT_IN_THEME_VERSION });
      expect(findTheme("pop")?.options?.length).toBeGreaterThan(0);
    });

    it("keeps the migrated theme and a newly file-imported 21st ordinary theme active across reload", async () => {
      expect(migrateLegacyBuiltInTheme("pop")).toBe(true);
      for (let i = 1; i <= MAX_INSTALLED_THEMES; i += 1) {
        useInstalledThemesStore.getState().install(theme(`ordinary-${i}`));
      }
      // Install a 21st ordinary theme from a file and activate it.
      useInstalledThemesStore.getState().install(theme("ordinary-21"));
      useAppearanceStore.setState({ ...DEFAULT_APPEARANCE, theme: "ordinary-21" });

      const beforeReload = useInstalledThemesStore.getState();
      expect(beforeReload.themes).toHaveLength(MAX_INSTALLED_THEMES + 1);
      expect(beforeReload.themes.map((t) => t.id)).toContain("pop");
      expect(beforeReload.themes.map((t) => t.id)).toContain("ordinary-21");
      expect(beforeReload.themes.map((t) => t.id)).not.toContain("ordinary-1");
      expect(beforeReload.legacyMigratedThemeId).toBe("pop");
      expect(beforeReload.fromStore).toEqual({ pop: LEGACY_BUILT_IN_THEME_VERSION });

      await useInstalledThemesStore.persist.rehydrate();
      const afterReload = useInstalledThemesStore.getState();
      expect(afterReload.themes.map((t) => t.id)).toEqual(beforeReload.themes.map((t) => t.id));
      expect(afterReload.legacyMigratedThemeId).toBe("pop");
      expect(afterReload.fromStore).toEqual({ pop: LEGACY_BUILT_IN_THEME_VERSION });
      expect(activeTheme(useAppearanceStore.getState()).id).toBe("ordinary-21");
    });

    it("keeps the migrated theme and a newly store-installed 21st ordinary theme active across reload", async () => {
      expect(migrateLegacyBuiltInTheme("pop")).toBe(true);
      for (let i = 1; i <= MAX_INSTALLED_THEMES; i += 1) {
        useInstalledThemesStore.getState().install(theme(`ordinary-${i}`));
      }
      // Install a 21st ordinary theme from the store and activate it.
      useInstalledThemesStore.getState().installFromStore(theme("store-21", "2.0.0"), "2.0.0");
      useAppearanceStore.setState({ ...DEFAULT_APPEARANCE, theme: "store-21" });

      const beforeReload = useInstalledThemesStore.getState();
      expect(beforeReload.themes).toHaveLength(MAX_INSTALLED_THEMES + 1);
      expect(beforeReload.themes.map((t) => t.id)).toContain("pop");
      expect(beforeReload.themes.map((t) => t.id)).toContain("store-21");
      expect(beforeReload.themes.map((t) => t.id)).not.toContain("ordinary-1");
      expect(beforeReload.legacyMigratedThemeId).toBe("pop");
      expect(beforeReload.fromStore).toEqual({
        pop: LEGACY_BUILT_IN_THEME_VERSION,
        "store-21": "2.0.0",
      });

      await useInstalledThemesStore.persist.rehydrate();
      const afterReload = useInstalledThemesStore.getState();
      expect(afterReload.themes.map((t) => t.id)).toEqual(beforeReload.themes.map((t) => t.id));
      expect(afterReload.legacyMigratedThemeId).toBe("pop");
      expect(afterReload.fromStore).toEqual({
        pop: LEGACY_BUILT_IN_THEME_VERSION,
        "store-21": "2.0.0",
      });
      expect(activeTheme(useAppearanceStore.getState()).id).toBe("store-21");
    });
  });
});
