// @vitest-environment node

import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

const client = new ApiClient("https://example.test");
afterEach(() => { vi.unstubAllGlobals(); });

it("scopes preview and creation to the destination and drops unknown preview fields", async () => {
  const fetchMock = vi.fn()
    .mockResolvedValueOnce(Response.json({ name: "Reviewer", source_version: "v1", max_concurrent_tasks: 3, tool_details_visibility: "restricted", custom_env: { TOKEN: "secret" } }))
    .mockResolvedValueOnce(Response.json({ id: "new", workspace_id: "target" }));
  vi.stubGlobal("fetch", fetchMock);
  const draft = await client.previewAgentCopy("source", "agent", "target");
  expect(draft.skill_names).toEqual([]);
  expect(draft).not.toHaveProperty("custom_env");
  await client.copyAgentToWorkspace("source", "agent", "target", { name: draft.name, source_version: draft.source_version, runtime_id: "rt" });
  for (const [url, options] of fetchMock.mock.calls) {
    expect(url).toContain("source_workspace_id=source");
    expect(new Headers(options.headers).get("X-Workspace-ID")).toBe("target");
    expect(options.method).toBe("POST");
  }
});

it("rejects malformed previews and results for another workspace", async () => {
  vi.stubGlobal("fetch", vi.fn()
    .mockResolvedValueOnce(Response.json({ name: 42 }))
    .mockResolvedValueOnce(Response.json({ id: "new", workspace_id: "other" })));
  await expect(client.previewAgentCopy("source", "agent", "target")).rejects.toThrow();
  await expect(client.copyAgentToWorkspace("source", "agent", "target", {
    name: "Reviewer", source_version: "v1", runtime_id: "rt",
  })).rejects.toThrow();
});
