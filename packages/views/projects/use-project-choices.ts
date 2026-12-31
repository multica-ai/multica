"use client";

import { useMemo, useState } from "react";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  projectChoiceOrder,
  recentProjectIds,
  recordProjectUse,
  selectableProjects,
  useShowsProjectActivity,
} from "@multica/core/projects";
import type { Project } from "@multica/core/types";

/** Mount inside the menu so closed row pickers neither sort nor request activity refreshes. */
export function useProjectChoices(projects: Project[], current: string | null | undefined) {
  const userId = useAuthStore((s) => s.user?.id);
  const wsId = useWorkspaceId();
  useShowsProjectActivity(wsId);

  // Freeze only the order for this opening. Live activity must not move a
  // target under the pointer, but renamed or revoked projects must update.
  const scope = `${userId}:${wsId}`;
  const snapshot = () => ({
    scope,
    loaded: projects.length > 0,
    compare: projectChoiceOrder(projects, recentProjectIds(userId, wsId)),
  });
  const [order, setOrder] = useState(snapshot);
  if (order.scope !== scope || (!order.loaded && projects.length > 0)) setOrder(snapshot());

  const choices = useMemo(
    () => selectableProjects(projects, current).sort(order.compare),
    [projects, current, order],
  );
  const recordProject = (id: string | null) => recordProjectUse(userId, wsId, id);
  return { choices, recordProject };
}
