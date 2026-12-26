import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { SkillSummary, SkillVisibility } from "../types";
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
