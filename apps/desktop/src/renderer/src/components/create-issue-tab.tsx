import { useEffect } from "react";
import { useLocation } from "react-router-dom";
import { useQueryClient } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueRouteRef, useRequiredWorkspaceSlug, useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "@multica/views/i18n";
import { CreateIssuePanel } from "@multica/views/modals/create-issue";
import { issueTabDraft, replaceIssueTab } from "@/stores/issue-tabs";

export function CreateIssueTab() {
  const { pathname } = useLocation();
  const paths = useWorkspacePaths();
  const slug = useRequiredWorkspaceSlug();
  const wsId = useWorkspaceId();
  const { role, isLoading } = useCurrentMember(wsId);
  const client = useQueryClient();
  const { t } = useT("ui");
  const useDraft = issueTabDraft(pathname);
  const batch = useDraft((s) => s.tabBatch ?? 0);

  useEffect(() => {
    // Replacing the route also discards its draft. A failed lookup is not a guest.
    if (role === "guest") replaceIssueTab(slug, pathname, paths.issues());
  }, [role, slug, pathname, paths]);

  if (isLoading || role === "guest") return null;
  if (!role) {
    return (
      <div role="alert" className="m-auto flex flex-col items-center gap-3 p-4 text-body text-muted-foreground">
        {t(($) => $.error_boundary.title)}
        <Button
          size="sm"
          variant="outline"
          onClick={() => client.refetchQueries({ queryKey: workspaceKeys.members(wsId) })}
        >
          {t(($) => $.error_boundary.try_again)}
        </Button>
      </div>
    );
  }
  return (
    <CreateIssuePanel
      key={pathname + ":" + batch}
      tab={{
        useDraft,
        registryKey: pathname,
        onCreated: (issue) => replaceIssueTab(slug, pathname, paths.issueDetail(issueRouteRef(issue))),
      }}
    />
  );
}
