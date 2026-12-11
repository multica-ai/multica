// @vitest-environment node

import { describe, expect, it } from "vitest";
import { TaskUsageResponseSchema } from "./schemas";

describe("TaskUsageResponseSchema", () => {
  it("passes recorded usage through", () => {
    const parsed = TaskUsageResponseSchema.parse({
      usage: [
        {
          provider: "anthropic",
          model: "claude-opus-5",
          input_tokens: 1200,
          output_tokens: 300,
          cache_read_tokens: 0,
          cache_write_tokens: 0,
          cost_usd_ticks: 1_000_000_000,
        },
      ],
    });
    expect(parsed.usage).toHaveLength(1);
    expect(parsed.usage[0]?.cost_usd_ticks).toBe(1_000_000_000);
  });

  it("defaults missing token counters on a row", () => {
    const parsed = TaskUsageResponseSchema.parse({ usage: [{ model: "gpt-5.6-terra", input_tokens: 10 }] });
    expect(parsed.usage[0]).toMatchObject({
      model: "gpt-5.6-terra",
      input_tokens: 10,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    });
  });

  it.each([
    { label: "a missing list", body: {} },
    { label: "a null list", body: { usage: null } },
    { label: "a non-list", body: { usage: "nope" } },
    { label: "a malformed row", body: { usage: [{ input_tokens: "many" }] } },
  ])("reads $label as no usage", ({ body }) => {
    expect(TaskUsageResponseSchema.parse(body).usage).toEqual([]);
  });
});
