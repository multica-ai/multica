import { THEME_API_VERSION, themeTokensCss, type BuiltInTheme } from "./themes";

/**
 * The themes Multica ships built-in. Only Default is built-in; all other
 * official and community themes are installed from the theme store.
 */

function builtInTheme(theme: Omit<BuiltInTheme, "apiVersion" | "css"> & { css?: string }): BuiltInTheme {
  return {
    ...theme,
    apiVersion: THEME_API_VERSION,
    css: [themeTokensCss(theme), theme.css].filter(Boolean).join("\n\n"),
  };
}

export const DEFAULT_THEME_ID = "default";

// The light --warning is dark enough to read as text, which looks muddy as a
// mark. It is set here, not in the shared fallback, so every other theme keeps
// the colour it derives from --warning. Too light for text or under white text.
const IN_PROGRESS_MARK = "oklch(0.79 0.165 80)";

const DEFAULT = builtInTheme({
  id: DEFAULT_THEME_ID,
  name: "Default",
  tokens: {
    light: { "status-in-progress": IN_PROGRESS_MARK, "status-started": IN_PROGRESS_MARK, "status-started-foreground": "oklch(0.265 0.005 285.823)" },
    dark: {},
  },
});

export const BUILT_IN_THEMES: readonly BuiltInTheme[] = [DEFAULT];

export function findBuiltInTheme(id: string): BuiltInTheme | undefined {
  return BUILT_IN_THEMES.find((theme) => theme.id === id);
}
