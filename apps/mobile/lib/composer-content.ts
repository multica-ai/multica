import type { Attachment } from "@multica/core/types";
import { attachmentDownloadPath } from "@multica/core/types";

export function attachmentReference(
  attachment: Pick<Attachment, "id" | "filename" | "content_type" | "markdown_url">,
): string {
  const url = attachment.markdown_url || attachmentDownloadPath(attachment.id);
  const label = attachment.filename.replace(/[[\]\\()]/g, "\\$&");
  return attachment.content_type.startsWith("image/")
    ? `![${label}](${url})`
    : `!file[${label}](${url})`;
}

export function composerContent(
  text: string,
  mentionMarkdown: string,
  attachments: readonly { status: string; reference?: string }[],
): string {
  const typed = [mentionMarkdown, text.trim()].filter(Boolean).join(" ");
  if (typed) return typed;
  return attachments
    .flatMap((attachment) =>
      attachment.status === "completed" && attachment.reference
        ? [attachment.reference]
        : [],
    )
    .join("\n\n");
}
