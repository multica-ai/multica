import { describe, expect, it } from "vitest";
import type { Attachment } from "@multica/core/types";
import { standaloneAttachments } from "./attachment-dedup";
import { attachmentReference, composerContent } from "./composer-content";
import { preprocessMobileMarkdown } from "./markdown/preprocess";

const ID = "01a2d533-1f45-7a4c-bc60-c27644fe005e";
const URL = `/api/attachments/${ID}/download`;

function attachment(filename: string, contentType: string): Attachment {
  return {
    id: ID,
    filename,
    content_type: contentType,
    markdown_url: URL,
  } as Attachment;
}

describe("attachmentReference", () => {
  it("embeds an image and renders no second card for it", () => {
    const record = attachment("photo.jpg", "image/jpeg");
    const reference = attachmentReference(record);

    expect(reference).toBe(`![photo.jpg](${URL})`);
    expect(standaloneAttachments([record], reference)).toEqual([]);
  });

  it("writes a file card that mobile turns into a link", () => {
    const record = attachment("clip (1).mp4", "video/mp4");
    const reference = attachmentReference(record);

    expect(reference).toBe(`!file[clip \\(1\\).mp4](${URL})`);
    expect(preprocessMobileMarkdown(reference, [record])).toBe(
      `[📎 clip (1).mp4](${URL})`,
    );
    expect(standaloneAttachments([record], reference)).toEqual([]);
  });

  it("falls back to the download path without a server URL", () => {
    const record = { ...attachment("a.pdf", "application/pdf"), markdown_url: "" };

    expect(attachmentReference(record)).toBe(`!file[a.pdf](${URL})`);
  });
});

describe("composerContent", () => {
  const completed = { status: "completed", reference: "![a](x)" };
  const failed = { status: "failed" };

  it("keeps typed text and mentions without adding references", () => {
    expect(composerContent(" hola ", "@agent", [completed])).toBe("@agent hola");
    expect(composerContent("  ", "@agent", [completed])).toBe("@agent");
  });

  it("sends uploaded files as the message when nothing is typed", () => {
    expect(
      composerContent("  ", "", [completed, failed, { ...completed, reference: "!file[b](y)" }]),
    ).toBe("![a](x)\n\n!file[b](y)");
  });

  it("is empty when there is nothing to send", () => {
    expect(composerContent("", "", [failed])).toBe("");
  });
});
