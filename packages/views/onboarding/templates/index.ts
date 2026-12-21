import { matchLocale, type SupportedLocale } from "@multica/core/i18n";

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
export { STARTER_AGENT_INSTRUCTIONS } from "./starter-agent";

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

export function getInstallRuntimeIssue(language: string | null | undefined) {
  const contentLang =
    INSTALL_RUNTIME_ISSUE_LANG_BY_LOCALE[
      matchLocale(language ? [language] : [])
    ];
  return {
    title: INSTALL_RUNTIME_ISSUE_TITLE[contentLang],
    description: INSTALL_RUNTIME_ISSUE_BODY[contentLang],
  };
}
