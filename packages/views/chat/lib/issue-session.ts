import { useMemo } from "react";
import { useIssueChatSessionBindings } from "@multica/core/chat/queries";
import { useWorkspaceId } from "@multica/core/hooks";

/** True for a chat session bound to an issue (created with the task). */
export function isIssueSession(session: { issue_id?: string | null } | null | undefined): boolean {
  return !!session?.issue_id;
}

/** Resolve the conversation bound to an issue from the workspace bindings. */
export function useIssueChatSessionId(issueId: string | undefined | null): string | undefined {
  const wsId = useWorkspaceId();
  const bindings = useIssueChatSessionBindings(wsId);
  return useMemo(
    () => (issueId ? bindings.find((b) => b.issue_id === issueId)?.session_id : undefined),
    [bindings, issueId],
  );
}

/** Stable map of issue UUID -> bound chat session UUID for list rows. */
export function useIssueChatSessionBindingsMap(wsId: string | undefined): ReadonlyMap<string, string> {
  const bindings = useIssueChatSessionBindings(wsId);
  return useMemo(
    () => new Map(bindings.map((b) => [b.issue_id, b.session_id])),
    [bindings],
  );
}
