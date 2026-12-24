// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

afterEach(() => vi.unstubAllGlobals());

function respond(body: unknown) {
  const fetch = vi.fn().mockResolvedValue(Response.json(body));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

const client = () => new ApiClient("https://api.example.test");

describe("batchUpdateAgentEnv", () => {
  it("posts the merge request and parses per-agent results", async () => {
    const fetch = respond({
      dry_run: true,
      results: [
        { agent_id: "a", status: "updated", added: ["BASE_URL"], overwritten: ["API_KEY"], removed: [] },
        { agent_id: "b", status: "skipped", reason: "forbidden", added: [], overwritten: [], removed: [] },
      ],
    });
    await expect(
      client().batchUpdateAgentEnv({
        agent_ids: ["a", "b"],
        set: { API_KEY: "v", BASE_URL: "u" },
        dry_run: true,
      }),
    ).resolves.toEqual({
      dry_run: true,
      results: [
        { agent_id: "a", status: "updated", added: ["BASE_URL"], overwritten: ["API_KEY"], removed: [] },
        { agent_id: "b", status: "skipped", reason: "forbidden", added: [], overwritten: [], removed: [] },
      ],
    });
    const [url, init] = fetch.mock.calls[0]!;
    expect(new URL(url).pathname).toBe("/api/agents/env/batch");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body)).toEqual({
      agent_ids: ["a", "b"],
      set: { API_KEY: "v", BASE_URL: "u" },
      dry_run: true,
    });
  });

  it("reads a status it does not know as skipped, never as updated", async () => {
    respond({ dry_run: false, results: [{ agent_id: "a", status: "queued" }] });
    const response = await client().batchUpdateAgentEnv({ agent_ids: ["a"], unset: ["K"] });
    expect(response.results).toEqual([
      { agent_id: "a", status: "skipped", added: [], overwritten: [], removed: [] },
    ]);
  });

  it("tolerates malformed key lists on a result", async () => {
    respond({ dry_run: "no", results: [{ agent_id: "a", status: "updated", added: "API_KEY", reason: 3 }] });
    await expect(client().batchUpdateAgentEnv({ agent_ids: ["a"], unset: ["K"] })).resolves.toEqual({
      dry_run: false,
      results: [{ agent_id: "a", status: "updated", added: [], overwritten: [], removed: [] }],
    });
  });

  it.each([
    null,
    {},
    { dry_run: false, results: "none" },
    { dry_run: false, results: [{ status: "updated" }] },
    { dry_run: false, results: [{ agent_id: "a" }] },
  ])("reports a malformed response as unconfirmed, not as success: %j", async (body) => {
    respond(body);
    await expect(client().batchUpdateAgentEnv({ agent_ids: ["a"], unset: ["K"] })).resolves.toEqual({
      dry_run: false,
      results: [],
      unconfirmed: true,
    });
  });
});
