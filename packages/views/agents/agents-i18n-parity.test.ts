// @vitest-environment node
import { describe, expect, it } from "vitest";
import en from "../locales/en/agents.json";
import zhHans from "../locales/zh-Hans/agents.json";
import ja from "../locales/ja/agents.json";
import ko from "../locales/ko/agents.json";
import { FAILURE_REASON_I18N_KEYS } from "./components/tabs/task-failure";
import { taskStatusConfig } from "./config";
import { availabilityConfig, workloadConfig } from "./presence";

// Key presence across all 9 locales is enforced globally by `locales/parity.test.ts`.
// This file guards the domain-specific invariants that schema parity cannot see:
// code-to-locale mappings, absence of hardcoded labels in visual tables, and
// semantic/placeholder constraints on specific agent strings.
const LOCALES = { en, "zh-Hans": zhHans, ja, ko } as const;

describe("agent visual configs and i18n code mappings", () => {
  it("maps every task failure reason to an agents locale key", () => {
    const expectedKeys = Object.values(FAILURE_REASON_I18N_KEYS).toSorted();
    expect(Object.keys(en.task_failure.reasons).toSorted()).toEqual(expectedKeys);
  });

  it("exposes no hardcoded `label` field on any visual config table", () => {
    const tables: Record<string, Record<string, object>> = {
      taskStatusConfig,
      availabilityConfig,
      workloadConfig,
    };
    for (const [tableName, table] of Object.entries(tables)) {
      for (const [key, visual] of Object.entries(table)) {
        expect(
          Object.keys(visual),
          `${tableName}.${key} must not carry a label — use the agents locale bundle`,
        ).not.toContain("label");
      }
    }
  });

  it("maps every availability and workload config key to the agents locale bundle", () => {
    for (const key of Object.keys(availabilityConfig)) {
      expect((en.availability as Record<string, string>)[key], `availability.${key} missing`).toBeTruthy();
    }
    for (const key of Object.keys(workloadConfig)) {
      expect((en.workload as Record<string, string>)[key], `workload.${key} missing`).toBeTruthy();
    }
  });
});

describe("agent locale semantic & placeholder invariants", () => {
  it("interpolates {{status}} without an untranslated English prefix in presence_status_aria", () => {
    for (const [name, locale] of Object.entries(LOCALES)) {
      const phrase = locale.presence_status_aria;
      expect(phrase.includes("{{status}}"), `${name}: presence_status_aria lost {{status}}`).toBe(true);
      if (name !== "en") {
        expect(
          phrase.toLowerCase().includes("status:"),
          `${name}: presence_status_aria still carries the English prefix`,
        ).toBe(false);
      }
    }
  });

  it("keeps failure reason and raw diagnostics headings distinct", () => {
    for (const [name, locale] of Object.entries(LOCALES)) {
      expect(locale.transcript.details_diagnostics).toBeTruthy();
      expect(
        locale.transcript.details_diagnostics,
        `${name}: diagnostics heading duplicates the reason heading`,
      ).not.toBe(locale.transcript.details_reason);
    }
  });

  it("uses {{path}} and {{extra}} (never reserved {{count}}) in transcript.patch_summary_more", () => {
    for (const [name, locale] of Object.entries(LOCALES)) {
      const phrase = locale.transcript.patch_summary_more;
      expect(phrase.includes("{{path}}"), `${name}: lost {{path}}`).toBe(true);
      expect(phrase.includes("{{extra}}"), `${name}: lost {{extra}}`).toBe(true);
      expect(phrase.includes("{{count}}"), `${name}: must use {{extra}}`).toBe(false);
    }
  });
});
