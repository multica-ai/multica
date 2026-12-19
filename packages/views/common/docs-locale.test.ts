// @vitest-environment node
import { describe, expect, it } from "vitest";
import { docsLocalePrefix } from "./docs-locale";

describe("docsLocalePrefix", () => {
  it.each([
    ["en", ""],
    ["de", ""],
    ["de-DE", ""],
    [undefined, ""],
    ["zh-Hans", "/zh"],
    ["zh-Hant", "/zh-Hant"],
    ["ja", "/ja"],
    ["ko", "/ko"],
    ["fr", "/fr"],
    ["pt-BR", "/pt-BR"],
    ["pt", "/pt-BR"],
  ])("maps %s to %j", (language, expected) => {
    expect(docsLocalePrefix(language)).toBe(expected);
  });
});
