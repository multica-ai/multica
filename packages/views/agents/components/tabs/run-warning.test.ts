// @vitest-environment node
import type { TFunction } from "i18next";
import { createI18n } from "@multica/core/i18n/react";
import { describe, expect, it } from "vitest";
import enAgents from "../../../locales/en/agents.json";
import zhHansAgents from "../../../locales/zh-Hans/agents.json";
import { runWarningLabel } from "./run-warning";

function fixedT(locale: "en" | "zh-Hans"): TFunction<"agents"> {
  const i18n = createI18n(locale, { en: { agents: enAgents }, "zh-Hans": { agents: zhHansAgents } });
  return i18n.getFixedT(locale, "agents") as TFunction<"agents">;
}

const enT = fixedT("en");

describe("runWarningLabel", () => {
  it("labels a run the safety classifier interrupted", () => {
    const result = { warnings: [{ code: "safeguards_interrupted", category: "frontier_llm", stops: 1 }] };
    expect(runWarningLabel({ status: "completed", result }, enT)).toBe(
      "Stopped by the model's safety classifier (frontier_llm); the result may be incomplete",
    );
    expect(runWarningLabel({ status: "completed", result }, fixedT("zh-Hans"))).toBe(
      "被模型安全分类器拦截（frontier_llm），结果可能不完整",
    );
    expect(runWarningLabel({ status: "completed", result: { warnings: [{ code: "safeguards_interrupted" }] } }, enT)).toBe(
      "Stopped by the model's safety classifier; the result may be incomplete",
    );
  });

  it("falls back to a generic label for a newer warning", () => {
    expect(runWarningLabel({ status: "completed", result: { warnings: [{ code: "something_new" }] } }, enT)).toBe(
      "Completed with a warning",
    );
  });

  it("ignores runs without readable warnings", () => {
    for (const result of [undefined, null, "x", { comment: "done" }, { warnings: "x" }, { warnings: [null, { code: "" }, { code: 3 }] }]) {
      expect(runWarningLabel({ status: "completed", result }, enT)).toBeNull();
    }
    expect(
      runWarningLabel({ status: "failed", result: { warnings: [{ code: "safeguards_interrupted" }] } }, enT),
    ).toBeNull();
  });
});
