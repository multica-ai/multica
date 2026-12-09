import { useEffect, useState } from "react";
import type { LocaleResources, SupportedLocale } from "@multica/core/i18n";

// Switching language reloads the desktop window. Only its resolved locale is needed at startup.
const LOADERS: Record<SupportedLocale, () => Promise<{ default: LocaleResources }>> = {
  en: () => import("@multica/views/locales/en"),
  "zh-Hans": () => import("@multica/views/locales/zh-Hans"),
  "zh-Hant": () => import("@multica/views/locales/zh-Hant"),
  ko: () => import("@multica/views/locales/ko"),
  ja: () => import("@multica/views/locales/ja"),
  ru: () => import("@multica/views/locales/ru"),
  fr: () => import("@multica/views/locales/fr"),
  es: () => import("@multica/views/locales/es"),
  "pt-BR": () => import("@multica/views/locales/pt-BR"),
};

export function loadLocaleResources(
  locale: SupportedLocale,
): Promise<Record<string, LocaleResources>> {
  return LOADERS[locale]().then((m) => ({ [locale]: m.default }));
}

/** The active locale's resources, or null while they load (a few ms from disk). */
export function useLocaleResources(
  locale: SupportedLocale,
): Record<string, LocaleResources> | null {
  const [loaded, setLoaded] = useState<{
    locale: SupportedLocale;
    resources: Record<string, LocaleResources>;
  } | null>(null);

  useEffect(() => {
    let cancelled = false;
    loadLocaleResources(locale)
      .catch((error: unknown) => {
        // A missing chunk means a broken build; English beats a blank window.
        console.error("Failed to load locale resources", locale, error);
        return locale === "en" ? {} : loadLocaleResources("en").catch(() => ({}));
      })
      .then((resources) => {
        if (!cancelled) setLoaded({ locale, resources });
      });
    return () => {
      cancelled = true;
    };
  }, [locale]);

  return loaded?.locale === locale ? loaded.resources : null;
}
