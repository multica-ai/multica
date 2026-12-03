import { Marked } from "marked";
import { parseMentions } from "@multica/core/issues/comment-trigger-outcomes";

const markdown = new Marked({ gfm: false });
const memberHref = /^mention:\/\/member\/([a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12})$/i;

export function mentionedMembers(content: string): Map<string, string> {
  const members = new Map<string, string>();
  if (!content.includes("mention://member/")) return members;
  markdown.walkTokens(markdown.lexer(content), (token) => {
    if (token.type !== "link") return;
    const id = memberHref.exec(token.href)?.[1];
    if (!id || token.href !== `mention://member/${id}` || token.title != null) return;
    const mention = parseMentions(token.raw)[0];
    if (mention?.type === "member" && mention.id === id) {
      members.set(id.toLowerCase(), mention.label.replace(/\\([[\]\\()])/g, "$1"));
    }
  });
  return members;
}
