import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type {
  AssignSkillGroupResponse,
  CreateSkillGroupRequest,
  Skill,
  SkillGroup,
  SkillGroupListResult,
  SkillSummary,
  SkillVisibility,
  UpdateSkillGroupRequest,
} from "../types";
import { skillDetailOptions, workspaceKeys } from "../workspace/queries";

export interface SkillAccessChange {
  skillId: string;
  visibility: SkillVisibility;
  /** Ignored for "workspace", which clears the list. */
  visibleTo: string[];
}

/**
 * Changes who can view a skill. Sends only the access fields, so a draft of
 * the skill's content on the same page is never saved with it.
 *
 * Patches the detail and list caches from the response, then refetches the
 * list and agents: an agent's `skills` (and which of them are restricted) are
 * computed per viewer and move with the list.
 */
export function useUpdateSkillAccess(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ skillId, visibility, visibleTo }: SkillAccessChange) =>
      api.updateSkill(skillId, {
        visibility,
        visible_to: visibility === "members" ? visibleTo : [],
      }),
    onSuccess: (skill) => {
      qc.setQueryData(skillDetailOptions(wsId, skill.id).queryKey, skill);
      qc.setQueryData<SkillSummary[]>(workspaceKeys.skills(wsId), (list) =>
        list?.map((item) =>
          item.id === skill.id
            ? { ...item, visibility: skill.visibility, visible_to: skill.visible_to }
            : item,
        ),
      );
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: workspaceKeys.skills(wsId), exact: true });
      qc.invalidateQueries({ queryKey: workspaceKeys.agents(wsId) });
    },
  });
}

export interface SkillGroupMutationCallbacks<TData, TVariables> {
  onSuccess?: (data: TData, variables: TVariables) => void;
  onError?: (error: Error, variables: TVariables) => void;
}

/**
 * Creates a custom skill group. Awaits the server before appending to cache
 * (never optimistically creates entities).
 */
export function useCreateSkillGroup(
  wsId: string,
  callbacks?: SkillGroupMutationCallbacks<SkillGroup, CreateSkillGroupRequest>,
) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (data: CreateSkillGroupRequest) => api.createSkillGroup(data),
    onSuccess: (created, variables) => {
      qc.setQueryData<SkillGroupListResult>(workspaceKeys.skillGroups(wsId), (prev) => {
        const existing = prev?.groups ?? [];
        if (existing.some((g) => g.id === created.id)) {
          return { groups: existing, supported: true };
        }
        return { groups: [...existing, created], supported: true };
      });
      callbacks?.onSuccess?.(created, variables);
    },
    onError: (err, variables) => {
      callbacks?.onError?.(err, variables);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: workspaceKeys.skillGroups(wsId) });
    },
  });
}

export interface UpdateSkillGroupVariables {
  groupId: string;
  data: UpdateSkillGroupRequest;
}

export function useUpdateSkillGroup(
  wsId: string,
  callbacks?: SkillGroupMutationCallbacks<SkillGroup, UpdateSkillGroupVariables>,
) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ groupId, data }: UpdateSkillGroupVariables) =>
      api.updateSkillGroup(groupId, data),
    onMutate: async ({ groupId, data }) => {
      await qc.cancelQueries({ queryKey: workspaceKeys.skillGroups(wsId) });
      const prevGroups = qc.getQueryData<SkillGroupListResult>(
        workspaceKeys.skillGroups(wsId),
      );
      if (prevGroups) {
        qc.setQueryData<SkillGroupListResult>(workspaceKeys.skillGroups(wsId), {
          ...prevGroups,
          groups: prevGroups.groups.map((g) =>
            g.id === groupId
              ? {
                  ...g,
                  ...(data.name !== undefined ? { name: data.name } : {}),
                  ...(data.description !== undefined
                    ? { description: data.description }
                    : {}),
                }
              : g,
          ),
        });
      }
      return { prevGroups };
    },
    onSuccess: (updated, variables) => {
      qc.setQueryData<SkillGroupListResult>(workspaceKeys.skillGroups(wsId), (prev) =>
        prev
          ? {
              ...prev,
              groups: prev.groups.map((g) => (g.id === updated.id ? updated : g)),
            }
          : prev,
      );
      callbacks?.onSuccess?.(updated, variables);
    },
    onError: (err, variables, ctx) => {
      if (ctx?.prevGroups) {
        qc.setQueryData(workspaceKeys.skillGroups(wsId), ctx.prevGroups);
      }
      callbacks?.onError?.(err, variables);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: workspaceKeys.skillGroups(wsId) });
    },
  });
}

/**
 * Deletes a skill group. Awaits the server before removing from cache and
 * clearing group_id on skills in cache (never optimistically deletes).
 */
