import { useEffect } from "react";
import { useLocation } from "react-router-dom";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueRouteRef, useRequiredWorkspaceSlug, useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { CreateIssuePanel } from "@multica/views/modals/create-issue";
import { issueTabDraft, replaceIssueTab } from "@/stores/issue-tabs";

export function CreateIssueTab() {
  const { pathname } = useLocation();
  const paths = useWorkspacePaths();
  const slug = useRequiredWorkspaceSlug();
  const { role, isLoading } = useCurrentMember(useWorkspaceId());
  const canCreate = !!role && role !== "guest";
  const useDraft = issueTabDraft(pathname);
  const batch = useDraft((s) => s.tabBatch ?? 0);

  useEffect(() => {
    if (!isLoading && !canCreate) replaceIssueTab(slug, pathname, paths.issues());
  }, [isLoading, canCreate, slug, pathname, paths]);

  if (!canCreate) return null;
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
