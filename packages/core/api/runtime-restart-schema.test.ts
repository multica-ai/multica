// @vitest-environment node
import { describe, expect, it } from "vitest";
import { RuntimeRestartSchema } from "./schemas";

describe("RuntimeRestartSchema", () => {
  const instance = { id: "a".repeat(32), profile: "", pid: 1, active_tasks: 0 };
  const operation = { id: "b".repeat(32), source: instance, updated_at: "2026-12-19T00:00:00Z" };
  it("disables an invalid instance and fails closed on unknown operation states", () => {
    const result = RuntimeRestartSchema.parse({
      instance: { ...instance, profile: "one && two" },
      operation: { ...operation, status: "future" },
    });
    expect(result).toMatchObject({
      instance: null,
      ambiguous: true,
      operation: { status: "unconfirmed" },
    });
  });

  it("preserves a successful receipt with no warnings and rejects missing registration counts", () => {
    const parse = (registration: unknown) =>
      RuntimeRestartSchema.parse({
        instance,
        ambiguous: false,
        operation: { ...operation, status: "completed", registration },
      }).operation?.registration;
    expect(parse({ registered: 2, incomplete: false })).toEqual({
      registered: 2,
      incomplete: false,
      failed: [],
      fallback: [],
    });
    expect(parse({})).toBeUndefined();
  });
});
