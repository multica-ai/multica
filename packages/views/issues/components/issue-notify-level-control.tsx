"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { issueKeys } from "@multica/core/issues/queries";
import { useWorkspacePaths } from "@multica/core/paths";
import type { IssueNotifyLevel, IssueSubscriberDelivery } from "@multica/core/types";
import { toast } from "sonner";
import { useT } from "../../i18n";
import { useNavigation } from "../../navigation";
import { IssueNotifyLevelPicker } from "./issue-notify-level-picker";

export function IssueNotifyLevelControl({
  workspaceId,
  issueId,
  userId,
  delivery,
}: {
  workspaceId: string;
  issueId: string;
  userId: string;
  delivery?: IssueSubscriberDelivery;
}) {
  const { t } = useT("issues");
  const paths = useWorkspacePaths();
  const { push } = useNavigation();
  const client = useQueryClient();
  const queryKey = issueKeys.notifyLevel(workspaceId, issueId, userId);
  const level = useQuery({
    queryKey,
    queryFn: ({ signal }) => api.issueNotifyLevel(issueId, undefined, { workspace: { workspaceId }, signal }),
    enabled: !!workspaceId && !!issueId && !!userId,
  });
  const update = useMutation({
    mutationFn: (next: IssueNotifyLevel) => api.issueNotifyLevel(issueId, next, { workspace: { workspaceId } }),
    onSuccess: (saved) => {
      client.setQueryData(queryKey, saved);
    },
    onError: () => toast.error(t(($) => $.detail.subscription_update_failed)),
    onSettled: () => client.invalidateQueries({ queryKey }),
  });

  if (!level.data) return null;
  return (
    <IssueNotifyLevelPicker
      value={level.data}
      delivery={delivery}
      onChange={update.mutate}
      disabled={update.isPending}
      onSettings={() => push(`${paths.settings()}?tab=notifications&section=others_issues`)}
    />
  );
}
