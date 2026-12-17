// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { QueryClient } from "@tanstack/react-query";
import type { Workspace } from "../types";
import { applyWorkspaceUpdatedToCache } from "../realtime/use-realtime-sync";
import { WorkspaceWriteResponseSchema } from "../api/workspace-write-schema";
import { parseWithFallback } from "../api/schema";
import { workspaceKeys } from "./queries";
import { mergeWorkspaceUpdate, withWorkspaceSetting, workspaceSettingsDiffer } from "./workspace-settings-cache";

function workspace(overrides: Partial<Workspace> = {}): Workspace {
  return {
    id: "ws-1",
    name: "Test",
    slug: "test",
    description: null,
    context: null,
    settings: {},
    repos: [],
    issue_prefix: "TES",
    avatar_url: null,
    created_at: "2026-12-08T00:00:00Z",
    updated_at: "2026-12-08T00:00:10Z",
    ...overrides,
  };
}

describe("mergeWorkspaceUpdate", () => {
  it("takes the event's fields but keeps list-only fields and the cached settings", () => {
    const merged = mergeWorkspaceUpdate(
      workspace({ pinned_at: "2026-12-01T00:00:00Z", settings: { squad_handoff_daily_limit: 30 } }),
      workspace({ name: "Renamed", settings: { squad_handoff_daily_limit: 5 } }),
    );
    expect(merged.name).toBe("Renamed");
    expect(merged.pinned_at).toBe("2026-12-01T00:00:00Z");
    expect(merged.settings).toEqual({ squad_handoff_daily_limit: 30 });
  });
});

describe("workspaceSettingsDiffer", () => {
  it("ignores key order and treats missing settings as empty", () => {
    expect(workspaceSettingsDiffer({ a: 1, b: { c: 2, d: 3 } }, { b: { d: 3, c: 2 }, a: 1 })).toBe(false);
    expect(workspaceSettingsDiffer(undefined, {})).toBe(false);
    expect(workspaceSettingsDiffer({ a: 1 }, { a: 2 })).toBe(true);
  });
});

describe("withWorkspaceSetting", () => {
  it("sets or clears one key and keeps the rest", () => {
    const ws = workspace({ settings: { a: 1, squad_handoff_round_limit: 3 } });
    expect(withWorkspaceSetting(ws, "squad_handoff_round_limit", 7).settings).toEqual({ a: 1, squad_handoff_round_limit: 7 });
    expect(withWorkspaceSetting(ws, "squad_handoff_round_limit", undefined).settings).toEqual({ a: 1 });
  });
});

describe("workspace:updated", () => {
  it("keeps pinned_at, ignores an older same-second event's settings, and refetches", () => {
    const qc = new QueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [
      workspace({ pinned_at: "2026-12-01T00:00:00Z", settings: { squad_handoff_daily_limit: 30 } }),
    ]);
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    // An event from an earlier write, same second, arriving after the newer value.
    applyWorkspaceUpdatedToCache(qc, { workspace: workspace({ settings: { squad_handoff_daily_limit: 5 } }) });
    const [ws] = qc.getQueryData<Workspace[]>(workspaceKeys.list())!;
    expect(ws!.pinned_at).toBe("2026-12-01T00:00:00Z");
    expect(ws!.settings).toEqual({ squad_handoff_daily_limit: 30 });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: workspaceKeys.list() });
  });

  it("does not roll back a save's own result applied before an older event", () => {
    const qc = new QueryClient();
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), [workspace({ settings: { squad_handoff_round_limit: 5 } })]);
    // The settings section applies its save's response (round 30) ...
    qc.setQueryData<Workspace[]>(workspaceKeys.list(), (old) =>
      old?.map((ws) => withWorkspaceSetting(ws, "squad_handoff_round_limit", 30)),
    );
    // ... then the event of the earlier save (round 5, same second) arrives.
    applyWorkspaceUpdatedToCache(qc, { workspace: workspace({ settings: { squad_handoff_round_limit: 5 } }) });
    expect(qc.getQueryData<Workspace[]>(workspaceKeys.list())![0]!.settings).toEqual({ squad_handoff_round_limit: 30 });
  });
});

describe("WorkspaceWriteResponseSchema", () => {
  const parse = (raw: unknown) => parseWithFallback(raw, WorkspaceWriteResponseSchema, null, { endpoint: "test" });

  it("accepts a workspace", () => {
    expect(parse(workspace({ settings: { squad_handoff_round_limit: 7 } }))).toMatchObject({
      id: "ws-1",
      settings: { squad_handoff_round_limit: 7 },
      slug: "test",
    });
  });

  it("falls back to null for malformed responses", () => {
    for (const bad of [null, "ok", {}, { id: "ws-1" }, { id: "ws-1", settings: 5, updated_at: "x" }, { id: 1, settings: {}, updated_at: "x" }]) {
      expect(parse(bad)).toBeNull();
    }
  });
});
