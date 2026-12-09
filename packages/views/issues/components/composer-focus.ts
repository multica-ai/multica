/**
 * The mounted comment composers, by issue, so a shortcut can reach the one
 * for the issue in front of the user. The newest mount answers: a peek's
 * composer over the page's, for the same issue.
 */
const composers = new Map<string, (() => void)[]>();
const replyComposers = new Map<string, (() => void)[]>();

export function registerComposerFocus(issueId: string, focus: () => void): () => void {
  const list = composers.get(issueId) ?? [];
  composers.set(issueId, [...list, focus]);
  return () => {
    const remaining = (composers.get(issueId) ?? []).filter((entry) => entry !== focus);
    if (remaining.length > 0) composers.set(issueId, remaining);
    else composers.delete(issueId);
  };
}

/** Focuses `issueId`'s comment composer, or null when none is mounted. */
export function composerFocusFor(issueId: string): (() => void) | null {
  return composers.get(issueId)?.at(-1) ?? null;
}

/**
 * Focuses `issueId`'s comment composer and brings it into view, for an action
 * whose whole point is to put the caret there (a run that stopped itself and
 * can only be continued by replying). The newest composer in the document is
 * the one the registry resolves to: a peek's over the page's.
 */
export function revealComposerFor(issueId: string): boolean {
  const focus = composerFocusFor(issueId);
  if (!focus) return false;
  focus();
  const mounted = document.querySelectorAll<HTMLElement>('[data-mc="comment-composer"]');
  mounted[mounted.length - 1]?.scrollIntoView({ block: "center", behavior: "smooth" });
  return true;
}

/**
 * Registers a mounted thread `ReplyInput` keyed by its draft key
 * (`reply:${issueId}:${rootId}`) so failed-reply recovery can focus it.
 */
export function registerReplyComposerFocus(draftKey: string, focus: () => void): () => void {
  const list = replyComposers.get(draftKey) ?? [];
  replyComposers.set(draftKey, [...list, focus]);
  return () => {
    const remaining = (replyComposers.get(draftKey) ?? []).filter((entry) => entry !== focus);
    if (remaining.length > 0) replyComposers.set(draftKey, remaining);
    else replyComposers.delete(draftKey);
  };
}

/** Focuses the mounted thread `ReplyInput` for `draftKey`, or null if none is mounted. */
export function replyComposerFocusFor(draftKey: string): (() => void) | null {
  return replyComposers.get(draftKey)?.at(-1) ?? null;
}
