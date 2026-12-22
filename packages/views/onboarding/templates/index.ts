import { matchLocale, type SupportedLocale } from "@multica/core/i18n";
import { OFFICIAL_DOCS_URL } from "@multica/core/config";

import {
  INSTALL_RUNTIME_ISSUE_TITLE,
  INSTALL_RUNTIME_ISSUE_BODY,
  type InstallRuntimeIssueLang,
} from "./install-runtime-issue";
export {
  INSTALL_RUNTIME_ISSUE_TITLE,
  INSTALL_RUNTIME_ISSUE_BODY,
  type InstallRuntimeIssueLang,
};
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

// The setup guide is static frontend copy, so its translations are independent
// of Mika's kickoff languages. Keep this exhaustive: adding a SupportedLocale
// must decide which guide that locale gets.
const INSTALL_RUNTIME_ISSUE_LANG_BY_LOCALE: Record<
  SupportedLocale,
  InstallRuntimeIssueLang
> = {
  en: "en",
  "zh-Hans": "zh",
  // No Traditional Chinese guide yet; the Simplified copy is closer to
  // readable than the English fallback.
  "zh-Hant": "zh",
  ko: "ko",
  ja: "ja",
  ru: "ru",
  // No French, Spanish or Portuguese guide yet; those users read English.
  fr: "en",
  es: "en",
  "pt-BR": "en",
};

/**
 * @param docsBaseUrl Absolute docs root for the persisted guide; the body is
 *   stored in an issue, so it must not hold a same-origin path.
 */
export function getInstallRuntimeIssue(
  language: string | null | undefined,
  docsBaseUrl: string = OFFICIAL_DOCS_URL,
) {
  const contentLang =
    INSTALL_RUNTIME_ISSUE_LANG_BY_LOCALE[
      matchLocale(language ? [language] : [])
    ];
  return {
    title: INSTALL_RUNTIME_ISSUE_TITLE[contentLang],
    description: INSTALL_RUNTIME_ISSUE_BODY[contentLang].replaceAll(
      `${OFFICIAL_DOCS_URL}/`,
      `${docsBaseUrl}/`,
    ),
  };
}
