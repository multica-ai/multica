// @vitest-environment node
import { describe, expect, it } from "vitest";
import { deriveDocsEnabled } from "./settings";

describe("deriveDocsEnabled", () => {
  it("defaults to true when workspace or settings are missing", () => {
    expect(deriveDocsEnabled(null)).toBe(true);
    expect(deriveDocsEnabled(undefined)).toBe(true);
    expect(deriveDocsEnabled({ settings: {} })).toBe(true);
    expect(deriveDocsEnabled({ settings: { github_enabled: false } })).toBe(true);
  });

  it("returns false only when docs_enabled is explicitly false", () => {
    expect(deriveDocsEnabled({ settings: { docs_enabled: false } })).toBe(false);
    expect(deriveDocsEnabled({ settings: { docs_enabled: true } })).toBe(true);
    expect(deriveDocsEnabled({ settings: { docs_enabled: null } })).toBe(true);
    expect(deriveDocsEnabled({ settings: { docs_enabled: "false" } })).toBe(true);
  });
});
