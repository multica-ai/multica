import type { Issue, Squad } from "@multica/core/types";

type IssueRef = Pick<Issue, "id" | "identifier">;

/** Quotes text as a Markdown blockquote, one `> ` per line. */
export function quoteMarkdown(text: string): string {
  return text.trim().split("\n").map((line) => `> ${line}`).join("\n");
}

function issueMention(issue: IssueRef): string {
  return `[${issue.identifier}](mention://issue/${issue.id})`;
}

/**
 * The agent that answers for an issue: its agent assignee, or the leader of
 * its squad assignee. Null when a member or nobody is assigned.
 */
export function issueAgentId(
  issue: Pick<Issue, "assignee_type" | "assignee_id">,
  squads: readonly Pick<Squad, "id" | "leader_id">[],
): string | null {
  if (!issue.assignee_id) return null;
  if (issue.assignee_type === "agent") return issue.assignee_id;
  if (issue.assignee_type === "squad") return squads.find((s) => s.id === issue.assignee_id)?.leader_id ?? null;
  return null;
}

/** A chat draft about an issue: its mention, which the agent resolves itself. */
export function issueChatDraft(issue: IssueRef): string {
  return `${issueMention(issue)} `;
}

/**
 * A chat draft about one comment: the issue's mention, the comment's deep
 * link (its id lets the agent open the thread), and the comment quoted so the
 * conversation starts from it.
 */
export function commentChatDraft(issue: IssueRef, commentUrl: string, content: string): string {
  const quote = content.trim() ? `\n\n${quoteMarkdown(content)}` : "";
  return `${issueMention(issue)} ${commentUrl}${quote}\n\n`;
}
