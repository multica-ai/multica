// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseStructured } from "./parse-structured";

describe("parseStructured", () => {
  it("parses JSON", () => {
    expect(parseStructured('{"a":[1,true,null]}', "json")).toEqual({
      ok: true,
      value: { a: [1, true, null] },
    });
  });

  it.each([
    ["json", '{"id":1234567890123456789,"ids":[-9007199254740993],"n":42,"f":0.5,"e":1e21}'],
    ["yaml", "id: 1234567890123456789\nids: [-9007199254740993]\nn: 42\nf: 0.5\ne: 1e21\n"],
  ] as const)("keeps every digit of a large integer in %s", (format, text) => {
    expect(parseStructured(text, format)).toEqual({
      ok: true,
      value: { id: 1234567890123456789n, ids: [-9007199254740993n], n: 42, f: 0.5, e: 1e21 },
    });
  });

  it("keeps every digit of a large integer in JSON Lines", () => {
    expect(parseStructured('{"id":1234567890123456789}\n{"id":2}\n', "jsonl")).toEqual({
      ok: true,
      value: [{ id: 1234567890123456789n }, { id: 2 }],
    });
  });

  it("keeps a large integer on one line of mixed JSON Lines", () => {
    expect(parseStructured('{"n":1}\n[9007199254740993,"x"]\n{"s":"abc"}\n', "jsonl")).toEqual({
      ok: true,
      value: [{ n: 1 }, [9007199254740993n, "x"], { s: "abc" }],
    });
  });

  it("splits 16-digit integers at the safe limit", () => {
    expect(
      parseStructured("[9007199254740991,-9007199254740991,9007199254740993,-9007199254740993]", "json"),
    ).toEqual({
      ok: true,
      value: [9007199254740991, -9007199254740991, 9007199254740993n, -9007199254740993n],
    });
  });

  it("shows deeply nested JSON without large integers as a tree", () => {
    const depth = 20000;
    const result = parseStructured("[".repeat(depth) + "1" + "]".repeat(depth), "json");
    expect(result.ok).toBe(true);
  });

  it("still reports a YAML key repeated as 1 and 1.0", () => {
    expect(parseStructured("{1: A, 1.0: B}\n", "yaml").ok).toBe(false);
  });

  it("keeps adjacent large integer YAML keys apart", () => {
    expect(
      parseStructured("1234567890123456789: A\n1234567890123456790: B\n", "yaml"),
    ).toEqual({ ok: true, value: { "1234567890123456789": "A", "1234567890123456790": "B" } });
  });

  it("still reports a repeated large integer YAML key", () => {
    expect(
      parseStructured("1234567890123456789: A\n1234567890123456789: B\n", "yaml").ok,
    ).toBe(false);
  });

  it.each([
    "9007199254740992: A\n9007199254740992.0: B\n",
    "9007199254740992.0: A\n9007199254740992: B\n",
  ])("still reports a large integer YAML key repeated as a float: %j", (text) => {
    expect(parseStructured(text, "yaml").ok).toBe(false);
  });

  it.each([
    '9007199254740993: A\n"9007199254740993": B\n',
    '"9007199254740993": A\n9007199254740993: B\n',
    '-9007199254740993: A\n"-9007199254740993": B\n',
  ])("still reports a large integer YAML key repeated as a string: %j", (text) => {
    expect(parseStructured(text, "yaml").ok).toBe(false);
  });

  it("keeps a large integer YAML key and a different quoted key apart", () => {
    expect(
      parseStructured('9007199254740993: A\n"9007199254740994": B\n', "yaml"),
    ).toEqual({ ok: true, value: { "9007199254740993": "A", "9007199254740994": "B" } });
  });

  it("keeps every digit of a YAML 1.1 sexagesimal integer", () => {
    expect(parseStructured("%YAML 1.1\n---\nid: 150119987579016:33\n", "yaml")).toEqual({
      ok: true,
      value: { id: 9007199254740993n },
    });
  });

  it("shows a self-referencing YAML alias as a tree", () => {
    const result = parseStructured("&a [*a]\n", "yaml");
    expect(result.ok).toBe(true);
    const value = (result as { value: unknown[] }).value;
    expect(value[0]).toBe(value);
  });

  it("reads safe YAML hex, octal and integer keys as numbers", () => {
    expect(parseStructured("a: 0x1F\nb: 0o17\n7: c\n", "yaml")).toEqual({
      ok: true,
      value: { a: 31, b: 15, "7": "c" },
    });
  });

  it("reports why JSON failed", () => {
    const result = parseStructured('{"a":', "json");
    expect(result.ok).toBe(false);
    expect(!result.ok && result.message).toBeTruthy();
  });

  it("parses JSON Lines into a list, skipping blank lines", () => {
    expect(parseStructured('{"n":1}\n\n{"n":2}\r\n', "jsonl")).toEqual({
      ok: true,
      value: [{ n: 1 }, { n: 2 }],
    });
  });

  it("names the JSON Lines line that failed", () => {
    const result = parseStructured('{"n":1}\n{oops}\n', "jsonl");
    expect(result.ok).toBe(false);
    expect(!result.ok && result.message).toMatch(/^Line 2: /);
  });

  it("parses YAML", () => {
    expect(parseStructured("name: web\nports:\n  - 80\n  - 443\n", "yaml")).toEqual({
      ok: true,
      value: { name: "web", ports: [80, 443] },
    });
  });

  it("shows a multi-document YAML stream as a list of documents", () => {
    expect(parseStructured("kind: A\n---\nkind: B\n", "yaml")).toEqual({
      ok: true,
      value: [{ kind: "A" }, { kind: "B" }],
    });
  });

  it("treats an empty YAML file as null", () => {
    expect(parseStructured("", "yaml")).toEqual({ ok: true, value: null });
  });

  it("reports YAML syntax errors", () => {
    const result = parseStructured("a: [1, 2\nb: 3", "yaml");
    expect(result.ok).toBe(false);
  });

  it("refuses runaway alias expansion instead of hanging", () => {
    const bomb = [
      "a: &a [x, x, x, x, x, x, x, x, x]",
      "b: &b [*a, *a, *a, *a, *a, *a, *a, *a, *a]",
      "c: &c [*b, *b, *b, *b, *b, *b, *b, *b, *b]",
      "d: &d [*c, *c, *c, *c, *c, *c, *c, *c, *c]",
      "e: [*d, *d, *d, *d, *d, *d, *d, *d, *d]",
    ].join("\n");
    expect(parseStructured(bomb, "yaml").ok).toBe(false);
  });
});
