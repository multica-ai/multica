export type ThemeMode = "light" | "dark" | "system";

export const WINDOW_THEME_SET_CHANNEL = "window:theme:set";
export const WINDOW_FULLSCREEN_GET_CHANNEL = "window:fullscreen:get";
export const WINDOW_FULLSCREEN_CHANGED_CHANNEL = "window:fullscreen:changed";
export const WINDOW_VIBRANCY_SET_CHANNEL = "window:vibrancy:set";
export const WINDOW_VIBRANCY_STATE_GET_CHANNEL = "window:vibrancy:state:get";
export const WINDOW_VIBRANCY_STATE_CHANGED_CHANNEL =
  "window:vibrancy:state:changed";

export interface WindowVibrancyRequest {
  /** User's persisted Appearance preference ("Window translucency"). */
  enabled: boolean;
  /** True when the active renderer appearance temporarily suppresses vibrancy
   *  (custom backdrop theme or high contrast mode). */
  blocked: boolean;
}

export interface WindowVibrancyState {
  /** True only when macOS BrowserWindow vibrancy is currently active on this window. */
  active: boolean;
  /** Mirrors `nativeTheme.prefersReducedTransparency` so the UI can reflect OS fallback. */
  reducedTransparency: boolean;
}

export function parseThemeMode(value: unknown): ThemeMode | null {
  if (value === "light" || value === "dark" || value === "system") {
    return value;
  }
  return null;
}

export function parseWindowVibrancyRequest(
  value: unknown,
): WindowVibrancyRequest | null {
  if (!value || typeof value !== "object") return null;
  const candidate = value as Record<string, unknown>;
  if (typeof candidate.enabled !== "boolean") return null;
  const blocked =
    typeof candidate.blocked === "boolean" ? candidate.blocked : false;
  return { enabled: candidate.enabled, blocked };
}

export function parseWindowVibrancyState(
  value: unknown,
): WindowVibrancyState | null {
  if (!value || typeof value !== "object") return null;
  const candidate = value as Record<string, unknown>;
  if (
    typeof candidate.active !== "boolean" ||
    typeof candidate.reducedTransparency !== "boolean"
  ) {
    return null;
  }
  return {
    active: candidate.active,
    reducedTransparency: candidate.reducedTransparency,
  };
}
