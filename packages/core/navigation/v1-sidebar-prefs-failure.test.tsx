// @vitest-environment jsdom
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { IssueViewPreferenceDoc } from "../issue-views/preferences";
import { useV1SidebarActions, useV1SidebarPrefs } from "./v1-sidebar-prefs";

type Scope = "v1_sidebar" | "v1_projects";

const server = vi.hoisted(() => ({
  /** Status each document's reads fail with; unset reads succeed. */
  failWith: {} as Record<string, number | undefined>,
  docs: {} as Record<string, Record<string, unknown>>,
  gets: [] as string[],
  puts: [] as Array<{ scope: string; prefs: Record<string, unknown> }>,
  /** Holds every read until released, to observe a read in flight. */
  gate: null as Promise<void> | null,
}));

vi.mock("../paths/hooks", () => ({ useWorkspaceSlug: () => "acme" }));

vi.mock("../api", () => ({
  api: {
    getIssueViewPreference: async ({ scope_type }: { scope_type: string }) => {
      server.gets.push(scope_type);
      await server.gate;
      const status = server.failWith[scope_type];
      if (status) throw Object.assign(new Error(`HTTP ${status}`), { status });
      return { scope_type, scope_id: null, prefs: server.docs[scope_type] ?? {}, updated_at: "2026-12-25T00:00:00Z" };
    },
    putIssueViewPreference: async (input: { scope_type: string; prefs: IssueViewPreferenceDoc }) => {
      server.puts.push({ scope: input.scope_type, prefs: input.prefs });
      server.docs[input.scope_type] = input.prefs;
      return { scope_type: input.scope_type, scope_id: null, prefs: input.prefs, updated_at: "2026-12-25T00:00:01Z" };
    },
  },
}));

const reads = (scope: Scope) => server.gets.filter((s) => s === scope).length;

function setup() {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retryDelay: 1 } } });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );
  const onReadError = vi.fn();
  const mount = () =>
    renderHook(
      () => ({
        prefs: useV1SidebarPrefs("ws-1", { projects: true }),
        actions: useV1SidebarActions("ws-1", { projects: true, onReadError }),
      }),
      { wrapper },
    );
  return { mount, onReadError };
}

