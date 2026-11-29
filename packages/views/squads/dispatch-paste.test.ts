// @vitest-environment node

import { describe, expect, it } from "vitest";
import { parseDispatchPaste } from "./dispatch-paste";

describe("parseDispatchPaste", () => {
  it("splits lines into titles and drops empties", () => {
    expect(parseDispatchPaste("design the API\n\nbuild the client\n")).toEqual([
      { title: "design the API" },
      { title: "build the client" },
    ]);
  });

  it("strips markdown task-list markers", () => {
    expect(
      parseDispatchPaste("- [ ] write tests\n- [x] ship the fix\n* [ ] review"),
    ).toEqual([
      { title: "write tests" },
      { title: "ship the fix" },
      { title: "review" },
    ]);
  });

  it("strips bullet and numbered list prefixes", () => {
    expect(parseDispatchPaste("- first\n* second\n1. third\n2) fourth")).toEqual([
      { title: "first" },
      { title: "second" },
      { title: "third" },
      { title: "fourth" },
    ]);
  });

  it("trims surrounding whitespace", () => {
    expect(parseDispatchPaste("   spaced title   ")).toEqual([{ title: "spaced title" }]);
  });

  it("returns nothing for blank input", () => {
    expect(parseDispatchPaste("")).toEqual([]);
    expect(parseDispatchPaste("\n\n   \n")).toEqual([]);
  });

  it("handles CRLF line endings", () => {
    expect(parseDispatchPaste("a\r\nb\r\nc")).toEqual([
      { title: "a" },
      { title: "b" },
      { title: "c" },
    ]);
  });
});
