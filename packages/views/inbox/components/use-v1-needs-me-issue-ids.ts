"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useFeatureEnabled } from "@multica/core/config";
import { myPendingAppRequestsOptions } from "@multica/core/connected-apps";
import { COMPOSIO_MCP_APPS_FLAG } from "@multica/core/feature-flags";
import { useIsGuest } from "@multica/core/permissions";
import type { AppRequest, InboxItem } from "@multica/core/types";
import { collectV1ActionRequiredIssueIds } from "./v1-inbox-sections";

const EMPTY_APP_REQUESTS: readonly AppRequest[] = [];

/**
 * Resolves issue IDs that currently hold a live action-required prompt for the
 * viewer in Multica 1.0 Inbox:
 * - Any unarchived, non-snoozed `agent_question` notification (archived
 *   automatically by the server when answered or dismissed).
 * - Any live issue that still has a decidable `pending` request in the caller's
 *   Connected Apps pending list (`myPendingAppRequestsOptions`), so decided or
 *   expired app requests stop holding an active issue in `Needs me` even when
 *   the user keeps the old inbox notification unarchived.
 */
export function useV1ActionRequiredIssueIds(
  wsId: string | undefined,
  rawInboxItems:
    | readonly Pick<InboxItem, "issue_id" | "type" | "archived" | "snoozed_until">[]
    | undefined,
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
        ? collectV1ActionRequiredIssueIds(rawInboxItems, { pendingAppRequests })
        : undefined,
    [enabled, rawInboxItems, pendingAppRequests],
  );
}
