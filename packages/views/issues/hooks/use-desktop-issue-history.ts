import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { ApiError } from "@multica/core/api/errors";
import { issueKeys } from "@multica/core/issues/queries";
import { useWS } from "@multica/core/realtime";
import {
  forgetRecentIssue, readRecentIssue, rememberRecentIssue, type HistoryScope,
} from "@multica/core/search-index";
import type {
  Issue, IssueDeletedPayload, MemberRemovedPayload, MemberUpdatedPayload,
  ProjectAccessRevokedPayload, TimelineEntry,
} from "@multica/core/types";

export function refusedHistory(error: unknown) {
  return error instanceof ApiError && [401, 403, 404, 410].includes(error.status);
}

export function useDesktopIssueHistory(workspaceId: string, issueId: string, userId?: string) {
  const qc = useQueryClient();
  const { subscribe } = useWS();
  const base = userId ? api.getBaseUrl() : "";
  const service = useMemo(() => {
    if (!base || !URL.canParse(base)) return "";
    const url = new URL(base);
    return /^https?:$/.test(url.protocol) && !url.search && !url.hash && !url.username && !url.password
      ? base : "";
  }, [base]);
  const scope = useMemo(() => service && userId && workspaceId && issueId
    ? { service, userId, workspaceId, issueId } : null, [service, userId, workspaceId, issueId]);
  const [revoked, setRevoked] = useState<HistoryScope | null>(null);
  const active = scope && revoked !== scope ? scope : null;
  const history = useQuery({
    queryKey: ["desktop-issue-history", active],
    enabled: !!active,
    gcTime: 0,
    retry: false,
    refetchOnMount: "always",
    refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => {
      const current = () => !signal.aborted && !qc.getQueryData(issueKeys.timeline(issueId));
      if (!active || !current()) return null;
      const saved = await readRecentIssue(active);
      if (!saved || !current()) return null;
      // A persisted search hit or inbox row is not proof of access. Check
      // the issue itself, including private project visibility, on this open.
      const access = await api.getIssueHistoryAccess(issueId, workspaceId, signal);
      if (!access || !current() || access.id !== issueId || access.workspace_id !== workspaceId ||
          access.project_id !== saved.issue.project_id) return null;
      const sameVersion = access.revision !== undefined && access.revision === saved.issue.revision &&
        access.description_revision !== undefined && access.description_revision === saved.issue.description_revision;
      return { issue: sameVersion ? saved.issue : undefined, projectId: access.project_id, timeline: saved.timeline };
    },
  });

  useEffect(() => {
    if (!active) return;
    const revoke = () => {
      setRevoked(active);
      void forgetRecentIssue(active).catch(() => {});
    };
    if (refusedHistory(history.error)) {
      revoke();
      return;
    }
    const off = [
      subscribe("issue:deleted", (event) => {
        if ((event as IssueDeletedPayload).issue_id === issueId) revoke();
      }),
      subscribe("project:access_revoked", (event) => {
        const project = (event as ProjectAccessRevokedPayload).project_id;
        const detail = qc.getQueryData<Issue>(issueKeys.detail(workspaceId, issueId));
        if (!detail || detail.project_id === project || history.data?.projectId === project) revoke();
      }),
      subscribe("member:removed", (event) => {
        const member = event as MemberRemovedPayload;
        if (member.workspace_id === workspaceId && member.user_id === userId) revoke();
      }),
      subscribe("member:updated", (event) => {
        const { member } = event as MemberUpdatedPayload;
        if (member?.user_id === userId) revoke();
      }),
    ];
    return () => off.forEach((unsubscribe) => unsubscribe());
  }, [active, subscribe, history.data, history.error, issueId, workspaceId, userId, qc]);

  // A second observer can share the key during a quick close/reopen.
  // Never reuse the previous observer's permission check.
  const preview = active && history.isFetchedAfterMount && history.isSuccess ? history.data : null;
  return { scope: active, preview };
}

export function useRememberIssue(
  scope: HistoryScope | null, issue: Issue | undefined, timeline: TimelineEntry[] | undefined,
  refused: boolean, updatedAt: number,
) {
  useEffect(() => {
    if (!scope) return;
    if (refused) {
      void forgetRecentIssue(scope).catch(() => {});
      return;
    }
    if (!issue || !timeline) return;
    const controller = new AbortController();
    void rememberRecentIssue(scope, issue, timeline, updatedAt, controller.signal).catch(() => {});
    return () => controller.abort();
  }, [scope, issue, timeline, refused, updatedAt]);
}
