import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../platform/storage";
import { parseStoredTheme, type ThemePackageResult } from "./theme-package";
import { findBuiltInTheme } from "./built-in-themes";
import { LEGACY_BUILT_IN_THEME_VERSION, legacyBuiltInThemePackage } from "./legacy-built-in-themes";
import type { Theme } from "./themes";

/**
 * Themes installed from a folder or .zip, saved on this device. Stored packages are
 * parsed again on load, so a theme that a later check would reject never
 * gets applied.
 *
 * On Desktop, themes can also come from the themes folder. Those mirror the
 * folder: `syncFolder` replaces them whenever it changes, and `folders`
 * remembers which folder each one was read from, so a folder that stops
 * passing the checks keeps its last good version.
 *
 * Themes installed from the theme store are installed the same way, and
 * `fromStore` remembers which release each one is, so the store can offer
 * an update.
 */

export const INSTALLED_THEMES_STORAGE_KEY = "multica_installed_themes";
export const MAX_INSTALLED_THEMES = 20;

/** One entry of the themes folder, read and checked. */
export interface ThemeFolderEntry {
  /** The folder or .zip name inside the themes folder. */
  folder: string;
  result: ThemePackageResult;
}

interface InstalledThemesState {
  themes: Theme[];
  /** Theme id to the themes-folder entry it came from. */
  folders: Readonly<Record<string, string>>;
  /** Theme id to the store release it was installed from. */
  fromStore: Readonly<Record<string, string>>;
  /** One-time marker so retired built-in themes never auto-resurrect after removal. */
  legacyBuiltInsMigrated: boolean;
  /** Adds the theme, or replaces the installed one with the same id. */
  install: (theme: Theme) => void;
  /** Installs a theme from the theme store, as release `version`. */
  installFromStore: (theme: Theme, version: string) => void;
  uninstall: (id: string) => void;
  /** Makes the folder themes match the themes folder's current contents. */
  syncFolder: (entries: readonly ThemeFolderEntry[]) => void;
  /** One-time silent migration of an active retired built-in theme to store-installed. */
  migrateLegacyBuiltIn: (theme: Theme, version: string) => void;
  markLegacyBuiltInsMigrated: () => void;
}

const isRecord = (v: unknown): v is Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v);

function revalidate(
  stored: unknown,
): Pick<InstalledThemesState, "themes" | "folders" | "fromStore" | "legacyBuiltInsMigrated"> {
  const record = isRecord(stored) ? stored : {};
  const list = Array.isArray(record.themes) ? record.themes : [];
  const themes: Theme[] = [];
  for (const raw of list.slice(0, MAX_INSTALLED_THEMES)) {
    const result = parseStoredTheme(raw);
    if (result.ok && !themes.some((t) => t.id === result.theme.id)) themes.push(result.theme);
  }
  const folders: Record<string, string> = {};
  if (isRecord(record.folders)) {
    for (const [id, folder] of Object.entries(record.folders)) {
      if (typeof folder === "string" && themes.some((t) => t.id === id)) folders[id] = folder;
    }
  }
  const fromStore: Record<string, string> = {};
  if (isRecord(record.fromStore)) {
    for (const [id, version] of Object.entries(record.fromStore)) {
      if (typeof version === "string" && !(id in folders) && themes.some((t) => t.id === id)) fromStore[id] = version;
    }
  }
  return { themes, folders, fromStore, legacyBuiltInsMigrated: record.legacyBuiltInsMigrated === true };
}

const without = <T,>(record: Readonly<Record<string, T>>, id: string): Record<string, T> => {
  const { [id]: _removed, ...rest } = record;
  return rest;
};

