import { defineI18n } from "fumadocs-core/i18n";

// English is the default; Simplified Chinese (/zh/), Traditional Chinese
// (/zh-Hant/), Korean (/ko/), Japanese (/ja/), French (/fr/), Brazilian
// Portuguese (/pt-BR/), and Indonesian (/id/) are available.
// hideLocale: 'default-locale' keeps English URLs prefix-free (`/docs/`) while
// translated locales live under `/docs/<lang>/...`.
// parser: 'dot' picks up `page.<lang>.mdx` (e.g. `page.fr.mdx`, `page.zh-Hant.mdx`, `page.pt-BR.mdx`)
// and `meta.<lang>.json`.
export const i18n = defineI18n({
  languages: ["en", "zh", "zh-Hant", "ko", "ja", "fr", "pt-BR", "id"],
  defaultLanguage: "en",
  hideLocale: "default-locale",
  parser: "dot",
});

export type Lang = (typeof i18n.languages)[number];

export function asLang(lang: string): Lang {
  return (i18n.languages as readonly string[]).includes(lang)
    ? (lang as Lang)
    : (i18n.defaultLanguage as Lang);
}
