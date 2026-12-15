// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseUnifiedDiff } from "./parse-diff";

const SAMPLE_DIFF = `diff --git a/src/hello.ts b/src/hello.ts
index 1111111..2222222 100644
--- a/src/hello.ts
+++ b/src/hello.ts
@@ -1,3 +1,4 @@
 export function greet(name: string) {
-  return "hi " + name;
+  const clean = name.trim();
+  return \`hello \${clean}\`;
 }
diff --git a/src/new.ts b/src/new.ts
new file mode 100644
--- /dev/null
+++ b/src/new.ts
@@ -0,0 +1,2 @@
+export const VERSION = 2;
+export default VERSION;
diff --git a/old.txt b/renamed.txt
rename from old.txt
rename to renamed.txt
--- a/old.txt
+++ b/renamed.txt
@@ -1 +1 @@
-alpha
+beta
`;

describe("parseUnifiedDiff", () => {
  it("parses multi-file unified diffs with accurate line numbers and stats", () => {
    const parsed = parseUnifiedDiff(SAMPLE_DIFF);
    expect(parsed.files).toHaveLength(3);
    expect(parsed.totalAdditions).toBe(5);
    expect(parsed.totalDeletions).toBe(2);

    const first = parsed.files[0]!;
    expect(first.displayPath).toBe("src/hello.ts");
    expect(first.status).toBe("modified");
    expect(first.additions).toBe(2);
    expect(first.deletions).toBe(1);
    expect(first.lines.find((l) => l.kind === "del")).toEqual({
      kind: "del",
      content: '  return "hi " + name;',
      oldLine: 2,
      newLine: null,
    });
    expect(first.lines.filter((l) => l.kind === "add")[0]).toEqual({
      kind: "add",
      content: "  const clean = name.trim();",
      oldLine: null,
      newLine: 2,
    });

    const added = parsed.files[1]!;
    expect(added.status).toBe("added");
    expect(added.displayPath).toBe("src/new.ts");
    expect(added.additions).toBe(2);

    const renamed = parsed.files[2]!;
    expect(renamed.status).toBe("renamed");
    expect(renamed.displayPath).toBe("old.txt → renamed.txt");
  });

  it("handles binary diff entries without crashing", () => {
    const parsed = parseUnifiedDiff(
      "diff --git a/logo.png b/logo.png\nBinary files a/logo.png and b/logo.png differ\n",
    );
    expect(parsed.files).toHaveLength(1);
    expect(parsed.files[0]?.binary).toBe(true);
  });

  it("returns empty files for non-diff text", () => {
    expect(parseUnifiedDiff("just plain text\nno hunks here").files).toHaveLength(0);
  });
});
