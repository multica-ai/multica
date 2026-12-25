// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

afterEach(() => vi.unstubAllGlobals());

describe("unarchiveInbox", () => {
  const unarchive = (body: unknown) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json(body)));
    return new ApiClient("https://api.example.test").unarchiveInbox("item-1");
  };

  it("reports a closed question that stayed archived", async () => {
    await expect(unarchive({ id: "item-1", archived: true, count: 0 })).resolves.toMatchObject({ archived: true, count: 0 });
  });

  it.each([null, {}, { archived: false }, { archived: "no", count: "0" }, { archived: false, count: -1 }])(
    "treats an unreadable count as unknown: %j",
    async (body) => {
      await expect(unarchive(body)).resolves.toMatchObject({ archived: false, count: null });
    },
  );
});
