import { useQuery } from "@tanstack/react-query";
import { issueDetailOptions, issueSummaryOptions } from "@multica/core/issues/queries";
import type { Issue, IssueSummary } from "@multica/core/types";

export interface PinnedIssueSummaryQueryResult {
  data: Issue | IssueSummary | null | undefined;
  isPending: boolean;
  isError: boolean;
  error: Error | null;
}

/**
 * Fetches a pinned issue's lightweight summary via the workspace micro-batcher
 * (`POST /api/issues/summaries`) so sidebar pins avoid N+1 detail requests.
 *
 * Only when the batch endpoint explicitly returns `null` (issue missing or
 * hidden) does it probe `issueDetailOptions` on demand to confirm a genuine
 * `404` before `PinRow`'s auto-unpin effect fires. Transient 5xx or network
 * failures on the summary batch never trigger the probe or auto-unpin.
 */
export function usePinnedIssueSummaryQuery(
  wsId: string,
  issueId: string,
  enabled: boolean,
): PinnedIssueSummaryQueryResult {
  const queryEnabled = enabled && !!wsId && !!issueId;
  const summaryQuery = useQuery({
    ...issueSummaryOptions(wsId, issueId),
    enabled: queryEnabled,
  });
  const needsMissingConfirm =
    queryEnabled && summaryQuery.isSuccess && summaryQuery.data === null;
  const detailProbe = useQuery({
    ...issueDetailOptions(wsId, issueId),
    enabled: needsMissingConfirm,
  });

  if (needsMissingConfirm) {
    return {
      data: detailProbe.data ?? null,
      isPending: detailProbe.isPending,
      isError: detailProbe.isError,
      error: detailProbe.error,
    };
  }

  return {
    data: summaryQuery.data,
    isPending: summaryQuery.isPending,
    isError: summaryQuery.isError,
    error: summaryQuery.error,
  };
}
