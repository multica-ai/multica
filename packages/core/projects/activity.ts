import { useEffect } from "react";
import type { Project } from "../types";

/** When the project or any of its issues last changed; older servers only know the project's own edits. */
export function projectLastActivityAt(project: Pick<Project, "last_activity_at" | "updated_at">): string {
  return project.last_activity_at || project.updated_at;
}

let activityViewers = 0;

/**
 * Whether a mounted view shows projects' recent activity. Realtime sync keeps
 * the project list's activity current only while one does; otherwise issue
 * activity just marks the list stale for its next mount.
 */
export function isProjectActivityShown(): boolean {
  return activityViewers > 0;
}

/** Declare that the calling component shows projects' recent activity while `shown`. */
export function useShowsProjectActivity(shown = true) {
  useEffect(() => {
    if (!shown) return;
    activityViewers += 1;
    return () => {
      activityViewers -= 1;
    };
  }, [shown]);
}
