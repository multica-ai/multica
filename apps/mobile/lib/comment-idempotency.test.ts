// @vitest-environment node
import { describe, expect, it } from "vitest";
import { createIdempotencyKey, isSameComment } from "./comment-idempotency";

const request = { content: "ping", parentId: "root-1", attachmentIds: ["file-1"] };

describe("createIdempotencyKey", () => {
  it("gives every comment its own random UUID", () => {
    const first = createIdempotencyKey();
    expect(first).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
    expect(createIdempotencyKey()).not.toBe(first);
  });
});

describe("isSameComment", () => {
  it("matches an unchanged comment", () => {
    expect(isSameComment(request, { ...request, attachmentIds: ["file-1"] })).toBe(true);
  });

  it.each([
    { content: "ping!" },
    { parentId: undefined },
    { attachmentIds: undefined },
    { attachmentIds: ["file-2", "file-1"] },
  ])("does not match when anything changed: %o", (change) => {
    expect(isSameComment(request, { ...request, ...change })).toBe(false);
  });
});
