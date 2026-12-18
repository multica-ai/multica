// @vitest-environment node
import { expect, it } from "vitest";
import { parsePatch, patchRows } from "./pull-request-patch";

const patch = [
  "@@ -5,3 +5,2 @@ function example() {",
  " keep",
  "-first",
  "-second",
  "+replacement",
  "@@ -20,0 +20,1 @@",
  "+tail",
  "\\ No newline at end of file",
].join("\n");

it("pairs replacement blocks without consuming the next hunk or inventing line numbers", () => {
  const lines = parsePatch(patch, "example.ts");
  const rows = patchRows(lines, true, true);
  expect(rows.map(({ left, right }) => [left?.oldLine, right?.newLine])).toEqual([
    [undefined, undefined],
    [5, 5],
    [6, 6],
    [7, undefined],
    [undefined, undefined],
    [undefined, 20],
    [null, null],
  ]);
  expect(rows[4]?.hunk?.text).toContain("\\ No newline at end of file");
  expect(rows[2]?.right?.content).toBe("replacement");
});

it("copies complete hunks when context is collapsed and preserves unified order", () => {
  const rows = patchRows(parsePatch(patch, "notes"), false, false);
  expect(rows[0]?.hunk?.text).toBe(patch.split("\n@@ -20")[0]);
  expect(rows.slice(1, 4).map((row) => row.left?.kind)).toEqual(["del", "del", "add"]);
  expect(patchRows(parsePatch("", "image.png"), true, true)).toEqual([]);
});

it("treats source markup as code", () => {
  const [, line] = parsePatch("@@ -0,0 +1 @@\n+const html = '<img src=x>';", "a.ts");
  expect(line?.html).toContain("hljs-string");
  expect(line?.html).not.toContain("<img");
});
