import { createEnDict } from "./en";
import { createJaDict } from "./ja";
import { createKoDict } from "./ko";
import { createPtBrDict } from "./pt-br";
import { createZhDict } from "./zh";
import {
  toLandingDictionaryLocale,
  type LandingDict,
  type LandingDictionaryLocale,
  type Locale,
} from "./types";

const dictionaryFactories: Record<
  LandingDictionaryLocale,
  () => LandingDict
> = {
  en: createEnDict,
  ja: createJaDict,
  ko: createKoDict,
  "pt-BR": createPtBrDict,
  zh: createZhDict,
};

// Locales without their own landing copy (e.g. French) reuse another dictionary.
export function createLandingDict(locale: Locale): LandingDict {
  return dictionaryFactories[toLandingDictionaryLocale(locale)]();
}
