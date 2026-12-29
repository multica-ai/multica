// @vitest-environment node
import { readdirSync, readFileSync, statSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { TABULAR_NUMS } from "./typography";

const MOBILE_ROOT = path.resolve(__dirname, "..");

function collectTsxFiles(dir: string): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir)) {
    const full = path.join(dir, entry);
    const stat = statSync(full);
    if (stat.isDirectory()) {
      out.push(...collectTsxFiles(full));
    } else if (entry.endsWith(".tsx")) {
      out.push(full);
    }
  }
  return out;
}

const SOURCE_FILES = [
  ...collectTsxFiles(path.join(MOBILE_ROOT, "app")),
  ...collectTsxFiles(path.join(MOBILE_ROOT, "components")),
  ...collectTsxFiles(path.join(MOBILE_ROOT, "lib")),
];

describe("mobile typography and dynamic-type guardrails", () => {
  it("exports native fontVariant tabular-nums style", () => {
    expect(TABULAR_NUMS).toEqual({ fontVariant: ["tabular-nums"] });
  });

  it("never disables system text scaling via allowFontScaling={false}", () => {
    const offenders: string[] = [];
    for (const file of SOURCE_FILES) {
      const content = readFileSync(file, "utf8");
      if (/allowFontScaling\s*=\s*\{\s*false\s*\}/.test(content)) {
        offenders.push(path.relative(MOBILE_ROOT, file));
      }
    }
    expect(offenders).toEqual([]);
  });

  it("never uses NativeWind's dropped tabular-nums utility class on RN", () => {
    const offenders: string[] = [];
    for (const file of SOURCE_FILES) {
      const content = readFileSync(file, "utf8");
      if (/\bclassName\s*=\s*[^>\n]*\btabular-nums\b/.test(content)) {
        offenders.push(path.relative(MOBILE_ROOT, file));
      }
    }
    expect(offenders).toEqual([]);
  });

  it("never uses fixed w-16 on issue identifiers that can wrap long IDs", () => {
    const offenders: string[] = [];
    for (const file of SOURCE_FILES) {
      const content = readFileSync(file, "utf8");
      // Catch `w-16` (not `min-w-16`) paired with `.identifier`
      if (/(?<!min-)w-16[\s\S]{0,80}\.identifier\b/.test(content)) {
        offenders.push(path.relative(MOBILE_ROOT, file));
      }
    }
    expect(offenders).toEqual([]);
  });
});
