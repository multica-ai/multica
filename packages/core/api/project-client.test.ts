// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

const project = {
  id: "project", workspace_id: "workspace", title: "Project", description: null,
  icon: null, status: "planned", priority: "none", lead_type: null, lead_id: null,
  created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z",
};

const endpoints = ["list", "get", "create", "update"] as const;
afterEach(() => vi.unstubAllGlobals());

describe("project API response boundaries", () => {
  it("fails closed on a malformed channel or invalid permissions", async () => {
    const feed = { visibility: "workspace", lead: "atlas", can_call: true, messages: [] };
    vi.stubGlobal("fetch", vi.fn()
      .mockResolvedValueOnce(Response.json({ ...feed, can_call: "true" }))
      .mockResolvedValueOnce(Response.json({ ...feed, messages: [{ id: "missing-author" }] }))
      .mockResolvedValueOnce(Response.json(null)));
    const client = new ApiClient("https://api.example.test");
    const read = () => client.getProjectChannel("project", { workspaceId: "workspace" });
    expect(await read()).toEqual({ ...feed, can_call: false });
    const empty = { visibility: "", lead: null, can_call: false, messages: [] };
    expect(await read()).toEqual(empty);
    expect(await read()).toEqual(empty);
  });

  it("lists channel follow-ups, drops malformed ones and tolerates an older server", async () => {
    const wakeup = { id: "w", chat_session_id: "room", kind: "at", status: "active", title: "Ship", requester_id: "u", requester_name: "Lee" };
    const fetcher = vi.fn()
      .mockResolvedValueOnce(Response.json([wakeup, { ...wakeup, id: "x", requester_name: 42 }, { ...wakeup, kind: "future" }]))
      .mockResolvedValueOnce(Response.json(null))
      .mockResolvedValueOnce(Response.json({ error: "not found" }, { status: 404 }));
    vi.stubGlobal("fetch", fetcher);
    const client = new ApiClient("https://api.example.test");
    const rows = await client.listProjectChannelWakeups("project");
    expect(fetcher.mock.calls[0]?.[0]).toBe("https://api.example.test/api/projects/project/channel/wakeups");
    expect(rows.map((w) => [w.id, w.requester_name])).toEqual([["w", "Lee"], ["x", undefined]]);
    expect(await client.listProjectChannelWakeups("project")).toEqual([]);
    expect(await client.listProjectChannelWakeups("project")).toEqual([]);
  });

  it.each(["getProjectCheckin", "runProjectCheckin"] as const)("parses %s without inventing a successful result", async (name) => {
    const fetcher = vi.fn()
      .mockResolvedValueOnce(Response.json({ status: "running", manual: true, overdue: true, instructions: "", default_instructions: "Default" }))
      .mockResolvedValueOnce(Response.json({ status: "future", brief: 42, instructions: 42, default_instructions: null }))
      .mockResolvedValueOnce(Response.json(null));
    vi.stubGlobal("fetch", fetcher);
    const client = new ApiClient("https://api.example.test");
    expect(await client[name]("project")).toMatchObject({ status: "running", manual: true, overdue: true, instructions: "", default_instructions: "Default" });
    expect(fetcher.mock.calls[0]?.[0]).toBe("https://api.example.test/api/projects/project/checkin" + (name === "runProjectCheckin" ? "/run" : ""));
    expect(fetcher.mock.calls[0]?.[1]?.method ?? "GET").toBe(name === "runProjectCheckin" ? "POST" : "GET");
    const unknown = await client[name]("project");
    expect(unknown).toMatchObject({ status: "unknown", manual: false });
    expect(unknown.instructions ?? unknown.default_instructions).toBeUndefined();
    expect(await client[name]("project")).toMatchObject({ status: "unknown", overdue: false });
  });

  it.each(endpoints)("validates %s responses from older backends", async (endpoint) => {
    const body = endpoint === "list" ? { projects: [project], total: 1 } : project;
    vi.stubGlobal("fetch", vi.fn().mockImplementation(async () =>
      new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } }),
    ));
    const client = new ApiClient("https://api.example.test");
    const result = endpoint === "list" ? (await client.listProjects()).projects[0] :
      endpoint === "get" ? await client.getProject("project") :
      endpoint === "create" ? await client.createProject({ title: "Project" }) :
      await client.updateProject("project", { title: "Project" });
    expect(result).toMatchObject({ id: "project", creator_type: null, creator_id: null });
  });

  it.each(endpoints)("falls back on malformed %s responses", async (endpoint) => {
    vi.stubGlobal("fetch", vi.fn().mockImplementation(async () =>
      new Response(JSON.stringify({ id: 42, projects: "invalid" }), { headers: { "Content-Type": "application/json" } }),
    ));
    const client = new ApiClient("https://api.example.test");
    if (endpoint === "list") {
      expect(await client.listProjects()).toEqual({ projects: [], total: 0 });
    } else {
      const result = endpoint === "get" ? await client.getProject("project") :
        endpoint === "create" ? await client.createProject({ title: "Project" }) :
        await client.updateProject("project", { title: "Project" });
      expect(result).toMatchObject({ id: "", creator_type: null, creator_id: null });
    }
  });
});
