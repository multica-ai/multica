// @vitest-environment node
import { describe, expect, it } from "vitest";
import { withIdempotencyKey } from "./comment-idempotency";

const request = { content: "ping", parentId: "root-1", attachmentIds: ["file-1"] };

describe("withIdempotencyKey", () => {
  it("gives every comment its own random UUID, even when the text repeats", () => {
    const first = withIdempotencyKey(request, null).idempotencyKey;
    expect(first).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
    expect(withIdempotencyKey(request, null).idempotencyKey).not.toBe(first);
  });

  it("keeps the key of a failed comment sent again unchanged", () => {
    const failed = withIdempotencyKey(request, null);
    expect(withIdempotencyKey({ ...request }, failed)).toEqual(failed);
  });

  it.each([{ content: "ping!" }, { parentId: undefined }, { attachmentIds: undefined }])(
    "uses a new key when the failed comment was changed: %o",
    (change) => {
      const failed = withIdempotencyKey(request, null);
      expect(withIdempotencyKey({ ...request, ...change }, failed).idempotencyKey).not.toBe(
        failed.idempotencyKey,
      );
    },
  );
});
