/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider, QueryObserver, useQuery } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import { useRecentContextStore } from "../chat/recent-context-store";
import { createQueryClient } from "../query-client";
import type { ListProjectsResponse, Project } from "../types";
import { useUpdateProject } from "./mutations";
import { projectDetailOptions, projectKeys, projectMembersOptions } from "./queries";

vi.mock("../hooks", () => ({ useWorkspaceId: () => "ws-1" }));

const project = { id: "p1", title: "Secret" } as Project;
const other = { id: "p2", title: "Other" } as Project;
const detailKey = projectKeys.detail("ws-1", "p1");
const listKey = projectKeys.list("ws-1");
const membersKey = projectKeys.members("ws-1", "p1");
const refusal = (status = 404) => new ApiError("project not found", status, "");
const busy = () => new ApiError("busy", 503, "");

describe("a project the server refuses", () => {
  let qc: QueryClient;
  let getProject: ReturnType<typeof vi.fn>;
  let updateProject: ReturnType<typeof vi.fn>;
  let getProjectMembers: ReturnType<typeof vi.fn>;
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );
  const seed = () => {
    qc.setQueryData<Project>(detailKey, project);
    qc.setQueryData<ListProjectsResponse>(listKey, { projects: [project, other], total: 2 });
    qc.setQueryData(projectKeys.detail("ws-1", "p2"), other);
    qc.setQueryData(membersKey, { members: [{ user_id: "u1" }] });
    qc.setQueryData(projectKeys.activity("ws-1", "p1"), { pages: [], pageParams: [] });
    useRecentContextStore.getState().recordVisit("ws-1", { type: "project", id: "p1", label: "Secret" });
    useRecentContextStore.getState().recordVisit("ws-1", { type: "project", id: "p2", label: "Other" });
  };
  const refetchDetail = () => act(() => qc.refetchQueries({ queryKey: detailKey, exact: true }));

  beforeEach(() => {
    qc = createQueryClient();
    getProject = vi.fn();
    updateProject = vi.fn();
    getProjectMembers = vi.fn().mockRejectedValue(refusal());
    setApiInstance({ getProject, updateProject, getProjectMembers } as unknown as ApiClient);
    seed();
  });

  afterEach(() => {
    qc.clear();
    useRecentContextStore.setState({ byWorkspace: {} });
  });

  it.each([403, 404])("drops everything read from it after a %i, and nothing else", async (status) => {
    getProject.mockRejectedValue(refusal(status));
    const page = renderHook(() => useQuery(projectDetailOptions("ws-1", "p1")), { wrapper });
    const members = renderHook(() => useQuery(projectMembersOptions("ws-1", "p1")), { wrapper });
    expect(page.result.current.data).toEqual(project);
    await refetchDetail();

    await waitFor(() => expect(page.result.current.error).toMatchObject({ status }));
    expect(page.result.current.data).toBeUndefined();
    expect(page.result.current.isLoading).toBe(false);
    expect(members.result.current.data).toBeUndefined();
    expect(qc.getQueryData(projectKeys.activity("ws-1", "p1"))).toBeUndefined();
    expect(qc.getQueryData(listKey)).toEqual({ projects: [other], total: 1 });
    expect(qc.getQueryData(projectKeys.detail("ws-1", "p2"))).toEqual(other);
    expect(useRecentContextStore.getState().byWorkspace["ws-1"]?.map((visit) => visit.id)).toEqual(["p2"]);
  });

  it("is not asked for again a second later", async () => {
    vi.useFakeTimers();
    try {
      getProject.mockRejectedValueOnce(refusal()).mockRejectedValue(busy());
      const stop = new QueryObserver(qc, projectDetailOptions("ws-1", "p1")).subscribe(() => {});
      const refetch = qc.refetchQueries({ queryKey: detailKey, exact: true });
      await vi.advanceTimersByTimeAsync(60_000);
      await refetch;
      stop();
    } finally {
      vi.useRealTimers();
    }
    expect(getProject).toHaveBeenCalledTimes(1);
    expect(qc.getQueryState(detailKey)?.error).toMatchObject({ status: 404 });
  });

  it("stays gone when a later read fails for another reason, and returns with access", async () => {
    // A client that retries everything: the refusal is followed by a 503.
    qc = new QueryClient({ defaultOptions: { queries: { retry: 1, retryDelay: 0, staleTime: Infinity } } });
    seed();
    getProject.mockRejectedValueOnce(refusal()).mockRejectedValue(busy());
    const page = renderHook(() => useQuery(projectDetailOptions("ws-1", "p1")), { wrapper });
    await refetchDetail();
    await waitFor(() => expect(page.result.current.error).toMatchObject({ status: 503 }));
    expect(page.result.current.data).toBeUndefined();

    getProject.mockResolvedValue(project);
    await refetchDetail();
    await waitFor(() => expect(page.result.current.data).toEqual(project));
  });

  it("keeps the project through a passing failure", async () => {
    getProject.mockRejectedValue(busy());
    qc.setQueryDefaults(["projects"], { retry: false });
    const page = renderHook(() => useQuery(projectDetailOptions("ws-1", "p1")), { wrapper });
    await refetchDetail();
    await waitFor(() => expect(page.result.current.error).toMatchObject({ status: 503 }));
    expect(page.result.current.data).toEqual(project);
    expect(qc.getQueryData(listKey)).toEqual({ projects: [project, other], total: 2 });
  });

  it("is not restored by an update that fails after the refusal", async () => {
    let failUpdate!: (error: unknown) => void;
    updateProject.mockReturnValue(new Promise((_, reject) => (failUpdate = reject)));
    getProject.mockRejectedValue(refusal());
    const { result } = renderHook(
      () => ({ page: useQuery(projectDetailOptions("ws-1", "p1")), update: useUpdateProject() }),
      { wrapper },
    );
    await act(async () => {
      const update = result.current.update.mutateAsync({ id: "p1", title: "Renamed" }).catch(() => {});
      await vi.waitFor(() => expect(qc.getQueryData<Project>(detailKey)?.title).toBe("Renamed"));
      await qc.refetchQueries({ queryKey: detailKey, exact: true });
      failUpdate(refusal());
      await update;
    });
    expect(qc.getQueryData(detailKey)).toBeUndefined();
    expect(qc.getQueryData(listKey)).toEqual({ projects: [other], total: 1 });
  });

  it("undoes a failed update of a project that is still there", async () => {
    updateProject.mockRejectedValue(busy());
    const { result } = renderHook(() => useUpdateProject(), { wrapper });
    await act(async () => {
      await result.current.mutateAsync({ id: "p1", title: "Renamed" }).catch(() => {});
    });
    expect(qc.getQueryData(detailKey)).toEqual(project);
    expect(qc.getQueryData(listKey)).toEqual({ projects: [project, other], total: 2 });
  });
});
