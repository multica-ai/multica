import { beforeEach, describe, expect, it, vi } from "vitest";

const mockCall = vi.hoisted(() => vi.fn());
vi.mock("../api", () => ({ api: { callPluginAction: mockCall } }));

import {
  createPluginTask,
  deletePluginDataRecord,
  getPluginDataRecord,
  listPluginAgents,
  listPluginDataRecords,
  listPluginMembers,
  listPluginTasks,
  updatePluginDataRecord,
} from "../api/plugin-extension-client";
import { pluginExtensionKeys } from "./extension-queries";

describe("plugin extension client", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("encodes list filters, limit and cursor", async () => {
    mockCall.mockResolvedValue({ items: [{ id: "r1", title: "A" }], has_more: true, next_cursor: "r1" });
    const result = await listPluginDataRecords("inst-1", "tickets", {
      limit: 10,
      cursor: "r0",
      filters: { status: "open", label: "a b" },
    });

    expect(mockCall).toHaveBeenCalledWith("inst-1", {
      method: "GET",
      path: "/data/tickets?limit=10&cursor=r0&status=open&label=a+b",
    });
    expect(result).toEqual({
      items: [{ id: "r1", title: "A", created_at: "", updated_at: "" }],
      has_more: true,
      next_cursor: "r1",
    });
  });

  it("issues record CRUD with encoded ids and JSON bodies", async () => {
    mockCall.mockResolvedValue({ id: "r1", created_at: "", updated_at: "" });
    await getPluginDataRecord("inst-1", "tickets", "r/1");
    await updatePluginDataRecord("inst-1", "tickets", "r/1", { status: "done" });
    await deletePluginDataRecord("inst-1", "tickets", "r/1");

    expect(mockCall.mock.calls).toEqual([
      ["inst-1", { method: "GET", path: "/data/tickets/r%2F1" }],
      ["inst-1", { method: "PATCH", path: "/data/tickets/r%2F1", body: { status: "done" } }],
      ["inst-1", { method: "DELETE", path: "/data/tickets/r%2F1" }],
    ]);
  });

  it("unwraps tasks, agents and members responses", async () => {
    mockCall.mockResolvedValueOnce({ tasks: [{ id: "t1", issue_id: "i1", agent_id: "a1", status: "queued" }] });
    mockCall.mockResolvedValueOnce({ id: "t2", issue_id: "i1", agent_id: "a1", status: "queued" });
    mockCall.mockResolvedValueOnce({ agents: [{ id: "a1", name: "A", description: "", system_key: "k" }] });
    mockCall.mockResolvedValueOnce({ members: [{ id: "u1", name: "U", role: "member" }] });

    expect(await listPluginTasks("inst-1", "i1")).toMatchObject([{ id: "t1" }]);
    expect(await createPluginTask("inst-1", { issue_id: "i1", agent_id: "a1" })).toMatchObject({ id: "t2" });
    expect(await listPluginAgents("inst-1")).toMatchObject([{ id: "a1", system_key: "k" }]);
    expect(await listPluginMembers("inst-1")).toMatchObject([{ id: "u1", role: "member" }]);
    expect(mockCall.mock.calls.map(([, request]) => request.path)).toEqual([
      "/tasks?issue_id=i1",
      "/tasks",
      "/agents",
      "/members",
    ]);
  });

  it("scopes extension query keys to workspace and installation", () => {
    expect(pluginExtensionKeys.agents("ws-1", "inst-1")[0]).toBe("workspaces");
    expect(pluginExtensionKeys.agents("ws-1", "inst-1")[1]).toBe("ws-1");
    expect(pluginExtensionKeys.agents("ws-1", "inst-1")).not.toEqual(pluginExtensionKeys.agents("ws-2", "inst-1"));
    expect(pluginExtensionKeys.tasks("ws-1", "inst-1", "i1")).not.toEqual(pluginExtensionKeys.tasks("ws-1", "inst-1"));
  });
});
