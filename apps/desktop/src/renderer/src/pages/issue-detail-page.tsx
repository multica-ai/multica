import { useEffect } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { isIssueUuid } from "@multica/core/issues/canonical-id";
import { flattenIssueBuckets, issueKeys, issueListOptions, issueTasksOptions, issueTimelineOptions } from "@multica/core/issues/queries";
import { useCurrentMember } from "@multica/core/permissions";
import { useParams } from "react-router-dom";
import { IssueDetailRoute } from "@multica/views/issues/components";

export function IssueDetailPage({ onDelete }: { onDelete?: () => void }) {
  // React Router hands `name` over decoded; on the plain issue route it is
  // undefined.
  const { id, name } = useParams<{ id: string; name?: string }>();

  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const { role } = useCurrentMember(wsId);
  useEffect(() => {
    // Overlap a cold UUID detail read with the two requests needed for a
    // comment landing. Only speculate on a member's own workspace list.
    // Unknown links, guests and identifiers use the normal resolution path.
    if (!wsId || !role || role === "guest" || !id || !isIssueUuid(id)) return;
    if (qc.getQueryData(issueKeys.detail(wsId, id))) return;
    const issues = qc.getQueryData(issueListOptions(wsId).queryKey);
    if (!issues || !flattenIssueBuckets(issues).some((row) => row.id === id)) return;
    void qc.prefetchQuery(issueTimelineOptions(id));
    void qc.prefetchQuery(issueTasksOptions(id));
  }, [qc, wsId, role, id]);

  if (!id) return null;
  // Render errors bubble to the root route errorElement (DesktopRouteErrorPage),
  // which contains the crash inside the tab content pane. No page-level boundary
  // here — a whole-page wrapper duplicates the route-level error UI.
  return <IssueDetailRoute routeId={id} onDelete={onDelete} deliverable={name} />;
}
