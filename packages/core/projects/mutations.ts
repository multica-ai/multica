import { onlineManager, useMutation, useMutationState, useQueryClient, type InfiniteData, type Mutation } from "@tanstack/react-query";
import { api } from "../api";
import { issueViewPrefKeys } from "../issue-views/preferences";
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

export function useSetProjectSkill(wsId: string, projectId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, attached }: { id: string; attached: boolean }) =>
      api.setProjectSkill(projectId, id, attached),
    onSettled: () => qc.invalidateQueries({ queryKey: projectKeys.skills(wsId, projectId) }),
  });
}

export function useCreateProject() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (data: CreateProjectRequest) => api.createProject(data),
    onError: (err) => refreshFeaturesOnLockedError(qc, wsId, err),
    onSuccess: (newProject) => {
      void qc.invalidateQueries({ queryKey: issueViewPrefKeys.scope(wsId, { scope_type: "v1_projects" }) });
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

const updateProjectKey = (wsId: string) => ["updateProject", wsId] as const;

const pendingUpdates = (wsId: string, projectId: string) => ({
  mutationKey: updateProjectKey(wsId),
  status: "pending" as const,
  predicate: (mutation: Mutation) =>
    (mutation.state.variables as { id?: string } | undefined)?.id === projectId,
});

/**
 * The project with its changes still being saved. A read that lands before the
 * server has them, such as one an earlier save set off, cannot show old values.
 */
export function useProjectWithPendingUpdates(project: Project): Project {
  const wsId = useWorkspaceId();
  const pending = useMutationState({
    filters: pendingUpdates(wsId, project.id),
    select: (mutation) => mutation.state.variables as UpdateProjectRequest,
  });
  return pending.length > 0 ? Object.assign({}, project, ...pending) : project;
}

/** Given a project, its saves go out one at a time, in the order they were made. */
export function useUpdateProject(projectId?: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const paint = (id: string, change: UpdateProjectRequest) => {
    qc.setQueryData<ListProjectsResponse>(projectKeys.list(wsId), (old) =>
      old ? { ...old, projects: old.projects.map((p) => (p.id === id ? { ...p, ...change } : p)) } : old,
    );
    qc.setQueryData<Project>(projectKeys.detail(wsId, id), (old) =>
      old ? { ...old, ...change } : old,
    );
  };
  return useMutation({
    mutationKey: updateProjectKey(wsId),
    scope: projectId ? { id: `project:${projectId}` } : undefined,
    mutationFn: ({ id, ...data }: { id: string } & UpdateProjectRequest) =>
      api.updateProject(id, data),
    onMutate: ({ id, ...data }) => {
      qc.cancelQueries({ queryKey: projectKeys.list(wsId) });
      qc.cancelQueries({ queryKey: projectKeys.detail(wsId, id), exact: true });
      const prevList = qc.getQueryData<ListProjectsResponse>(projectKeys.list(wsId));
      const prevDetail = qc.getQueryData<Project>(projectKeys.detail(wsId, id));
      paint(id, data);
      return { prevList, prevDetail, id };
    },
    onSuccess: (_data, { id }) => {
      // A read between two saves may have put an older project back. Show what
      // was just saved, and any later change, until the next read.
      const pending = qc.getMutationCache().findAll(pendingUpdates(wsId, id));
      paint(id, Object.assign({}, ...pending.map((mutation) => mutation.state.variables)));
    },
    onError: (err, _vars, ctx) => {
      // Undo this project's fields only, and only where it is still cached: a
      // refused read may have dropped it while the update was in flight.
      const prevRow = ctx?.prevList?.projects.find((p) => p.id === ctx.id);
      if (prevRow) {
        qc.setQueryData<ListProjectsResponse>(projectKeys.list(wsId), (old) =>
          old && { ...old, projects: old.projects.map((p) => (p.id === prevRow.id ? prevRow : p)) },
        );
      }
      if (ctx?.prevDetail) {
        qc.setQueryData<Project>(projectKeys.detail(wsId, ctx.id), (old) => old && ctx.prevDetail);
      }
      refreshFeaturesOnLockedError(qc, wsId, err);
    },
    onSettled: (_data, _err, vars) => {
      // A later save still under way refetches when it settles; refetching now
      // could paint this older project over its optimistic one.
      if (qc.isMutating(pendingUpdates(wsId, vars.id)) <= 1) {
        qc.invalidateQueries({ queryKey: projectKeys.detail(wsId, vars.id) });
        qc.invalidateQueries({ queryKey: projectKeys.list(wsId) });
      }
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
