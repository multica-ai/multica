// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentRuntime, RuntimeProfile } from "@multica/core/types";
import { canDeleteRuntime } from "./runtime-permissions";

function runtime(overrides: Partial<AgentRuntime> = {}): AgentRuntime {
  return {
    id: "runtime-1",
    workspace_id: "ws-1",
    daemon_id: "daemon-1",
    name: "Codex (MacBook)",
    runtime_mode: "local",
    provider: "codex",
    launch_header: "",
    status: "offline",
    device_info: "MacBook",
    metadata: {},
    owner_id: "owner",
    visibility: "private",
    last_seen_at: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

const profile: RuntimeProfile = {
  id: "profile-1",
  workspace_id: "ws-1",
  daemon_id: "daemon-1",
  display_name: "Team Codex",
  protocol_family: "codex",
  command_name: "team-codex",
  description: null,
  fixed_args: [],
  visibility: "workspace",
  created_by: "owner",
  enabled: true,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

describe("canDeleteRuntime", () => {
  it.each([
    ["the owner", { isAdmin: false, userId: "owner" }, true],
    ["an admin", { isAdmin: true, userId: "someone" }, true],
    ["another member", { isAdmin: false, userId: "someone" }, false],
    ["a signed-out viewer", { isAdmin: false, userId: null }, false],
  ])("decides whether %s can delete a registered runtime", (_who, viewer, expected) => {
    expect(canDeleteRuntime({ runtime: runtime(), profile: null, ...viewer })).toBe(
      expected,
    );
  });

  it("keeps a runtime that is still registering", () => {
    expect(
      canDeleteRuntime({
        runtime: runtime({ metadata: { pending_custom_runtime: true } }),
        profile: null,
        isAdmin: true,
        userId: "owner",
      }),
    ).toBe(false);
  });

  it("leaves a custom-profile runtime to admins, and only while its profile is known", () => {
    const custom = runtime({ profile_id: "profile-1" });
    expect(
      canDeleteRuntime({ runtime: custom, profile, isAdmin: true, userId: "someone" }),
    ).toBe(true);
    expect(
      canDeleteRuntime({ runtime: custom, profile, isAdmin: false, userId: "owner" }),
    ).toBe(false);
    expect(
      canDeleteRuntime({ runtime: custom, profile: null, isAdmin: true, userId: "owner" }),
    ).toBe(false);
  });
});
