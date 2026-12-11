"use client";

import { useCallback } from "react";
import { toast } from "sonner";
import { Link } from "@multica/ui/icons";
import { copyText } from "@multica/ui/lib/clipboard";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueRouteRef } from "@multica/core/issues/canonical-id";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import type { AgentTask } from "@multica/core/types/agent";
import { useOptionalNavigation, type NavigationAdapter } from "../../navigation";
import { useT } from "../../i18n";
import { transcriptHash } from "./transcript-link";

/**
 * Copies a shareable link that reopens this run's transcript on its issue
 * page. Renders nothing for runs without an issue (chat, autopilot) and
 * outside a workspace route, where there is no issue page to land on.
 */
export function CopyTranscriptLinkButton({ task }: { task: AgentTask }) {
  const slug = useWorkspaceSlug();
  const navigation = useOptionalNavigation();
  if (!task.issue_id || !slug || !navigation) return null;
  return <CopyTranscriptLinkButtonInner task={task} slug={slug} navigation={navigation} />;
}

function CopyTranscriptLinkButtonInner({
  task,
  slug,
  navigation,
}: {
  task: AgentTask;
  slug: string;
  navigation: NavigationAdapter;
}) {
  const { t } = useT("agents");
  const wsId = useWorkspaceId();
  // Link the issue that owns the run, not the page it was opened from: a
  // subtree history lists runs of sub-issues on the parent's page.
  const issueRef = useIssueRouteRef(wsId, task.issue_id);
  const url = navigation.getShareableUrl(
    `${paths.workspace(slug).issueDetail(issueRef)}${transcriptHash(task.id)}`,
  );

  const handleCopy = useCallback(() => {
    void copyText(url).then((ok) => {
      if (ok) toast.success(t(($) => $.transcript.link_copied));
      else toast.error(t(($) => $.transcript.link_copy_failed));
    });
  }, [url, t]);

  return (
    <IconButton
      variant="ghost"
      size="icon-sm"
      onClick={handleCopy}
      label={t(($) => $.transcript.copy_link)}
      tooltipSide="bottom"
      className="text-muted-foreground"
    >
      <Link className="h-3.5 w-3.5" />
    </IconButton>
  );
}
