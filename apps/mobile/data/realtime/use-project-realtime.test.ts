import { QueryClient } from "@tanstack/react-query";
import { beforeEach, expect, it, vi } from "vitest";

import { projectKeys } from "@/data/queries/projects";
import { useProjectRealtime } from "./use-project-realtime";
import { useProjectsRealtime } from "./use-projects-realtime";

type EventHandler = (payload: unknown) => void;
type SubscriptionSetup = (ws: unknown, wsId: string) => (() => void)[];

const state = vi.hoisted(() => ({
  qc: undefined as unknown as QueryClient,
  setups: [] as SubscriptionSetup[],
}));

vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQueryClient: () => state.qc,
}));
vi.mock("@/lib/use-ws-subscriptions", () => ({
  useWSSubscriptions: (setup: SubscriptionSetup) => state.setups.push(setup),
}));
vi.mock("@/data/api", () => ({ api: {} }));

const detail = projectKeys.detail("ws-1", "p1");
const list = projectKeys.list("ws-1");

function emit(type: string, payload: unknown) {
  const handlers: EventHandler[] = [];
  const ws = {
    on: (event: string, handler: EventHandler) => {
      if (event === type) handlers.push(handler);
      return () => {};
    },
    onReconnect: () => () => {},
  };
  state.setups.forEach((setup) => setup(ws, "ws-1"));
  handlers.forEach((handler) => handler(payload));
}

beforeEach(() => {
  state.qc = new QueryClient();
  state.setups = [];
  state.qc.setQueryData(detail, { id: "p1" });
  state.qc.setQueryData(list, [{ id: "p1" }, { id: "p2" }]);
});

it.each(["project:deleted", "project:access_revoked"])("drops the project on %s", (type) => {
  useProjectsRealtime();
  emit(type, { project_id: "p1" });
  expect(state.qc.getQueryData(detail)).toBeUndefined();
  expect(state.qc.getQueryData(list)).toEqual([{ id: "p2" }]);
});

it.each(["project:deleted", "project:access_revoked"])("leaves the open project's screen on %s", (type) => {
  const leave = vi.fn();
  useProjectRealtime("p1", leave);
  emit(type, { project_id: "p2" });
  expect(leave).not.toHaveBeenCalled();
  emit(type, { project_id: "p1" });
  expect(leave).toHaveBeenCalledOnce();
  expect(state.qc.getQueryData(detail)).toBeUndefined();
});
