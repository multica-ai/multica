import { onlineManager, useMutation, useQueryClient, type InfiniteData, type QueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { UnansweredError } from "../api/errors";
import { projectKeys } from "./queries";
import { chatKeys } from "../chat/queries";
import { issueKeys } from "../issues/queries";
import { autopilotKeys } from "../autopilots/queries";
import { useWorkspaceId } from "../hooks";
import { refreshFeaturesOnLockedError } from "../billing/paid-features";
import { useRecentContextStore } from "../chat/recent-context-store";
import { clearIssueSurfaceViewState } from "../issues/stores/surface-view-store";
import { issueScopeKey } from "../issues/surface/scope";
import type { ChatMessage, ChatMessagesPage, Project, ProjectCheckinStatus, CreateProjectRequest, UpdateProjectRequest, ListProjectsResponse } from "../types";

export function useCreateProject() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (data: CreateProjectRequest) => api.createProject(data),
    onError: (err) => refreshFeaturesOnLockedError(qc, wsId, err),
    onSuccess: (newProject) => {
      qc.setQueryData<ListProjectsResponse>(projectKeys.list(wsId), (old) =>
        old && !old.projects.some((p) => p.id === newProject.id)
          ? { ...old, projects: [...old.projects, newProject], total: old.total + 1 }
          : old,
      );
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
    },
  });
}

export function useRunProjectCheckin(id: string, sessionId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const queryKey = projectKeys.checkin(wsId, id, sessionId);
  return useMutation({
    mutationFn: () => api.runProjectCheckin(id),
    // An error belongs to the run visible when this request started.
    onMutate: () => ({ previousRunAt: qc.getQueryData<ProjectCheckinStatus>(queryKey)?.at }),
    // A run is an explicit request for now. Never replay it on reconnect.
    networkMode: "always",
    retry: false,
    onSuccess: async (run) => {
      await qc.cancelQueries({ queryKey });
      qc.setQueryData(queryKey, run);
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey });
    },
  });
}

/** Saves the check-in instructions; null restores the default. */
export function useUpdateProjectCheckinInstructions(id: string, sessionId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const queryKey = projectKeys.checkin(wsId, id, sessionId);
  return useMutation({
    mutationFn: (instructions: string | null) =>
      api.updateProject(id, { checkin_instructions: instructions }),
    // Only the owner-only check-in status carries the text, not the project.
    onSuccess: async (_project, instructions) => {
      await qc.cancelQueries({ queryKey });
      qc.setQueryData<ProjectCheckinStatus>(queryKey, (old) =>
        old && { ...old, instructions: instructions ?? "" },
      );
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey });
    },
  });
}

export function useCompactProjectChat(id: string, sessionId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api.compactProjectChat(id),
    // Explicit user action — never replay automatically on reconnect.
    networkMode: "always",
    retry: false,
    onSuccess: (res) => {
      const notice = res.notice_message;
      if (!notice || !sessionId) return;
      qc.setQueryData<ChatMessage[]>(chatKeys.messages(sessionId), (old) => {
        if (!old) return old;
        if (old.some((m) => m.id === notice.id)) return old;
        return [...old, notice];
      });
      qc.setQueryData<InfiniteData<ChatMessagesPage>>(chatKeys.messagesPage(sessionId), (old) => {
        if (!old || old.pages.length === 0) return old;
        if (old.pages.some((p) => p.messages.some((m) => m.id === notice.id))) return old;
        const nextPages = old.pages.slice();
        const latest = nextPages[0]!;
        nextPages[0] = { ...latest, messages: [...latest.messages, notice] };
        return { ...old, pages: nextPages };
      });
    },
  });
}

const PROJECT_WRITE = "project-update";

// Projects that owe a re-read, per client: `wsId:projectId`.
const rereadsOwed = new WeakMap<QueryClient, Set<string>>();

// Pays a project's re-read once no description of it is on its way: a read
// before that shows the text from before it, and the editor would take that
// over. Decided when a write reaches its terminal state, not in onSettled, as
// for the inbox (MUL-7286). One waiting for a connection holds nothing up.
function owedProjectRereads(qc: QueryClient): Set<string> {
  const existing = rereadsOwed.get(qc);
  if (existing) return existing;
  const owed = new Set<string>();
  rereadsOwed.set(qc, owed);
  qc.getMutationCache().subscribe((event) => {
    if (event.type !== "updated") return;
    if (event.action.type !== "success" && event.action.type !== "error") return;
    const [kind, wsId] = event.mutation.options.mutationKey ?? [];
    if (kind !== PROJECT_WRITE || typeof wsId !== "string") return;
    const { id } = event.mutation.state.variables as { id: string };
    if (!owed.has(`${wsId}:${id}`)) return;
    const sending = qc.isMutating({
      mutationKey: [PROJECT_WRITE, wsId],
      predicate: ({ state }) => {
        const vars = state.variables as { id: string } & UpdateProjectRequest;
        return vars.id === id && vars.description !== undefined && !state.isPaused;
      },
    });
    if (sending > 0) return;
    owed.delete(`${wsId}:${id}`);
    void qc.invalidateQueries({ queryKey: projectKeys.detail(wsId, id) });
  });
  return owed;
}

