/**
 * The mounted issue timelines, by issue, so a shortcut can scroll the one for
 * the issue in front of the user. The newest mount answers: a peek's timeline
 * over the page's, for the same issue.
 */
export interface TimelineJump {
  top: () => void;
  latest: () => void;
}

const timelines = new Map<string, TimelineJump[]>();

export function registerTimelineJump(issueId: string, jump: TimelineJump): () => void {
  const list = timelines.get(issueId) ?? [];
  timelines.set(issueId, [...list, jump]);
  return () => {
    const remaining = (timelines.get(issueId) ?? []).filter((entry) => entry !== jump);
    if (remaining.length > 0) timelines.set(issueId, remaining);
    else timelines.delete(issueId);
  };
}

/** `issueId`'s timeline jumps, or null while its timeline is not mounted. */
export function timelineJumpFor(issueId: string): TimelineJump | null {
  return timelines.get(issueId)?.at(-1) ?? null;
}
