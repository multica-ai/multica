// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  collectMetadataKeys,
  groupByMetadata,
  isValidMetadataKey,
  matchesMetadataFilter,
  metadataToken,
  parseMetadataInput,
} from "./index";

const row = (id: string, metadata?: Record<string, string | number | boolean>) => ({ id, metadata });

describe("matchesMetadataFilter", () => {
  it("treats values of one key as alternatives and different keys as conditions", () => {
    const tokens = [
      metadataToken("team", "payments"),
      metadataToken("team", "platform"),
      metadataToken("env", "production"),
    ];
    expect(matchesMetadataFilter({ team: "payments", env: "production" }, tokens)).toBe(true);
    expect(matchesMetadataFilter({ team: "platform", env: "production" }, tokens)).toBe(true);
    expect(matchesMetadataFilter({ team: "payments", env: "staging" }, tokens)).toBe(false);
    expect(matchesMetadataFilter({ team: "payments" }, tokens)).toBe(false);
    expect(matchesMetadataFilter(undefined, tokens)).toBe(false);
  });

  it("matches everything without tokens and ignores unreadable persisted ones", () => {
    expect(matchesMetadataFilter(undefined, [])).toBe(true);
    expect(matchesMetadataFilter({ team: "payments" }, ["not json"])).toBe(true);
  });

  it("keeps a number apart from the same digits as text", () => {
    expect(matchesMetadataFilter({ tier: 1 }, [metadataToken("tier", "1")])).toBe(false);
  });
});

it("collects sorted keys and values with counts", () => {
  expect(collectMetadataKeys([{ team: "b", env: "x" }, { team: "a" }, { team: "b" }, undefined])).toEqual([
    { key: "env", values: [{ token: metadataToken("env", "x"), label: "x", count: 1 }] },
    {
      key: "team",
      values: [
        { token: metadataToken("team", "a"), label: "a", count: 1 },
        { token: metadataToken("team", "b"), label: "b", count: 2 },
      ],
    },
  ]);
});

it("groups in value order, keeps row order and puts rows without the key last", () => {
  const rows = [row("1"), row("2", { tier: 10 }), row("3", { tier: 2 }), row("4", { tier: 10 })];
  const groups = groupByMetadata(rows, "tier", (r) => r.metadata);
  expect(groups.map((g) => [g.label, g.rows.map((r) => r.id)])).toEqual([
    ["2", ["3"]],
    ["10", ["2", "4"]],
    [null, ["1"]],
  ]);
});

it("types input like the CLI but keeps text values text", () => {
  expect(parseMetadataInput("true")).toBe(true);
  expect(parseMetadataInput("42")).toBe(42);
  expect(parseMetadataInput("007")).toBe("007");
  expect(parseMetadataInput(" payments ")).toBe("payments");
  expect(parseMetadataInput("42", "41")).toBe("42");
});

it("accepts the key format the server accepts", () => {
  expect(isValidMetadataKey("team.name-1")).toBe(true);
  expect(isValidMetadataKey("1team")).toBe(false);
  expect(isValidMetadataKey("a b")).toBe(false);
});