export function useUpdateProject() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationKey: [PROJECT_WRITE, wsId],
    mutationFn: ({ id, ...data }: { id: string } & UpdateProjectRequest) =>
      api.updateProject(id, data),
    onMutate: ({ id, ...data }) => {
      qc.cancelQueries({ queryKey: projectKeys.list(wsId) });
      qc.cancelQueries({ queryKey: projectKeys.detail(wsId, id), exact: true });
      const prevList = qc.getQueryData<ListProjectsResponse>(projectKeys.list(wsId));
      const prevDetail = qc.getQueryData<Project>(projectKeys.detail(wsId, id));
      qc.setQueryData<ListProjectsResponse>(projectKeys.list(wsId), (old) =>
        old ? { ...old, projects: old.projects.map((p) => (p.id === id ? { ...p, ...data } : p)) } : old,
      );
      qc.setQueryData<Project>(projectKeys.detail(wsId, id), (old) =>
        old ? { ...old, ...data } : old,
      );
      return { prevList, prevDetail, id };
    },
    onError: (err, { id, ...data }, ctx) => {
      // The server may have a save that got no answer, and the refetch below
      // tells. Until then an edit has to build on it, not on the text before.
      if (err instanceof UnansweredError) return;
      // Undo this project's fields only, and only where it is still cached: a
      // refused read may have dropped it while the update was in flight. A field
      // that changed since is newer than this save.
      const undo = (now: Project, before: Project): Project => {
        const fields = (Object.keys(data) as (keyof typeof data & keyof Project)[]).filter((f) => now[f] === data[f]);
        return { ...now, ...Object.fromEntries(fields.map((f) => [f, before[f]])) };
      };
      const prevRow = ctx?.prevList?.projects.find((p) => p.id === id);
      if (prevRow) {
        qc.setQueryData<ListProjectsResponse>(projectKeys.list(wsId), (old) =>
          old && { ...old, projects: old.projects.map((p) => (p.id === id ? undo(p, prevRow) : p)) },
        );
      }
      const prevDetail = ctx?.prevDetail;
      if (prevDetail) {
        qc.setQueryData<Project>(projectKeys.detail(wsId, id), (old) => old && undo(old, prevDetail));
      }
      refreshFeaturesOnLockedError(qc, wsId, err);
    },
    onSettled: (_data, _err, vars) => {
      owedProjectRereads(qc).add(`${wsId}:${vars.id}`);
      qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
      // A project's status is a filter dimension of the issue table, so
      // changing it moves issues in and out of a filtered window. Nothing
      // in the issue payload changes, so only this invalidation can
      // refresh it — the global staleTime is Infinity.
      if ("status" in vars) {
        qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
      }
    },
  });
}

export class ProjectDeletionOfflineError extends Error {
  constructor() {
    super("You're offline. Reconnect and try deleting again.");
    this.name = "ProjectDeletionOfflineError";
  }
}

export function useDeleteProject() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    // Fail offline deletions instead of queuing a destructive action behind a modal.
    networkMode: "always",
    retry: false,
    mutationFn: (id: string) => {
      if (!onlineManager.isOnline()) throw new ProjectDeletionOfflineError();
      return api.deleteProject(id);
    },
    onSuccess: async (_data, id) => {
      // Reads started during DELETE may still contain the removed project.
      await qc.cancelQueries({ queryKey: projectKeys.list(wsId) });
      qc.setQueryData<ListProjectsResponse>(projectKeys.list(wsId), (old) =>
        old && old.projects.some((p) => p.id === id)
          ? { ...old, projects: old.projects.filter((p) => p.id !== id), total: old.total - 1 }
          : old,
      );
      qc.removeQueries({ queryKey: projectKeys.detail(wsId, id) });
      useRecentContextStore.getState().forgetContext(wsId, { type: "project", id });
      clearIssueSurfaceViewState(issueScopeKey({ type: "project", projectId: id }));
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
      // Deleting a project removes its status from the workspace, so a table
      // window filtered on that status still holds its issues. The realtime
      // event invalidates too, but a delivery gap must not leave the window
      // wrong forever — the global staleTime is Infinity.
      qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
    },
  });
}

function useWriteProjectToCache() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return (project: Project) => {
    qc.setQueryData<ListProjectsResponse>(projectKeys.list(wsId), (old) =>
      old ? { ...old, projects: old.projects.map((p) => (p.id === project.id ? { ...p, ...project } : p)) } : old,
    );
    qc.setQueryData<Project>(projectKeys.detail(wsId, project.id), (old) =>
      old ? { ...old, ...project } : project,
    );
  };
}

export function useArchiveProject() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const writeProject = useWriteProjectToCache();
  return useMutation({
    mutationFn: (id: string) => api.archiveProject(id),
    onSuccess: ({ paused_autopilot_ids: _paused, ...project }) => writeProject(project),
    onSettled: (_data, _err, id) => {
      qc.invalidateQueries({ queryKey: projectKeys.detail(wsId, id) });
      qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
      // Archiving pauses the autopilots that file into the project.
      qc.invalidateQueries({ queryKey: autopilotKeys.all(wsId) });
    },
  });
}

export function useRestoreProject() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const writeProject = useWriteProjectToCache();
  return useMutation({
    mutationFn: (id: string) => api.restoreProject(id),
    onSuccess: (project) => writeProject(project),
    onSettled: (_data, _err, id) => {
      qc.invalidateQueries({ queryKey: projectKeys.detail(wsId, id) });
      qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
    },
  });
}

// A workspace owner adding themselves to a private project they could not see.
// Everything keyed on project visibility may have changed for them, the same
// as when someone else adds them.
export function useJoinPrivateProject() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (id: string) => api.joinPrivateProject(id),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: projectKeys.all(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
    },
  });
}

export function useSetProjectSubscription() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: ({ id, subscribed }: { id: string; subscribed: boolean }) =>
      api.setProjectSubscription(id, subscribed),
    onSuccess: (subscribed, { id }) => {
      qc.setQueryData(projectKeys.subscription(wsId, id), subscribed);
      // Issue subscriber lists include project subscribers, so any open issue
      // of this project may have just gained or lost the caller.
      qc.invalidateQueries({ queryKey: issueKeys.subscribersAll() });
    },
  });
}
