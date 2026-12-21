// @vitest-environment node

import { describe, expect, it } from "vitest";
import { getInstallRuntimeIssue } from "./index";
import { INSTALL_RUNTIME_ISSUE_TITLE, INSTALL_RUNTIME_ISSUE_BODY } from "./install-runtime-issue";

describe("getInstallRuntimeIssue", () => {
  it.each([
    ["en", "en"],
    ["en-US", "en"],
    ["ru", "ru"],
    ["ru-RU", "ru"],
    ["zh-CN", "zh"],
    ["zh-Hant", "zh"],
    ["ko-KR", "ko"],
    ["ja-JP", "ja"],
    ["fr", "en"],
    ["es", "en"],
    ["pt-BR", "en"],
    ["unknown", "en"],
    [null, "en"],
    [undefined, "en"],
  ] as const)("selects both title and body for %s", (language, contentLang) => {
    expect(getInstallRuntimeIssue(language)).toEqual({
      title: INSTALL_RUNTIME_ISSUE_TITLE[contentLang],
      description: INSTALL_RUNTIME_ISSUE_BODY[contentLang],
    });
  });
});
