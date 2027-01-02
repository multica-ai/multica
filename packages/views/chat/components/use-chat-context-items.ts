"use client";

import { issueStatusCategory } from "@multica/core/issues";
import { useEffect, useMemo } from "react";
import { useQueries, useQuery, useQueryClient, type Query } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api/errors";
import { selectRecentContexts, useRecentContextStore, type RecentContextEntry } from "@multica/core/chat";
import { docDetailOptions } from "@multica/core/docs";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { useWorkspaceSlug } from "@multica/core/paths";
import { projectDetailOptions } from "@multica/core/projects/queries";
import type { Issue, Project } from "@multica/core/types";
import type { MentionItem } from "../../editor/extensions/mention-suggestion";
import { useNavigation } from "../../navigation";

const MAX_RECENT_MENTION_ITEMS = 8;

function mentionKey(item: Pick<MentionItem, "type" | "id">): string {
  return `${item.type}:${item.id}`;
}

function issueToMentionItem(
  issue: Pick<Issue, "id" | "identifier" | "title" | "status"> & Partial<Pick<Issue, "status_category">>,
  group: "current" | "recent",
): MentionItem {
  return {
    id: issue.id,
    label: issue.identifier,
    type: "issue",
    description: issue.title,
    status: issue.status,
    // Carried, not dropped: the list picks its glyph and its dimming from the
    // category, so losing it here made a custom done status in Current/Recent
    // render as an active Todo. (MUL-6243)
    statusCategory: issueStatusCategory(issue) ?? undefined,
    group,
  };
}

function projectToMentionItem(project: Pick<Project, "id" | "title" | "description" | "icon" | "status">, group: "current" | "recent"): MentionItem {
  return {
    id: project.id,
    label: project.title,
    type: "project",
    description: project.description ?? undefined,
    icon: project.icon,
    projectStatus: project.status,
    group,
  };
}

function recentEntryToMentionItem(entry: RecentContextEntry): MentionItem {
  return {
    id: entry.id,
    label: entry.label ?? entry.id,
    type: entry.type,
    description: entry.subtitle,
    status: entry.status,
    projectStatus: entry.projectStatus,
    icon: entry.icon,
    group: "recent",
  };
}

function hydrateRecentEntry(entry: RecentContextEntry, data: Issue | Project | undefined): MentionItem {
  if (!data) return recentEntryToMentionItem(entry);
  return entry.type === "issue"
    ? issueToMentionItem(data as Issue, "recent")
    : projectToMentionItem(data as Project, "recent");
}

export function parseCurrentContextRoute(pathname: string, searchParams: URLSearchParams): { type: "issue" | "project" | "doc"; id: string } | null {
  const issueMatch = pathname.match(/^\/[^/]+\/issues\/([^/]+)$/);
  if (issueMatch?.[1]) return { type: "issue", id: decodeURIComponent(issueMatch[1]) };

  const projectMatch = pathname.match(/^\/[^/]+\/projects\/([^/]+)$/);
  if (projectMatch?.[1]) return { type: "project", id: decodeURIComponent(projectMatch[1]) };

  const docMatch = pathname.match(/^\/[^/]+\/docs\/([^/]+)$/);
  if (docMatch?.[1]) {
    try {
      const id = decodeURIComponent(docMatch[1]);
      if (id !== "folders" && !id.includes("/")) return { type: "doc", id };
    } catch {
      return null;
    }
  }

  const inboxMatch = pathname.match(/^\/[^/]+\/inbox$/);
  const inboxIssueId = searchParams.get("issue");
  if (inboxMatch && inboxIssueId) return { type: "issue", id: inboxIssueId };

  return null;
}

function isMissingContext(error: unknown): boolean {
  return error instanceof ApiError && error.status === 404;
}

function isInaccessible(error: unknown): boolean {
  return isMissingContext(error) || (error instanceof ApiError && error.status === 403);
}

/**
 * When the document read that the server later refused was cached. Kept per
 * query, not per component: the floating chat unmounts on the Chat page.
 */
const refusedReads = new WeakMap<Query, number>();

