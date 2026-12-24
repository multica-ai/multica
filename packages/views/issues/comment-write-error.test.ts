// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ApiError } from "@multica/core/api";

import { commentWriteErrorMessage } from "./comment-write-error";
import en from "../locales/en/issues.json";

type Leaf = string | Record<string, unknown>;

// Resolves the selector against the real en bundle and interpolates the
// options, so the test fails if a key or a placeholder is missing.
const t = ((selector: (bundle: unknown) => Leaf, options?: Record<string, string>) => {
  const value = selector(en as unknown);
  if (typeof value !== "string") throw new Error("selector did not resolve to a string");
  return value.replace(/\{\{(\w+)\}\}/g, (_, name: string) => options?.[name] ?? `{{${name}}}`);
}) as Parameters<typeof commentWriteErrorMessage>[1];

describe("commentWriteErrorMessage", () => {
  const tooLong = () =>
    new ApiError("content must be at most 65536 characters (got 70000)", 413, "Payload Too Large", {
      code: "field_too_long",
      field: "content",
      max_chars: 65536,
      actual_chars: 70000,
    });

  it("states the limit and the comment's length for an over-limit comment", () => {
    const message = commentWriteErrorMessage(tooLong(), t, "fallback", "en");
    expect(message).toContain("65,536");
    expect(message).toContain("70,000");
    expect(message).not.toContain("{{");
  });

  it("formats the counts with the UI locale, not the runtime default", () => {
    const message = commentWriteErrorMessage(tooLong(), t, "fallback", "de");
    expect(message).toContain("65.536");
    expect(message).toContain("70.000");
  });

  it("explains a request too large to read without counts", () => {
    const err = new ApiError("request body too large", 413, "Payload Too Large", { error: "request body too large" });
    expect(commentWriteErrorMessage(err, t, "fallback", "en")).toBe(en.comment.too_large);
  });

  it("keeps the server message or the fallback for other failures", () => {
    expect(
      commentWriteErrorMessage(new ApiError("invalid comment type", 400, "Bad Request"), t, "fallback", "en"),
    ).toBe("invalid comment type");
    expect(commentWriteErrorMessage(null, t, "fallback", "en")).toBe("fallback");
  });
});
