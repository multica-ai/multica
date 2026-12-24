// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { expect, it, vi } from "vitest";
import { resolveRuntimeLocalSkills, runtimeMcpLoginsOptions } from "./local-skills";

const initiateListLocalSkills = vi.hoisted(() => vi.fn());
vi.mock("../api", () => ({ api: { initiateListLocalSkills } }));

it("isolates login commands from inventory and scopes the cache to the owner", async () => {
  const client = new QueryClient();
  const opts = runtimeMcpLoginsOptions("ws", "rt", "owner");
  const login = { server: "design", agent_id: "iris", command: "login design" };
  initiateListLocalSkills.mockResolvedValue({
    status: "completed", mcp_logins_only: true, mcp_logins: [login], supported: false,
  });
  expect(await client.fetchQuery(opts)).toEqual([{ ...login, warning: "" }]);
  expect(initiateListLocalSkills).toHaveBeenCalledWith("rt", true);
  expect(client.getQueryData(runtimeMcpLoginsOptions("ws", "rt", "other").queryKey)).toBeUndefined();
  expect(await resolveRuntimeLocalSkills("rt")).toEqual({
    skills: [], supported: false, mcpServers: [], mcpSupported: false,
  });
  client.clear();
});

it("ignores older inventory responses and malformed login actions", async () => {
  const client = new QueryClient();
  const opts = runtimeMcpLoginsOptions("ws", "rt", "owner");
  initiateListLocalSkills.mockResolvedValueOnce({ status: "completed", skills: [] });
  expect(await client.fetchQuery(opts)).toBeNull();
  initiateListLocalSkills.mockResolvedValueOnce({
    status: "completed", mcp_logins_only: true, mcp_logins: [{ server: 404 }],
  });
  expect(await client.fetchQuery(opts)).toBeNull();
  initiateListLocalSkills.mockResolvedValueOnce({
    status: "completed", mcp_logins_only: true, mcp_logins: [],
  });
  expect(await client.fetchQuery(opts)).toEqual([]);
  client.clear();
});
