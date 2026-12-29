// @vitest-environment node
import { describe, expect, it } from "vitest";
import { TaskContextReceiptResponseSchema } from "./schemas";

describe("TaskContextReceiptResponseSchema", () => {
  it("passes a null receipt through", () => {
    expect(TaskContextReceiptResponseSchema.parse({ receipt: null })).toEqual({ receipt: null });
  });

  it("keeps unknown enum values and drops malformed source rows", () => {
    const parsed = TaskContextReceiptResponseSchema.parse({
      receipt: {
        schema_version: 1,
        runtime: "qwen",
        prompt_bytes: 10,
        brief_bytes: 20,
        brief_delivery: "file",
        resumed_session: false,
        mcp_servers: ["github"],
        sources: [
          { kind: "runtime_brief", bytes: 20, delivery: "file", path: "QWEN.md", load: "probed_by_future_daemon" },
          { bytes: 5 },
          "not an object",
        ],
      },
      recorded_at: "2026-11-11T11:29:00Z",
    });
    expect(parsed.receipt?.sources).toHaveLength(1);
    expect(parsed.receipt?.sources[0]?.load).toBe("probed_by_future_daemon");
    expect(parsed.recorded_at).toBe("2026-11-11T11:29:00Z");
  });

  it("defaults missing lists so the view can map them", () => {
    const parsed = TaskContextReceiptResponseSchema.parse({ receipt: { schema_version: 1, runtime: "claude" } });
    expect(parsed.receipt?.mcp_servers).toEqual([]);
    expect(parsed.receipt?.sources).toEqual([]);
    expect(parsed.receipt?.resumed_session).toBe(false);
  });

  it("keeps a delivered skill even when its optional version metadata is invalid", () => {
    const source = { kind: "skill", name: "review", bytes: 42, delivery: "file", load: "unverified" };
    const version = {
      skill_id: "b7d2b177-138a-4cf8-a8e7-c55aab14bf1d",
      revision_id: "4cbf2e60-d095-4251-8d2a-eb18409ec683",
      skill_version: 3,
    };
    const { receipt } = TaskContextReceiptResponseSchema.parse({
      receipt: { sources: [
        { ...source, ...version },
        source,
        { ...source, skill_id: "../other", revision_id: 42, skill_version: "3" },
        { ...source, skill_version: 0 },
        { ...source, skill_version: 1.5 },
      ] },
    });
    expect(receipt?.sources).toEqual([{ ...source, ...version }, source, source, source, source]);
  });
});
