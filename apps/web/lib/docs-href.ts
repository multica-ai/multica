import type { SupportedLocale } from "@multica/core/i18n";

export function docsHrefForLocale(locale: SupportedLocale): string {
  if (locale === "zh-Hans") return "/docs/zh";
  if (locale === "zh-Hant") return "/docs/zh-Hant";
  if (locale === "ko") return "/docs/ko";
  if (locale === "ja") return "/docs/ja";
  if (locale === "fr") return "/docs/fr";
  if (locale === "pt-BR") return "/docs/pt-BR";
  if (locale === "id") return "/docs/id";
  return "/docs";
}
