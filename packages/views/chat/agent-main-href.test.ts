// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { ChatSession } from "@multica/core/types";
import { agentMainHref } from "./agent-main-href";

const main = {
  id: "thread",
  agent_id: "alpha",
  status: "active",
  is_agent_main: true,
} as ChatSession;

describe("agentMainHref", () => {
  it("resolves first visits at the server instead of guessing from history", () => {
    const sessions = [
      { ...main, is_agent_main: undefined, pinned: true },
      { ...main, agent_id: "beta" },
      { ...main, project_id: "project" },
      { ...main, is_project_main: true },
      { ...main, channel_source: { channel_type: "lark", installation_id: "id", route_revision: 1 } },
      { ...main, status: "archived" as const },
    ];
    expect(agentMainHref("/dev/chat", "alpha", sessions)).toBe("/dev/chat?main=alpha");
  });

  it("links to the same main even when a side session appears first", () => {
    const side = { ...main, id: "side", is_agent_main: false };
    expect(agentMainHref("/dev/chat", "alpha", [side, main])).toBe("/dev/chat?session=thread");
  });
});
