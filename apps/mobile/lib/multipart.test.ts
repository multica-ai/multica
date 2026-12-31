import { describe, expect, it } from "vitest";
import { encodeMultipartFormData } from "./multipart";

describe("encodeMultipartFormData", () => {
  it("encodes binary file bytes and text fields into a valid RFC 7578 multipart body", async () => {
    const pngBytes = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff]);
    const encoded = encodeMultipartFormData(
      {
        fieldName: "file",
        filename: "项目 截图.png",
        contentType: "image/png",
        bytes: pngBytes,
      },
      [
        { name: "chat_session_id", value: "session-123" },
        { name: "issue_id", value: "" },
      ],
      "----TestBoundary1234",
    );

    expect(encoded.contentType).toBe("multipart/form-data; boundary=----TestBoundary1234");
    expect(encoded.body).toBeInstanceOf(Uint8Array);

    // Parse back using the Fetch standard Response.formData() parser to verify wire compliance
    const parsed = (await new Response(encoded.body, {
      headers: { "Content-Type": encoded.contentType },
    }).formData()) as unknown as { get(name: string): string | File | null };

    expect(parsed.get("chat_session_id")).toBe("session-123");
    expect(parsed.get("issue_id")).toBeNull();
    const uploaded = parsed.get("file");
    expect(uploaded).toBeInstanceOf(File);
    const file = uploaded as File;
    expect(file.name).toBe("项目 截图.png");
    expect(file.type).toBe("image/png");
    expect(new Uint8Array(await file.arrayBuffer())).toEqual(pngBytes);
  });

  it("sanitizes header injection characters and path separators in filenames", async () => {
    const encoded = encodeMultipartFormData(
      {
        fieldName: "file",
        filename: 'dir/sub\\a"b\r\nX-Injected: 1.pdf',
        contentType: "application/pdf\r\nX-Bad: 1",
        bytes: new TextEncoder().encode("PDF-DATA"),
      },
      [],
      "----SafeBoundary",
    );

    const decoded = new TextDecoder().decode(encoded.body);
    expect(decoded).not.toContain("\r\nX-Injected:");
    expect(decoded).not.toContain("\r\nX-Bad:");
    expect(decoded).toContain('filename="dir_sub_a\\"bX-Injected: 1.pdf"');
  });
});