describe("sidebar documents that fail to load", () => {
  beforeEach(() => {
    server.failWith = {};
    server.docs = {
      v1_projects: { projectOrder: ["p1", "p2"], addedProjectIds: ["p1"], removedProjectIds: ["p9"] },
      v1_sidebar: { agentOrder: ["agent:a", "agent:b"], showDocs: false },
    };
    server.gets = [];
    server.puts = [];
    server.gate = null;
  });

  it.each([400, 403, 404, 429])("does not ask again after a %i", async (status) => {
    server.failWith.v1_projects = status;
    const { result } = setup().mount();
    await waitFor(() => expect(result.current.prefs.projectsLoading).toBe(false));
    expect(reads("v1_projects")).toBe(1);
  });

  it("asks twice more after a 5xx", async () => {
    server.failWith.v1_projects = 503;
    const { result } = setup().mount();
    await waitFor(() => expect(result.current.prefs.projectsLoading).toBe(false));
    expect(reads("v1_projects")).toBe(3);
  });

  it.each([
    ["v1_projects", "projectsLoading", 400],
    ["v1_projects", "projectsLoading", 500],
    ["v1_sidebar", "loading", 500],
  ] as const)("a later mount re-reading a failed %s does not report %s again (%i)", async (scope, flag, status) => {
    server.failWith[scope] = status;
    const { mount } = setup();
    const sidebar = mount();
    await waitFor(() => expect(sidebar.result.current.prefs[flag]).toBe(false));
    const before = reads(scope);

    let release!: () => void;
    server.gate = new Promise<void>((resolve) => { release = resolve; });
    mount();
    await waitFor(() => expect(reads(scope)).toBe(before + 1));
    expect(sidebar.result.current.prefs[flag]).toBe(false);
    await act(async () => release());
  });

  it.each([400, 500])("reports a project change it cannot save and writes nothing (%i)", async (status) => {
    server.failWith.v1_projects = status;
    const { mount, onReadError } = setup();
    const { result } = mount();
    await waitFor(() => expect(result.current.prefs.projectsLoading).toBe(false));

    await act(() => result.current.actions.addProject("p3"));
    await act(() => result.current.actions.removeProject("p1"));
    await act(() => result.current.actions.reorderProjects(["p2", "p1"]));
    expect(onReadError).toHaveBeenCalledTimes(3);
    expect(server.puts).toEqual([]);
  });

  it("re-reads the list on the next click and adds to what the server had", async () => {
    server.failWith.v1_projects = 500;
    const { mount, onReadError } = setup();
    const { result } = mount();
    await waitFor(() => expect(result.current.prefs.projectsLoading).toBe(false));

    server.failWith = {};
    await act(async () => {
      await Promise.all([result.current.actions.addProject("p3"), result.current.actions.addProject("p4")]);
    });
    expect(onReadError).not.toHaveBeenCalled();
    expect(server.puts.at(-1)).toEqual({
      scope: "v1_projects",
      prefs: { projectOrder: ["p1", "p2", "p3", "p4"], addedProjectIds: ["p1", "p3", "p4"], removedProjectIds: ["p9"] },
    });
    await waitFor(() => expect(result.current.prefs.projectOrder).toContain("p4"));
  });

  it.each([
    ["after a failed read", 500],
    ["on a loaded list", undefined],
  ])("keeps both changes when two rows are clicked back to back %s", async (_name, status) => {
    server.failWith.v1_projects = status;
    const { mount, onReadError } = setup();
    // Every row on All projects has its own hook instance.
    const first = mount();
    const second = mount();
    await waitFor(() => expect(second.result.current.prefs.projectsLoading).toBe(false));
    await waitFor(() => expect(first.result.current.prefs.loaded).toBe(!status));

    server.failWith = {};
    await act(async () => {
      await Promise.all([
        first.result.current.actions.addProject("p3"),
        second.result.current.actions.addProject("p4"),
      ]);
    });
    expect(onReadError).not.toHaveBeenCalled();
    expect(server.puts.at(-1)?.prefs).toEqual({
      projectOrder: ["p1", "p2", "p3", "p4"],
      addedProjectIds: ["p1", "p3", "p4"],
      removedProjectIds: ["p9"],
    });
  });

  it("applies a click made while the first read is still in flight", async () => {
    let release!: () => void;
    server.gate = new Promise<void>((resolve) => { release = resolve; });
    const { mount, onReadError } = setup();
    const { result } = mount();
    let saved!: Promise<void>;
    act(() => { saved = result.current.actions.addProject("p3"); });
    await act(async () => { release(); await saved; });
    expect(reads("v1_projects")).toBeLessThanOrEqual(2);
    expect(onReadError).not.toHaveBeenCalled();
    expect(server.puts[0]?.prefs.projectOrder).toEqual(["p1", "p2", "p3"]);
  });

  it("covers the layout document too, without losing its saved values", async () => {
    server.failWith.v1_sidebar = 500;
    const { mount, onReadError } = setup();
    const { result } = mount();
    await waitFor(() => expect(result.current.prefs.loading).toBe(false));
    await act(() => result.current.actions.setTopItemVisible("automation", false));
    expect(onReadError).toHaveBeenCalledTimes(1);
    expect(server.puts).toEqual([]);

    server.failWith = {};
    await act(() => result.current.actions.setTopItemVisible("automation", false));
    expect(server.puts[0]?.prefs).toMatchObject({
      showDocs: false,
      showAutomation: false,
      agentOrder: ["agent:a", "agent:b"],
    });
  });

  it("does not save an order dragged on defaults over the saved one", async () => {
    server.failWith.v1_sidebar = 500;
    const { mount, onReadError } = setup();
    const { result } = mount();
    await waitFor(() => expect(result.current.prefs.loading).toBe(false));

    server.failWith = {};
    await act(() => result.current.actions.reorderAgents(["agent:b", "agent:a"]));
    expect(server.puts).toEqual([]);
    expect(onReadError).toHaveBeenCalledTimes(1);
    // The saved list is on screen now, so the next drag saves.
    await waitFor(() => expect(result.current.prefs.agentOrder).toEqual(["agent:a", "agent:b"]));
    await act(() => result.current.actions.reorderAgents(["agent:b", "agent:a"]));
    expect(server.puts[0]?.prefs.agentOrder).toEqual(["agent:b", "agent:a"]);
  });
});
