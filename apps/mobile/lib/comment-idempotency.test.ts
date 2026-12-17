// @vitest-environment node
import { describe, expect, it } from "vitest";
import { createIdempotencyKey, findReusableKey } from "./comment-idempotency";

const target = { wsId: "workspace-1", issueId: "issue-1", authorId: "user-1" };
const request = { ...target, content: "ping", parentId: "root-1", attachmentIds: ["file-1"] };

describe("createIdempotencyKey", () => {
  it("gives every comment its own random UUID", () => {
    const first = createIdempotencyKey();
    expect(first).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
    expect(createIdempotencyKey()).not.toBe(first);
  });
});

describe("findReusableKey", () => {
  it("reuses the key of an earlier send of the same comment", () => {
    expect(findReusableKey({ ...request }, [{ ...request, idempotencyKey: "key-1" }])).toBe("key-1");
  });

  it("finds nothing without an earlier send", () => {
    expect(findReusableKey(request, [])).toBeUndefined();
  });

  it.each([
    { content: "ping!" },
    { parentId: undefined },
    { attachmentIds: undefined },
    { attachmentIds: ["file-2", "file-1"] },
    { issueId: "issue-2" },
    { wsId: "workspace-2" },
    { authorId: "user-2" },
  ])("does not reuse the key when anything changed: %o", (change) => {
    expect(
      findReusableKey({ ...request, ...change }, [{ ...request, idempotencyKey: "key-1" }]),
    ).toBeUndefined();
  });
});