export function useChatContextItems(wsId: string, loadRecent: boolean): MentionItem[] {
  const { pathname, searchParams } = useNavigation();
  // Desktop publishes the incoming notification URL before the outgoing
  // workspace unmounts. Never fetch its row using the old workspace header.
  const slug = useWorkspaceSlug();
  const currentRoute = slug && !pathname.startsWith(`/${slug}/`)
    ? null
    : parseCurrentContextRoute(pathname, searchParams);
  const recentEntries = useRecentContextStore(selectRecentContexts(wsId));
  const visibleRecentEntries = useMemo(
    () => recentEntries.slice(0, MAX_RECENT_MENTION_ITEMS),
    [recentEntries],
  );

  const { data: currentIssue } = useQuery({
    ...issueDetailOptions(wsId, currentRoute?.type === "issue" ? currentRoute.id : ""),
    enabled: currentRoute?.type === "issue",
  });

  const { data: currentProject } = useQuery({
    ...projectDetailOptions(wsId, currentRoute?.type === "project" ? currentRoute.id : ""),
    enabled: currentRoute?.type === "project",
  });

  // DocPage fetches the full document. Observe its cache without starting another read.
  const docOptions = docDetailOptions(wsId, currentRoute?.type === "doc" ? currentRoute.id : "");
  const doc = useQuery({ ...docOptions, enabled: false });
  // A refresh that fails in passing keeps the cached document, as DocPage does:
  // dropping it here would silently detach it from the message being written.
  // A refused one rules out the read it was cached from until a later read
  // succeeds, since the next passing failure would replace the refusal.
  const docQuery = useQueryClient().getQueryCache().find({ queryKey: docOptions.queryKey, exact: true });
  const refused = isInaccessible(doc.error);
  useEffect(() => {
    if (docQuery && refused) refusedReads.set(docQuery, doc.dataUpdatedAt);
  }, [docQuery, refused, doc.dataUpdatedAt]);
  const readRefused = refused || (!!docQuery && refusedReads.get(docQuery) === doc.dataUpdatedAt);
  const currentDoc = currentRoute?.type === "doc" && !readRefused ? doc.data : undefined;

  const recentQueries = useQueries({
    queries: visibleRecentEntries.map((entry) => ({
      ...(entry.type === "issue"
        ? issueDetailOptions(wsId, entry.id)
        : projectDetailOptions(wsId, entry.id)),
      // Hidden composers stay mounted. Observe in-flight results for cleanup
      // without starting new reads or detaching the current page from a draft.
      enabled: loadRecent,
      staleTime: 30_000,
    })),
  });

  // A saved visit can outlive the issue or project, e.g. after deletion
  // on another device. Only discard it once the shared retry policy has
  // settled on a 404 for the read bound to this workspace.
  useEffect(() => {
    visibleRecentEntries.forEach((entry, index) => {
      const query = recentQueries[index];
      if (query?.fetchStatus === "idle" && isMissingContext(query.error)) {
        useRecentContextStore.getState().forgetContext(wsId, entry);
      }
    });
  }, [recentQueries, visibleRecentEntries, wsId]);

  return useMemo(() => {
    const currentItems: MentionItem[] = [];
    if (currentIssue) currentItems.push(issueToMentionItem(currentIssue, "current"));
    if (currentProject) currentItems.push(projectToMentionItem(currentProject, "current"));
    // Current items also appear in @ suggestions, so private docs carry the same flag there.
    if (currentDoc?.title.trim()) {
      currentItems.push({
        id: currentDoc.id,
        label: currentDoc.title,
        type: "doc",
        group: "current",
        ...(currentDoc.visibility === "private" ? { privateDoc: true } : {}),
      });
    }

    const hidden = new Set(currentItems.map(mentionKey));
    const recentItems = visibleRecentEntries
      .map((entry, index) => hydrateRecentEntry(entry, recentQueries[index]?.data as Issue | Project | undefined))
      .filter((item) => !hidden.has(mentionKey(item)))
      .slice(0, MAX_RECENT_MENTION_ITEMS);

    return [...currentItems, ...recentItems];
  }, [currentIssue, currentProject, currentDoc, recentQueries, visibleRecentEntries]);
}

