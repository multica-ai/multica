// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { noopLogger } from "../logger";
import { parseWithFallback, setSchemaLogger } from "./schema";
import { SquadMemberEnvSchema } from "./schemas";

// A response that carries secrets must never reach a log with its payload:
// the squad member env endpoints answer with a member's variable names, and a
// drifted body would otherwise be written to telemetry in full.
describe("parseWithFallback redaction", () => {
  afterEach(() => {
    setSchemaLogger(noopLogger);
  });

  it("logs field names and issue types, never the payload or a nested key", () => {
    const warn = vi.fn();
    setSchemaLogger({ warn } as unknown as Parameters<typeof setSchemaLogger>[0]);
    const body = {
      squad_id: "squad-1",
      member_id: "agent-1",
      custom_env: { API_KEY: "super-secret-value", BROKEN: 42 },
    };

    const parsed = parseWithFallback(body, SquadMemberEnvSchema, null, {
      endpoint: "GET /api/squads/:id/members/:memberId/env",
      redactPayload: true,
    });

    expect(parsed).toBeNull();
    expect(warn).toHaveBeenCalledTimes(1);
    const context = warn.mock.calls[0]?.[1] as Record<string, unknown>;
    expect(context).not.toHaveProperty("received");
    expect(context.receivedFields).toEqual(["squad_id", "member_id", "custom_env"]);
    const serialized = JSON.stringify(context);
    expect(serialized).not.toContain("super-secret-value");
    expect(serialized).not.toContain("API_KEY");
    expect(serialized).not.toContain("BROKEN");
    const issues = context.issues as Array<Record<string, unknown>>;
    expect(issues.length).toBeGreaterThan(0);
    for (const issue of issues) {
      expect(Object.keys(issue).sort()).toEqual(["code", "expected", "field"]);
      expect(issue.field).toEqual(["custom_env"]);
    }
  });

  it("still logs the payload when redaction is not requested", () => {
    const warn = vi.fn();
    setSchemaLogger({ warn } as unknown as Parameters<typeof setSchemaLogger>[0]);

    parseWithFallback({ custom_env: 42 }, SquadMemberEnvSchema, null, { endpoint: "x" });

    const context = warn.mock.calls[0]?.[1] as Record<string, unknown>;
    expect(context.received).toEqual({ custom_env: 42 });
  });
});
