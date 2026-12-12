// @vitest-environment node
import { describe, expect, it } from "vitest";
import { TERMS } from "../terms-content";
import { createEnDict } from "./en";
import { createPtBrDict } from "./pt-br";
import { PT_BR_TERMS } from "./terms-pt-br";

/** Preserve the structure and any tokens rendered by the UI within each value. */
function translationShape(value: unknown): unknown {
  if (typeof value === "string") {
    return [...value.matchAll(/\{\{[^{}]+\}\}|\{[A-Za-z][A-Za-z0-9_]*\}|\]\([^)]*\)/g)]
      .map(([token]) => token)
      .sort();
  }
  if (Array.isArray(value)) return value.map(translationShape);
  if (value && typeof value === "object") {
    return Object.fromEntries(Object.entries(value).map(([key, item]) => [key, translationShape(item)]));
  }
  return value;
}

describe("Brazilian Portuguese marketing copy", () => {
  it("matches the English keys, array lengths, placeholders, and inline link destinations", () => {
    expect(translationShape(createPtBrDict())).toEqual(translationShape(createEnDict()));
  });

  it("translates the full release history without changing its order or dates", () => {
    const en = createEnDict().changelog.entries;
    const ptBr = createPtBrDict().changelog.entries;
    const releaseId = ({ version, date }: (typeof en)[number]) => ({ version, date });

    expect(ptBr.map(releaseId)).toEqual(en.map(releaseId));
    for (const [index, release] of ptBr.entries()) {
      expect(release.title, release.version).not.toBe(en[index]?.title);
    }
  });

  it("preserves the structure of the English Terms of Service and its links", () => {
    expect(translationShape(PT_BR_TERMS)).toEqual(translationShape(TERMS));
    expect(PT_BR_TERMS.title).toBe("Termos de serviço");
  });
});
