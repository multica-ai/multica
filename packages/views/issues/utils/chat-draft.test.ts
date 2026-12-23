// @vitest-environment node
import { describe, expect, it } from "vitest";
import { commentChatDraft, issueAgentId, issueChatDraft, quoteMarkdown } from "./chat-draft";

const ISSUE = { id: "11111111-2222-3333-4444-555555555555", identifier: "MUL-7" };
const SQUADS = [{ id: "squad-1", leader_id: "agent-lead" }];

describe("issueAgentId", () => {
  it("returns an agent assignee", () => {
    expect(issueAgentId({ assignee_type: "agent", assignee_id: "agent-1" }, SQUADS)).toBe("agent-1");
  });

  it("returns a squad assignee's leader", () => {
    expect(issueAgentId({ assignee_type: "squad", assignee_id: "squad-1" }, SQUADS)).toBe("agent-lead");
  });

  it("returns null for an unknown squad, a member, or no assignee", () => {
    expect(issueAgentId({ assignee_type: "squad", assignee_id: "squad-2" }, SQUADS)).toBeNull();
    expect(issueAgentId({ assignee_type: "member", assignee_id: "user-1" }, SQUADS)).toBeNull();
    expect(issueAgentId({ assignee_type: null, assignee_id: null }, SQUADS)).toBeNull();
  });
});

describe("chat drafts", () => {
  it("starts an issue chat from the issue's mention", () => {
    expect(issueChatDraft(ISSUE)).toBe(`[MUL-7](mention://issue/${ISSUE.id}) `);
  });

  it("starts a comment chat from the issue, the comment link and the quoted comment", () => {
    expect(commentChatDraft(ISSUE, "https://app.example/acme/issues/MUL-7#comment-c1", "first\nsecond\n")).toBe(
      `[MUL-7](mention://issue/${ISSUE.id}) https://app.example/acme/issues/MUL-7#comment-c1\n\n> first\n> second\n\n`,
    );
  });

  it("leaves the quote out for an empty comment", () => {
    expect(commentChatDraft(ISSUE, "https://x/#comment-c1", "  ")).toBe(
      `[MUL-7](mention://issue/${ISSUE.id}) https://x/#comment-c1\n\n`,
    );
  });

  it("quotes each line", () => {
    expect(quoteMarkdown("  a\nb  ")).toBe("> a\n> b");
  });
});
