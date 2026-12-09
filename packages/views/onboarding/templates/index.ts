import { matchLocale, type SupportedLocale } from "@multica/core/i18n";

import {
  INSTALL_RUNTIME_ISSUE_TITLE,
  INSTALL_RUNTIME_ISSUE_BODY,
} from "./install-runtime-issue";
export { INSTALL_RUNTIME_ISSUE_TITLE, INSTALL_RUNTIME_ISSUE_BODY };
export {
  getMikaOnboarding,
  type MikaContentLang,
  type MikaOnboardingDefinition,
} from "./mika";
type ContentLang = "en" | "zh" | "ko" | "ja";

const CONTENT_LANG_BY_LOCALE: Record<SupportedLocale, ContentLang> = {
  en: "en",
  "zh-Hans": "zh",
  // No Traditional Chinese variant yet; the Simplified copy is closer to
  // readable than the English fallback.
  "zh-Hant": "zh",
  ko: "ko",
  ja: "ja",
  // Mika's onboarding content has no French, Spanish, Russian or Portuguese variant yet.
  // Those users read the English copy rather than an untranslated placeholder.
  fr: "en",
  es: "en",
  ru: "en",
  "pt-BR": "en",
};

/**
 * Pick persisted onboarding content for the given user language. Maps
 * supported BCP-47 prefixes to the matching variant; everything else falls
 * back to English. Mirrors the locale picker used by the frontend i18n layer.
 */
export function pickContentLang(
  language: string | null | undefined,
): ContentLang {
  return CONTENT_LANG_BY_LOCALE[matchLocale(language ? [language] : [])];
}

export function getInstallRuntimeIssue(language: string | null | undefined) {
  const locale = matchLocale(language ? [language] : []);
  const contentLang = locale === "ru" ? "ru" : CONTENT_LANG_BY_LOCALE[locale];
  return {
    title: INSTALL_RUNTIME_ISSUE_TITLE[contentLang],
    description: INSTALL_RUNTIME_ISSUE_BODY[contentLang],
  };
}
