// @vitest-environment node
import { describe, expect, it } from "vitest";
import { normalizePreviewUrl } from "./page-preview";

describe("normalizePreviewUrl", () => {
  it("accepts http and https urls", () => {
    expect(normalizePreviewUrl("https://localhost:3000/app")).toBe(
      "https://localhost:3000/app",
    );
    expect(normalizePreviewUrl("http://127.0.0.1:5173")).toBe("http://127.0.0.1:5173/");
  });

  it("assumes https when no scheme is given", () => {
    expect(normalizePreviewUrl("example.com/docs")).toBe("https://example.com/docs");
  });

  it("keeps query strings — the page needs them, redaction happens at capture", () => {
    expect(normalizePreviewUrl("https://app.test/cb?token=abc")).toBe(
      "https://app.test/cb?token=abc",
    );
  });

  it("rejects non-web schemes and empty input", () => {
    expect(normalizePreviewUrl("javascript:alert(1)")).toBeNull();
    expect(normalizePreviewUrl("file:///etc/passwd")).toBeNull();
    expect(normalizePreviewUrl("   ")).toBeNull();
    expect(normalizePreviewUrl("not a url")).toBeNull();
  });
});
