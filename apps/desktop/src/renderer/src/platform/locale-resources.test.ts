// @vitest-environment node
import { describe, expect, it } from "vitest";
import { RESOURCES } from "@multica/views/locales";
import { loadLocaleResources } from "./locale-resources";

describe("loadLocaleResources", () => {
  it.each(Object.keys(RESOURCES) as (keyof typeof RESOURCES)[])(
    "loads exactly the %s strings, keyed by that locale",
    async (locale) => {
      const loaded = await loadLocaleResources(locale);
      expect(Object.keys(loaded)).toEqual([locale]);
      expect(loaded[locale]).toBe(RESOURCES[locale]);
    },
  );
});
