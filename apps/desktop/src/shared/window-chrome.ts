export type ThemeMode = "light" | "dark" | "system";

export const WINDOW_THEME_SET_CHANNEL = "window:theme:set";
export const WINDOW_FULLSCREEN_GET_CHANNEL = "window:fullscreen:get";
export const WINDOW_FULLSCREEN_CHANGED_CHANNEL = "window:fullscreen:changed";

export function parseThemeMode(value: unknown): ThemeMode | null {
  if (value === "light" || value === "dark" || value === "system") {
    return value;
  }
  return null;
}
