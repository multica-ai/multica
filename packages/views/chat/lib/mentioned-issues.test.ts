// @vitest-environment node
import { describe, expect, it } from "vitest";
import { mentionedIssueIds } from "./mentioned-issues";

const A = "01a24000-b726-7858-ad24-a170e841b872";
const B = "01a24000-b76a-7259-b64a-cada49c15c4e";

describe("mentionedIssueIds", () => {
  it("lists mentioned issues once each, in order of first appearance", () => {
    expect(
      mentionedIssueIds([
        { content: `Filed [DEV-3](mention://issue/${A}) and [DEV-4](mention://issue/${B}).` },
        { content: `[DEV-4](mention://issue/${B}) blocks [DEV-3](mention://issue/${A}).` },
      ]),
    ).toEqual([A, B]);
  });

  it("skips identifier mentions and other mention kinds", () => {
    expect(
      mentionedIssueIds([{ content: `[DEV-3](mention://issue/DEV-3) [@Ann](mention://member/${A})` }]),
    ).toEqual([]);
  });
});