export function useDeleteSkillGroup(
  wsId: string,
  callbacks?: SkillGroupMutationCallbacks<void, string>,
) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (groupId: string) => api.deleteSkillGroup(groupId),
    onSuccess: (_data, groupId) => {
      qc.setQueryData<SkillGroupListResult>(workspaceKeys.skillGroups(wsId), (prev) =>
        prev
          ? {
              ...prev,
              groups: prev.groups.filter((g) => g.id !== groupId),
            }
          : prev,
      );
      qc.setQueryData<SkillSummary[]>(workspaceKeys.skills(wsId), (list) =>
        list?.map((skill) =>
          skill.group_id === groupId ? { ...skill, group_id: null } : skill,
        ),
      );
      callbacks?.onSuccess?.(undefined, groupId);
    },
    onError: (err, groupId) => {
      callbacks?.onError?.(err, groupId);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: workspaceKeys.skillGroups(wsId) });
      qc.invalidateQueries({ queryKey: workspaceKeys.skills(wsId) });
    },
  });
}

export function useReorderSkillGroups(
  wsId: string,
  callbacks?: SkillGroupMutationCallbacks<SkillGroup[], string[]>,
) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (groupIds: string[]) => api.reorderSkillGroups(groupIds),
    onMutate: async (groupIds) => {
      await qc.cancelQueries({ queryKey: workspaceKeys.skillGroups(wsId) });
      const prevGroups = qc.getQueryData<SkillGroupListResult>(
        workspaceKeys.skillGroups(wsId),
      );
      if (prevGroups) {
        const byId = new Map(prevGroups.groups.map((g) => [g.id, g]));
        const reordered: SkillGroup[] = [];
        for (const id of groupIds) {
          const g = byId.get(id);
          if (g) {
            reordered.push({ ...g, position: reordered.length });
            byId.delete(id);
          }
        }
        for (const remaining of byId.values()) {
          reordered.push({ ...remaining, position: reordered.length });
        }
        qc.setQueryData<SkillGroupListResult>(workspaceKeys.skillGroups(wsId), {
          ...prevGroups,
          groups: reordered,
        });
      }
      return { prevGroups };
    },
    onSuccess: (groups, variables) => {
      qc.setQueryData<SkillGroupListResult>(workspaceKeys.skillGroups(wsId), {
        groups,
        supported: true,
      });
      callbacks?.onSuccess?.(groups, variables);
    },
    onError: (err, variables, ctx) => {
      if (ctx?.prevGroups) {
        qc.setQueryData(workspaceKeys.skillGroups(wsId), ctx.prevGroups);
      }
      callbacks?.onError?.(err, variables);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: workspaceKeys.skillGroups(wsId) });
    },
  });
}

export interface AssignSkillGroupVariables {
  skillIds: string[];
  groupId: string | null;
}

export function useAssignSkillGroup(
  wsId: string,
  callbacks?: SkillGroupMutationCallbacks<
    AssignSkillGroupResponse,
    AssignSkillGroupVariables
  >,
) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ skillIds, groupId }: AssignSkillGroupVariables) =>
      api.assignSkillGroup({ skill_ids: skillIds, group_id: groupId }),
    onMutate: async ({ skillIds, groupId }) => {
      await qc.cancelQueries({ queryKey: workspaceKeys.skills(wsId) });
      const prevSkills = qc.getQueryData<SkillSummary[]>(workspaceKeys.skills(wsId));
      const idSet = new Set(skillIds);
      const prevDetails = new Map<string, Skill | undefined>();
      for (const id of skillIds) {
        const key = skillDetailOptions(wsId, id).queryKey;
        const detail = qc.getQueryData<Skill>(key);
        if (detail) {
          prevDetails.set(id, detail);
          qc.setQueryData<Skill>(key, { ...detail, group_id: groupId });
        }
      }
      if (prevSkills) {
        qc.setQueryData<SkillSummary[]>(
          workspaceKeys.skills(wsId),
          prevSkills.map((s) => (idSet.has(s.id) ? { ...s, group_id: groupId } : s)),
        );
      }
      return { prevSkills, prevDetails };
    },
    onSuccess: (res, variables) => {
      callbacks?.onSuccess?.(res, variables);
    },
    onError: (err, variables, ctx) => {
      if (ctx?.prevSkills) {
        qc.setQueryData(workspaceKeys.skills(wsId), ctx.prevSkills);
      }
      if (ctx?.prevDetails) {
        for (const [id, detail] of ctx.prevDetails) {
          qc.setQueryData(skillDetailOptions(wsId, id).queryKey, detail);
        }
      }
      callbacks?.onError?.(err, variables);
    },
    onSettled: (_data, _err, variables) => {
      qc.invalidateQueries({ queryKey: workspaceKeys.skills(wsId), exact: true });
      for (const id of variables.skillIds) {
        qc.invalidateQueries({ queryKey: skillDetailOptions(wsId, id).queryKey });
      }
    },
  });
}
