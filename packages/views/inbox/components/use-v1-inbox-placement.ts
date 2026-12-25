"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useFeatureEnabled } from "@multica/core/config";
import { myPendingAppRequestsOptions } from "@multica/core/connected-apps";
import { COMPOSIO_MCP_APPS_FLAG } from "@multica/core/feature-flags";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useIsGuest } from "@multica/core/permissions";
import type { AppRequest, InboxItem } from "@multica/core/types";
import type { IssueActivityState } from "../../issues/surface/activity";
import { useV1WaitingIssues, type V1WaitingIssuesState } from "./use-v1-waiting-issues";
import { buildV1InboxPlacement, type V1InboxPlacement } from "./v1-inbox-sections";

const EMPTY_APP_REQUESTS: readonly AppRequest[] = [];
const EMPTY_ITEMS: readonly InboxItem[] = [];

/**
 * Where every issue belongs in the Multica 1.0 Inbox. The page, the sidebar's
 * counts and an open issue's Inbox bar all place rows with this, so they agree.
 */
export function useV1InboxPlacement(
  wsId: string | undefined,
  rawInboxItems: readonly InboxItem[] | undefined,
  activityByIssueId: ReadonlyMap<string, IssueActivityState>,
  enabled: boolean,
): {
  placement: V1InboxPlacement;
  waiting: V1WaitingIssuesState;
  /** Until these load, live notifications stand in for the pending app requests. */
  appRequestsLoading: boolean;
} {
  const safeWsId = wsId ?? "";
  const { categoryOf } = useIssueStatuses(enabled ? safeWsId : "");
  const isGuest = useIsGuest(safeWsId);
  const appsEnabled = useFeatureEnabled(COMPOSIO_MCP_APPS_FLAG, false);
  const canQueryPendingApps = enabled && !isGuest && appsEnabled && !!safeWsId;
  const { data: pendingAppsData, isLoading: appRequestsLoading } = useQuery({
    ...myPendingAppRequestsOptions(safeWsId),
    enabled: canQueryPendingApps,
  });
  const pendingAppRequests = canQueryPendingApps ? pendingAppsData : EMPTY_APP_REQUESTS;
  const waiting = useV1WaitingIssues(wsId, enabled);
  const { waitingIssueIds } = waiting;
  const openRow = useInboxSelectionStore((s) => s.openRowSectionByWorkspace[safeWsId] ?? null);

  const placement = useMemo(
    () =>
      buildV1InboxPlacement({
        items: (enabled && rawInboxItems) || EMPTY_ITEMS,
        categoryOf,
        activityByIssueId,
        waitingIssueIds,
        pendingAppRequests,
        openRow,
      }),
    [enabled, rawInboxItems, categoryOf, activityByIssueId, waitingIssueIds, pendingAppRequests, openRow],
  );
  return { placement, waiting, appRequestsLoading };
}
