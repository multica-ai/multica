"use client";

import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { HTML_LANG, matchLocale, type LocaleAdapter, type SupportedLocale } from "@multica/core/i18n";
import { useLocaleAdapter } from "@multica/core/i18n/react";
import { useT } from "../i18n";

// Keep web startup on a single language. Desktop already bundles these modules.
const bundles = {
  en: () => import("../locales/en"),
  "zh-Hans": () => import("../locales/zh-Hans"),
  "zh-Hant": () => import("../locales/zh-Hant"),
  ko: () => import("../locales/ko"),
  ja: () => import("../locales/ja"),
  fr: () => import("../locales/fr"),
  es: () => import("../locales/es"),
  ru: () => import("../locales/ru"),
  "pt-BR": () => import("../locales/pt-BR"),
} satisfies Record<SupportedLocale, () => Promise<unknown>>;

// Both entry points share one adapter. Fetch translations in parallel, but
// serialize account writes so an earlier response cannot win a rapid switch.
const switches = new WeakMap<
  LocaleAdapter,
  { userId?: string; locale: SupportedLocale; saved: Promise<void> }
>();

/** The UI language options, the current one, and the switch shared by Settings and the account menu. */
export function useLanguageSwitch() {
  const { t, i18n } = useT("settings");
  const localeAdapter = useLocaleAdapter();
  const user = useAuthStore((s) => s.user);

  // i18next.language can be a region-tagged BCP-47 string (e.g. "en-US",
  // "zh-Hans-CN") returned by intl-localematcher. Normalize to a supported
  // locale before comparing — otherwise the select shows neither option.
  const currentLocale = matchLocale([i18n.language]);

  const options: { value: SupportedLocale; label: string }[] = [
    { value: "en", label: t(($) => $.preferences.language.english) },
    { value: "zh-Hans", label: t(($) => $.preferences.language.chinese) },
    { value: "zh-Hant", label: t(($) => $.preferences.language.chinese_traditional) },
    { value: "ko", label: t(($) => $.preferences.language.korean) },
    { value: "ja", label: t(($) => $.preferences.language.japanese) },
    { value: "fr", label: t(($) => $.preferences.language.french) },
    { value: "es", label: t(($) => $.preferences.language.spanish) },
    { value: "ru", label: t(($) => $.preferences.language.russian) },
    { value: "pt-BR", label: t(($) => $.preferences.language.portuguese_brazil) },
  ];

  const changeLanguage = async (next: SupportedLocale) => {
    const userId = user?.id;
    const pending = switches.get(localeAdapter);
    const previous = pending?.userId === userId ? pending : undefined;
    if (next === (previous?.locale ?? currentLocale)) return;
    const request = { userId, locale: next, saved: previous?.saved ?? Promise.resolve() };
    switches.set(localeAdapter, request);
    const isCurrent = () =>
      switches.get(localeAdapter) === request && useAuthStore.getState().user?.id === userId;

    let reload = false;
    if (!i18n.hasResourceBundle(next, "settings")) {
      try {
        const { default: resources } = await bundles[next]();
        for (const [namespace, bundle] of Object.entries(resources)) {
          i18n.addResourceBundle(next, namespace, bundle);
        }
      } catch {
        // A stale deployment can invalidate the requested chunk. Boot with
        // the persisted choice as before, after the account write settles.
        reload = true;
      }
    }
    if (!isCurrent()) return;
    localeAdapter.persist(next);
    if (!reload) {
      document.documentElement.lang = HTML_LANG[next];
      void i18n.changeLanguage(next);
    }

    request.saved = request.saved.then(async () => {
      if (!isCurrent()) return;
      try {
        if (user) {
          await api.updateMe({ language: next });
          const current = useAuthStore.getState();
          if (isCurrent() && current.user) current.setUser({ ...current.user, language: next });
        }
      } catch {
        if (!isCurrent()) return;
        toast.warning(t(($) => $.preferences.language.sync_failed));
        if (reload) await new Promise((resolve) => setTimeout(resolve, 2500));
      }
      if (isCurrent()) {
        switches.delete(localeAdapter);
        if (reload) window.location.reload();
      }
    });
    await request.saved;
  };

  return { options, currentLocale, changeLanguage };
}
