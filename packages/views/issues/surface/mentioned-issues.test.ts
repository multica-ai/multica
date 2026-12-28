// @vitest-environment node

import { describe, expect, it } from "vitest";
import { MAX_MARKDOWN_CHARS } from "../../rich-content/markdown-limit";
import { extractMentionedIssueRefs, resolveMentionedIssueIds } from "./mentioned-issues";

const A = "019d61d5-0000-7000-8000-000000000001";
const B = "019d61d5-0000-7000-8000-000000000002";
const C = "019d61d5-0000-7000-8000-000000000003";
const SELF = "019d61d5-0000-7000-8000-000000000099";

describe("mentioned-issues", () => {
  it("extracts UUID mentions and bare identifiers in reading order while skipping code and links", () => {
    const { tokens, bareIdentifiers } = extractMentionedIssueRefs([
      `Review [MUL-1](mention://issue/${A}), bare MUL-2, and \`MUL-999\` or https://example.com/MUL-888.`,
      `Follow up on [MUL-3](mention://issue/${C}), [MUL-1](mention://issue/${A}), and MUL-2 again.`,
    ]);

    expect(bareIdentifiers).toEqual(["MUL-2"]);
    expect(tokens).toEqual([
      { kind: "uuid", id: A },
      { kind: "identifier", identifier: "MUL-2" },
      { kind: "uuid", id: C },
    ]);
  });

  it("filters bare identifiers by the active workspace prefix while keeping explicit UUID mentions", () => {
    const { tokens, bareIdentifiers } = extractMentionedIssueRefs(
      [
        `Cross-workspace MUL-10 and OPS-42 stay plain text, while DEV-2, [OPS-1](mention://issue/${A}), and DEV-7 match.`,
        "Also ignore non-issue tokens like UTF-8 and SHA-256.",
      ],
      { issuePrefix: "dev" },
    );

    expect(bareIdentifiers).toEqual(["DEV-2", "DEV-7"]);
    expect(tokens).toEqual([
      { kind: "identifier", identifier: "DEV-2" },
      { kind: "uuid", id: A },
      { kind: "identifier", identifier: "DEV-7" },
    ]);
  });

  it("skips explicit mentions and bare identifiers inside inline code and fenced code blocks", () => {
    const fenced = [
      "```md",
      `[DEV-1](mention://issue/${A}) and DEV-2`,
      "```",
      `Inline \`[DEV-3](mention://issue/${B})\` and \`DEV-4\`, real DEV-5 and [DEV-6](mention://issue/${C}).`,
    ].join("\n");

    const { tokens, bareIdentifiers } = extractMentionedIssueRefs([fenced], {
      issuePrefix: "DEV",
    });

    expect(bareIdentifiers).toEqual(["DEV-5"]);
    expect(tokens).toEqual([
      { kind: "identifier", identifier: "DEV-5" },
      { kind: "uuid", id: C },
    ]);
  });

  it("skips plain-text blocks past MAX_MARKDOWN_CHARS while still scanning normal blocks", () => {
    const hugeJson = JSON.stringify(
      Array.from({ length: 4000 }, (_, i) => ({
        id: i,
        identifier: `MUL-${i}`,
        link: `[MUL-${i}](mention://issue/${A})`,
      })),
    );
    expect(hugeJson.length).toBeGreaterThan(MAX_MARKDOWN_CHARS);

    const exactBoundary = `${"a".repeat(MAX_MARKDOWN_CHARS - 6)} MUL-5`;
    expect(exactBoundary.length).toBe(MAX_MARKDOWN_CHARS);

    const { tokens, bareIdentifiers } = extractMentionedIssueRefs(
      [hugeJson, `Normal [MUL-2](mention://issue/${B})`, exactBoundary],
      { issuePrefix: "MUL" },
    );

    expect(bareIdentifiers).toEqual(["MUL-5"]);
    expect(tokens).toEqual([
      { kind: "uuid", id: B },
      { kind: "identifier", identifier: "MUL-5" },
    ]);
  });

  it("resolves tokens to deduplicated UUIDs and excludes the host issue itself", () => {
    const { tokens } = extractMentionedIssueRefs([
      `Self [MUL-99](mention://issue/${SELF}), first [MUL-1](mention://issue/${A}), bare MUL-2, unresolved MUL-404, dup MUL-1, dup MUL-2.`,
    ]);

    const ids = resolveMentionedIssueIds(tokens, {
      excludeId: SELF,
      resolveIdentifier: (identifier) => {
        if (identifier === "MUL-2") return B;
        if (identifier === "MUL-1") return A;
        return null;
      },
    });

    expect(ids).toEqual([A, B]);
  });
});
