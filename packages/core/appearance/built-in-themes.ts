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

const DEFAULT = builtInTheme({
  id: DEFAULT_THEME_ID,
  name: "Default",
  tokens: { light: {}, dark: {} },
});

export const BUILT_IN_THEMES: readonly BuiltInTheme[] = [DEFAULT];

export function findBuiltInTheme(id: string): BuiltInTheme | undefined {
  return BUILT_IN_THEMES.find((theme) => theme.id === id);
}
