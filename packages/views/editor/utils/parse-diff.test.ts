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

  it("parses multi-file standard unified diff without diff --git headers", () => {
    const plainUnified = [
      "--- a/first.ts\t2026-12-15 10:00:00",
      "+++ b/first.ts\t2026-12-15 10:01:00",
      "@@ -1,2 +1,2 @@",
      " keep",
      "-old1",
      "+new1",
      "--- a/second.ts\t2026-12-15 10:00:00",
      "+++ b/second.ts\t2026-12-15 10:01:00",
      "@@ -1,2 +1,2 @@",
      " stay",
      "-old2",
      "+new2",
    ].join("\n");

    const parsed = parseUnifiedDiff(plainUnified);
    expect(parsed.files).toHaveLength(2);
    expect(parsed.totalAdditions).toBe(2);
    expect(parsed.totalDeletions).toBe(2);
    expect(parsed.files[0]?.displayPath).toBe("first.ts");
    expect(parsed.files[1]?.displayPath).toBe("second.ts");
  });

  it("preserves pure renames with zero hunks and ignores git format-patch trailers", () => {
    const patch = [
      "From 1234567890abcdef Mon Sep 17 00:00:00 2001",
      "Subject: [PATCH] rename file and update config",
      "",
      "---",
      "diff --git a/old-name.ts b/new-name.ts",
      "similarity index 100%",
      "rename from old-name.ts",
      "rename to new-name.ts",
      "diff --git a/config.json b/config.json",
      "--- a/config.json",
      "+++ b/config.json",
      "@@ -1 +1 @@",
      '-{"v":1}',
      '+{"v":2}',
      "-- ",
      "2.45.0",
    ].join("\n");

    const parsed = parseUnifiedDiff(patch);
    expect(parsed.files).toHaveLength(2);
    expect(parsed.files[0]).toMatchObject({
      status: "renamed",
      displayPath: "old-name.ts → new-name.ts",
      additions: 0,
      deletions: 0,
    });
    expect(parsed.files[1]).toMatchObject({
      displayPath: "config.json",
      additions: 1,
      deletions: 1,
    });
    expect(parsed.totalAdditions).toBe(1);
    expect(parsed.totalDeletions).toBe(1);
  });

  it("does not split active hunks when deleting `-- ...` or adding `++ ...` lines", () => {
    const patch = [
      "diff --git a/notes.md b/notes.md",
      "index 1111111..2222222 100644",
      "--- a/notes.md",
      "+++ b/notes.md",
      "@@ -1 +1 @@",
      "--- removed",
      "+++ added",
    ].join("\n");

    const parsed = parseUnifiedDiff(patch);
    expect(parsed.files).toHaveLength(1);
    expect(parsed.totalAdditions).toBe(1);
    expect(parsed.totalDeletions).toBe(1);
    expect(parsed.files[0]?.displayPath).toBe("notes.md");
    expect(parsed.files[0]?.lines.filter((l) => l.kind === "del")[0]?.content).toBe("-- removed");
    expect(parsed.files[0]?.lines.filter((l) => l.kind === "add")[0]?.content).toBe("++ added");
  });

  it("parses all commits in a multi-commit git format-patch --stdout stream", () => {
    const multiCommitPatch = [
      "From 1111111111111111111111111111111111111111 Mon Sep 17 00:00:00 2001",
      "Subject: [PATCH 1/2] first commit",
      "",
      "---",
      " a.ts | 2 +-",
      " 1 file changed, 1 insertion(+), 1 deletion(-)",
      "",
      "diff --git a/a.ts b/a.ts",
      "--- a/a.ts",
      "+++ b/a.ts",
      "@@ -1 +1 @@",
      "-old",
      "+new",
      "-- ",
      "2.45.0",
      "",
      "From 2222222222222222222222222222222222222222 Mon Sep 17 00:00:00 2001",
      "Subject: [PATCH 2/2] second commit adding parse-xls.ts",
      "",
      "---",
      " packages/views/editor/utils/parse-xls.ts | 2 ++",
      " 1 file changed, 2 insertions(+)",
      "",
      "diff --git a/packages/views/editor/utils/parse-xls.ts b/packages/views/editor/utils/parse-xls.ts",
      "new file mode 100644",
      "--- /dev/null",
      "+++ b/packages/views/editor/utils/parse-xls.ts",
      "@@ -0,0 +1,2 @@",
      "+export const ok = true;",
      "+export default ok;",
      "-- ",
      "2.45.0",
    ].join("\n");

    const parsed = parseUnifiedDiff(multiCommitPatch);
    expect(parsed.files).toHaveLength(2);
    expect(parsed.files[0]?.displayPath).toBe("a.ts");
    expect(parsed.files[0]).toMatchObject({ additions: 1, deletions: 1 });
    expect(parsed.files[1]?.displayPath).toBe("packages/views/editor/utils/parse-xls.ts");
    expect(parsed.files[1]).toMatchObject({ status: "added", additions: 2, deletions: 0 });
    expect(parsed.totalAdditions).toBe(3);
    expect(parsed.totalDeletions).toBe(1);
  });

  it("preserves a deleted `- ` line inside a hunk instead of treating it as a format-patch trailer", () => {
    const patch = [
      "diff --git a/list.md b/list.md",
      "--- a/list.md",
      "+++ b/list.md",
      "@@ -1,2 +1,2 @@",
      "-- ",
      "+- item",
      " tail",
    ].join("\n");

    const parsed = parseUnifiedDiff(patch);
    expect(parsed.files).toHaveLength(1);
    expect(parsed.totalAdditions).toBe(1);
    expect(parsed.totalDeletions).toBe(1);
    expect(parsed.files[0]?.lines.filter((l) => l.kind === "del")[0]?.content).toBe("- ");
  });

  // `git diff` output for the same five changes under each path setting.
  const gitDiff = (
    path: (side: "old" | "new", name: string) => string,
    bare: (name: string) => string,
  ) =>
    [
      `diff --git ${path("old", "a.txt")} ${path("new", "a.txt")}`,
      "index d00491f..1191247 100644",
      `--- ${path("old", "a.txt")}`,
      `+++ ${path("new", "a.txt")}`,
      "@@ -1 +1,2 @@",
      " 1",
      "+2",
      `diff --git ${path("old", "图.bin")} ${path("new", "图.bin")}`,
      "new file mode 100644",
      "index 0000000..d5d0b8b",
      `Binary files /dev/null and ${path("new", "图.bin")} differ`,
      `diff --git ${path("old", "旧 名.txt")} ${path("new", "新名字.txt")}`,
      "similarity index 100%",
      `rename from ${bare("旧 名.txt")}`,
      `rename to ${bare("新名字.txt")}`,
      `diff --git ${path("old", "说明.md")} ${path("new", "说明.md")}`,
      "index d00491f..1191247 100644",
      `--- ${path("old", "说明.md")}`,
      `+++ ${path("new", "说明.md")}`,
      "@@ -1 +1,2 @@",
      " 1",
      "+2",
      `diff --git ${path("old", "b/new one.txt")} ${path("new", "b/new one.txt")}`,
      "new file mode 100644",
      "index 0000000..8ba3a16",
      "--- /dev/null",
      `+++ ${path("new", "b/new one.txt")}\t`,
      "@@ -0,0 +1 @@",
      "+n",
      "",
    ].join("\n");
  const quote = (path: string) => {
    const bytes = [...new TextEncoder().encode(path)];
    if (bytes.every((b) => b < 0x80)) return path;
    return `"${bytes.map((b) => (b < 0x80 ? String.fromCharCode(b) : `\\${b.toString(8)}`)).join("")}"`;
  };

  it.each([
    [
      "quoted non-ASCII paths (git's default)",
      gitDiff((side, name) => quote(`${side === "old" ? "a" : "b"}/${name}`), quote),
    ],
    [
      "core.quotePath=false",
      gitDiff(
        (side, name) => `${side === "old" ? "a" : "b"}/${name}`,
        (name) => name,
      ),
    ],
    [
      "diff.mnemonicPrefix",
      gitDiff(
        (side, name) => `${side === "old" ? "i" : "w"}/${name}`,
        (name) => name,
      ),
    ],
    [
      "diff.noprefix",
      gitDiff(
        (_, name) => name,
        (name) => name,
      ),
    ],
  ])("keeps every change under its own file with %s", (_, patch) => {
    const parsed = parseUnifiedDiff(patch);
    expect(
      parsed.files.map((f) => [f.displayPath, f.status, f.binary, f.additions, f.deletions]),
    ).toEqual([
      ["a.txt", "modified", false, 1, 0],
      ["图.bin", "added", true, 0, 0],
      ["旧 名.txt → 新名字.txt", "renamed", false, 0, 0],
      ["说明.md", "modified", false, 1, 0],
      ["b/new one.txt", "added", false, 1, 0],
    ]);
  });

  it("decodes the C escapes git uses for quotes and control characters", () => {
    const parsed = parseUnifiedDiff(
      [
        String.raw`diff --git "a/say \"hi\"\tnow.txt" "b/say \"hi\"\tnow.txt"`,
        String.raw`--- "a/say \"hi\"\tnow.txt"`,
        String.raw`+++ "b/say \"hi\"\tnow.txt"`,
        "@@ -1 +1 @@",
        "-1",
        "+2",
      ].join("\n"),
    );
    expect(parsed.files.map((f) => f.displayPath)).toEqual(['say "hi"\tnow.txt']);
  });
});
