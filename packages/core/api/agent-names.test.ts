// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

afterEach(() => vi.unstubAllGlobals());

const list = (response: Response) => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response));
  return new ApiClient("https://api.example.test").listAgentNames();
};

describe("listAgentNames", () => {
  it("returns the names and tolerates a missing avatar", async () => {
    await expect(list(Response.json([{ id: "a-1", name: "Release Bot" }]))).resolves.toEqual([
      { id: "a-1", name: "Release Bot", avatar_url: null },
    ]);
  });

  it("names nobody when the body is malformed", async () => {
    await expect(list(Response.json({ agents: [] }))).resolves.toEqual([]);
  });

  // Null rather than a failure: a failed query is asked again by every avatar
  // that mounts.
  it("reports a server from before the endpoint as null", async () => {
    await expect(list(new Response("404 page not found", { status: 404 }))).resolves.toBeNull();
  });
});
