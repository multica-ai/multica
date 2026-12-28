// @vitest-environment node

import { describe, expect, it } from "vitest";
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

  it("resolves tokens to deduplicated UUIDs and excludes the host issue itself", () => {
    const { tokens } = extractMentionedIssueRefs([
      `Self [MUL-99](mention://issue/${SELF}), first [MUL-1](mention://issue/${A}), bare MUL-2, unresolved MUL-404, dup MUL-1.`,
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
