// @vitest-environment node

import { describe, expect, it } from "vitest";
import { getInstallRuntimeIssue, pickContentLang } from "./index";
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

  it("keeps guide translations independent from Mika's supported kickoff languages", () => {
    expect(pickContentLang("ru")).toBe("en");
    expect(getInstallRuntimeIssue("ru").description).toContain("Добро пожаловать в Multica.");
  });
});

describe("pickContentLang", () => {
  it("uses the shared locale matcher before selecting persisted content", () => {
    expect(pickContentLang("en-US")).toBe("en");
    expect(pickContentLang("zh-Hant")).toBe("zh");
    expect(pickContentLang("ko-KR")).toBe("ko");
    expect(pickContentLang("ja-JP")).toBe("ja");
  });

  it("falls back to English for unsupported or missing languages", () => {
    expect(pickContentLang("pt-PT")).toBe("en");
    expect(pickContentLang(null)).toBe("en");
    expect(pickContentLang(undefined)).toBe("en");
  });

  it("uses English authored content for the supported French UI locale", () => {
    expect(pickContentLang("fr-FR")).toBe("en");
  });

  it("uses English authored content for the supported Spanish UI locale", () => {
    expect(pickContentLang("es-ES")).toBe("en");
  });
});

describe("getInstallRuntimeIssue docs root", () => {
  it("points the persisted guide at a configured docs root", () => {
    const { description } = getInstallRuntimeIssue("en", "https://app.example.com/docs");
    expect(description).toContain("https://app.example.com/docs/install-agent-runtime");
    expect(description).not.toContain("https://multica.ai/docs");
  });
});
