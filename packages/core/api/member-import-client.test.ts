// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

afterEach(() => vi.unstubAllGlobals());

function respondWith(body: unknown) {
  vi.stubGlobal("fetch", vi.fn().mockImplementation(async () =>
    new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } }),
  ));
  return new ApiClient("https://api.example.test");
}

describe("member import API response boundaries", () => {
  it("fills defaults on sparse source and candidate rows", async () => {
    const sources = await respondWith([{ id: "ws" }]).listMemberImportSources("target");
    expect(sources).toEqual([{ id: "ws", name: "", slug: "", candidate_count: 0 }]);

    const candidates = await respondWith([{ user_id: "u", target_role: "owner" }])
      .listMemberImportCandidates("target", "ws");
    expect(candidates).toEqual([{
      user_id: "u", name: "", email: "", avatar_url: null, source_role: "member", target_role: "member",
    }]);
  });

  it("maps unknown skip reasons to failed", async () => {
    const result = await respondWith({ added: [], skipped: [{ user_id: "u", reason: "new_reason" }] })
      .importMembers("target", { source_workspace_id: "ws", user_ids: ["u"] });
    expect(result.skipped).toEqual([{ user_id: "u", reason: "failed" }]);
  });

  it("falls back on malformed responses", async () => {
    expect(await respondWith({ nope: true }).listMemberImportSources("target")).toEqual([]);
    expect(await respondWith("invalid").listMemberImportCandidates("target", "ws")).toEqual([]);
    expect(await respondWith({ added: "invalid" }).importMembers("target", { source_workspace_id: "ws", user_ids: [] }))
      .toEqual({ added: [], skipped: [] });
  });
});
