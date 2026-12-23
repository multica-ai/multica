"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useFeatureEnabled } from "@multica/core/config";
import { myPendingAppRequestsOptions } from "@multica/core/connected-apps";
import { COMPOSIO_MCP_APPS_FLAG } from "@multica/core/feature-flags";
import { useIsGuest } from "@multica/core/permissions";
import type { AppRequest, InboxItem } from "@multica/core/types";
import type { IssueActivityState } from "../../issues/surface/activity";
import { collectV1ActionRequiredIssueIds, collectV1ResultIssueIds } from "./v1-inbox-sections";

const EMPTY_APP_REQUESTS: readonly AppRequest[] = [];

/**
 * Resolves issue IDs that stay in `Needs me` of the Multica 1.0 Inbox even while
 * an agent runs or waits on them, because they hold something for the viewer:
 * - Any result they have not handled yet (`collectV1ResultIssueIds`).
 * - Any unarchived, non-snoozed `agent_question` notification (archived
 *   automatically by the server when answered or dismissed).
 * - Any live issue that still has a decidable `pending` request in the caller's
 *   Connected Apps pending list (`myPendingAppRequestsOptions`), so decided or
 *   expired app requests stop holding an active issue in `Needs me` even when
 *   the user keeps the old inbox notification unarchived.
 */
export function useV1NeedsMeIssueIds(
  wsId: string | undefined,
  rawInboxItems: readonly InboxItem[] | undefined,
  activityByIssueId: ReadonlyMap<string, IssueActivityState>,
  enabled: boolean,
): Set<string> | undefined {
  const safeWsId = wsId ?? "";
  const isGuest = useIsGuest(safeWsId);
  const appsEnabled = useFeatureEnabled(COMPOSIO_MCP_APPS_FLAG, false);
  const canQueryPendingApps = enabled && !isGuest && appsEnabled && !!safeWsId;
  const { data: pendingAppsData } = useQuery({
    ...myPendingAppRequestsOptions(safeWsId),
    enabled: canQueryPendingApps,
  });
  const pendingAppRequests = canQueryPendingApps
    ? pendingAppsData
    : EMPTY_APP_REQUESTS;

  return useMemo(
    () =>
      enabled && rawInboxItems
        ? new Set([
            ...collectV1ActionRequiredIssueIds(rawInboxItems, { pendingAppRequests }),
            ...collectV1ResultIssueIds(rawInboxItems, activityByIssueId),
          ])
        : undefined,
    [enabled, rawInboxItems, activityByIssueId, pendingAppRequests],
  );
}