export const useInstalledThemesStore = create<InstalledThemesState>()(
  persist(
    (set) => ({
      themes: [],
      folders: {},
      fromStore: {},
      legacyBuiltInsMigrated: false,
      install: (theme) =>
        set((state) => {
          const others = state.themes.filter((t) => t.id !== theme.id);
          return {
            themes: [...others, theme].slice(-MAX_INSTALLED_THEMES),
            folders: without(state.folders, theme.id),
            fromStore: without(state.fromStore, theme.id),
          };
        }),
      installFromStore: (theme, version) =>
        set((state) => {
          const others = state.themes.filter((t) => t.id !== theme.id);
          const themes = [...others, theme].slice(-MAX_INSTALLED_THEMES);
          return {
            themes,
            folders: without(state.folders, theme.id),
            fromStore: { ...state.fromStore, [theme.id]: version },
          };
        }),
      uninstall: (id) =>
        set((state) => ({
          themes: state.themes.filter((t) => t.id !== id),
          folders: without(state.folders, id),
          fromStore: without(state.fromStore, id),
        })),
      syncFolder: (entries) =>
        set((state) => {
          const fromFolder = new Map<string, Theme>();
          const folders: Record<string, string> = {};
          for (const { folder, result } of entries) {
            if (result.ok) {
              if (fromFolder.has(result.theme.id) || findBuiltInTheme(result.theme.id)) continue;
              fromFolder.set(result.theme.id, result.theme);
              folders[result.theme.id] = folder;
              continue;
            }
            const lastGood = Object.entries(state.folders).find(([, f]) => f === folder)?.[0];
            const theme = lastGood ? state.themes.find((t) => t.id === lastGood) : undefined;
            if (theme && !fromFolder.has(theme.id)) {
              fromFolder.set(theme.id, theme);
              folders[theme.id] = folder;
            }
          }
          const imported = state.themes.filter((t) => !(t.id in state.folders) && !fromFolder.has(t.id));
          const themes = [...imported, ...fromFolder.values()].slice(-MAX_INSTALLED_THEMES);
          const kept = new Set(themes.map((t) => t.id));
          return {
            themes,
            folders: Object.fromEntries(Object.entries(folders).filter(([id]) => kept.has(id))),
            fromStore: Object.fromEntries(
              Object.entries(state.fromStore).filter(([id]) => kept.has(id) && !(id in folders)),
            ),
          };
        }),
      migrateLegacyBuiltIn: (theme, version) =>
        set((state) => {
          const others = state.themes.filter((t) => t.id !== theme.id);
          const themes = [...others, theme].slice(-MAX_INSTALLED_THEMES);
          const kept = new Set(themes.map((t) => t.id));
          return {
            themes,
            folders: Object.fromEntries(
              Object.entries(without(state.folders, theme.id)).filter(([id]) => kept.has(id)),
            ),
            fromStore: {
              ...Object.fromEntries(Object.entries(state.fromStore).filter(([id]) => kept.has(id))),
              [theme.id]: version,
            },
            legacyBuiltInsMigrated: true,
          };
        }),
      markLegacyBuiltInsMigrated: () => set({ legacyBuiltInsMigrated: true }),
    }),
    {
      name: INSTALLED_THEMES_STORAGE_KEY,
      storage: createJSONStorage(() => defaultStorage),
      partialize: (state) => ({
        themes: state.themes,
        folders: state.folders,
        fromStore: state.fromStore,
        ...(state.legacyBuiltInsMigrated ? { legacyBuiltInsMigrated: true } : {}),
      }),
      merge: (persisted, current) => ({ ...current, ...revalidate(persisted) }),
    },
  ),
);

/**
 * One-time synchronous migration for devices actively using one of the four
 * retired built-in themes (`pop`, `github`, `blueprint`, `notion`) before
 * upgrading. Installs only the currently active retired theme into
 * `useInstalledThemesStore` as a store-sourced theme so there is zero flash,
 * no network dependency, and seamless future store updates/removal.
 */
export function migrateLegacyBuiltInTheme(activeThemeId: string): boolean {
  if (typeof window === "undefined") return false;
  const state = useInstalledThemesStore.getState();
  if (state.legacyBuiltInsMigrated) return false;
  const legacy = legacyBuiltInThemePackage(activeThemeId);
  if (legacy && !state.themes.some((t) => t.id === legacy.id)) {
    try {
      state.migrateLegacyBuiltIn(legacy, LEGACY_BUILT_IN_THEME_VERSION);
    } catch {
      // Storage quota full — in-memory state already updated for this session.
    }
    return true;
  }
  try {
    state.markLegacyBuiltInsMigrated();
  } catch {
    // Ignore storage errors on fresh installs.
  }
  return false;
}

interface ThemeFolderStatus {
  /** Absolute path of Desktop's themes folder; null until read, and on web. */
  path: string | null;
  /** Entries that fail the checks, with what is wrong. */
  problems: readonly { folder: string; errors: readonly string[] }[];
}

/** What the last read of the themes folder found, for the Appearance page. */
export const useThemeFolderStatus = create<ThemeFolderStatus>()(() => ({ path: null, problems: [] }));

/** A built-in or installed theme by id. */
export function findTheme(id: string): Theme | undefined {
  return (
    findBuiltInTheme(id) ?? useInstalledThemesStore.getState().themes.find((theme) => theme.id === id)
  );
}
