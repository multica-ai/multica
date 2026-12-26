// @vitest-environment node
import { describe, expect, it } from "vitest";
import en from "../locales/en/agents.json";
import zhHans from "../locales/zh-Hans/agents.json";
import ja from "../locales/ja/agents.json";
import ko from "../locales/ko/agents.json";
import { FAILURE_REASON_I18N_KEYS } from "./components/tabs/task-failure";
import { taskStatusConfig } from "./config";
import { availabilityConfig, workloadConfig } from "./presence";

// Global key-set parity across all 9 locales lives in `locales/parity.test.ts`.
// This suite preserves the domain-specific invariants that schema parity does
// not enforce: code-to-locale mappings, non-empty translated values, absence
// of hardcoded labels in visual tables, and placeholder/semantic constraints.
const LOCALES = { en, "zh-Hans": zhHans, ja, ko } as const;

describe("task failure reason i18n contracts", () => {
  const expectedKeys = Object.values(FAILURE_REASON_I18N_KEYS).toSorted();

  it("maps every task failure reason to an agents locale key", () => {
    expect(Object.keys(en.task_failure.reasons).toSorted()).toEqual(expectedKeys);
  });

  it("keeps every failure label and the system-cancel fallback non-empty", () => {
    for (const [name, locale] of Object.entries(LOCALES)) {
      expect(
        locale.task_failure.cancelled_by_system.length,
        `${name}: task_failure.cancelled_by_system is empty`,
      ).toBeGreaterThan(0);
      for (const [key, label] of Object.entries(locale.task_failure.reasons)) {
        expect(typeof label, `${name}: ${key} is not a string`).toBe("string");
        expect(label.length, `${name}: ${key} is empty`).toBeGreaterThan(0);
      }
    }
  });
});

describe("visual config tables carry no human-readable labels", () => {
  it("exposes no `label` field on any visual entry", () => {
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

  it("keeps every availability and workload value translated and non-empty", () => {
    for (const [name, locale] of Object.entries(LOCALES)) {
      for (const key of Object.keys(availabilityConfig)) {
        const value = (locale.availability as Record<string, string>)[key];
        expect(value, `${name}: availability.${key} missing`).toBeDefined();
        expect(value!.length, `${name}: availability.${key} empty`).toBeGreaterThan(0);
      }
      for (const key of Object.keys(workloadConfig)) {
        const value = (locale.workload as Record<string, string>)[key];
        expect(value, `${name}: workload.${key} missing`).toBeDefined();
        expect(value!.length, `${name}: workload.${key} empty`).toBeGreaterThan(0);
      }
    }
  });

  it("interpolates {{status}} without an untranslated English prefix in presence_status_aria", () => {
    for (const [name, locale] of Object.entries(LOCALES)) {
      const phrase = locale.presence_status_aria;
      expect(typeof phrase, `${name}: presence_status_aria missing`).toBe("string");
      expect(phrase.includes("{{status}}"), `${name}: presence_status_aria lost {{status}}`).toBe(true);
      if (name !== "en") {
        expect(
          phrase.toLowerCase().includes("status:"),
          `${name}: presence_status_aria still carries the English prefix`,
        ).toBe(false);
      }
    }
  });
});

describe("agent locale semantic & placeholder invariants", () => {
  it("keeps failure reason and raw diagnostics headings non-empty and distinct", () => {
    for (const [name, locale] of Object.entries(LOCALES)) {
      const reason = locale.transcript.details_reason;
      const diagnostics = locale.transcript.details_diagnostics;
      expect(typeof reason, `${name}: details_reason missing`).toBe("string");
      expect(typeof diagnostics, `${name}: details_diagnostics missing`).toBe("string");
      expect(reason.length, `${name}: details_reason empty`).toBeGreaterThan(0);
      expect(diagnostics.length, `${name}: details_diagnostics empty`).toBeGreaterThan(0);
      expect(
        diagnostics,
        `${name}: diagnostics heading duplicates the reason heading`,
      ).not.toBe(reason);
    }
  });

  it("keeps access-scope and bulk-access strings non-empty with valid {{count}} tokens", () => {
    const keys = [
      "access.scope_labels.workspace",
      "access.scope_labels.specific_people",
      "access.scope_labels.owner_only",
      "row_actions.set_access",
      "row_actions.set_access_dialog_title",
      "row_actions.set_access_applies_to_other",
      "row_actions.set_access_skipped",
      "row_actions.set_access_dialog_confirm",
      "row_actions.set_access_bulk_partial",
      "toolbar.section_access",
    ];
    for (const [name, loc] of Object.entries(LOCALES)) {
      for (const key of keys) {
        const node = key.split(".").reduce<unknown>(
          (cur, part) => (cur && typeof cur === "object" ? (cur as Record<string, unknown>)[part] : undefined),
          loc,
        );
        expect(typeof node, `${name}: ${key} not a string`).toBe("string");
        expect(String(node).length, `${name}: ${key} is empty`).toBeGreaterThan(0);
        if (typeof node === "string" && /\{count\}/.test(node) && !/\{\{count\}\}/.test(node)) {
          throw new Error(`${name}: ${key} uses {count} instead of {{count}}`);
        }
      }
    }
  });

  it("keeps transcript.patch_summary_more non-empty with {{path}} and {{extra}} (no {{count}})", () => {
    for (const [name, locale] of Object.entries(LOCALES)) {
      const phrase = locale.transcript.patch_summary_more;
      expect(typeof phrase, `${name}: patch_summary_more missing`).toBe("string");
      expect(phrase.length, `${name}: patch_summary_more empty`).toBeGreaterThan(0);
      expect(phrase.includes("{{path}}"), `${name}: lost {{path}}`).toBe(true);
      expect(phrase.includes("{{extra}}"), `${name}: lost {{extra}}`).toBe(true);
      expect(phrase.includes("{{count}}"), `${name}: must use {{extra}}`).toBe(false);
    }
  });
});
