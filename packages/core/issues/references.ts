import { queryOptions, type QueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { Issue } from "../types";
import { issueKeys } from "./queries";

const BATCH_SIZE = 100;

type Reference = Pick<Issue, "id" | "identifier" | "title">;
type Request = {
  id: string;
  resolve: (issue: Reference | null) => void;
  reject: (error: unknown) => void;
};

// Query owns the data and deduplicates observers of the same ID. Coalesce
// different IDs mounted together (e.g. a table page) into one bounded read.
const pending = new WeakMap<QueryClient, Map<string, Request[]>>();

async function flush(wsId: string, requests: Request[]) {
  try {
    const issues = await api.listIssueReferences(wsId, requests.map(({ id }) => id));
    const byId = new Map(issues.map((issue) => [issue.id, issue]));
    for (const request of requests) request.resolve(byId.get(request.id) ?? null);
  } catch (error) {
    for (const request of requests) request.reject(error);
  }
}

export function issueReferenceOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: issueKeys.reference(wsId, id),
    enabled: !!wsId && !!id,
    staleTime: 30_000,
    queryFn: ({ client }) => new Promise<Reference | null>((resolve, reject) => {
      const workspace = pending.get(client) ?? new Map<string, Request[]>();
      pending.set(client, workspace);
      let batch = workspace.get(wsId);
      if (!batch) {
        batch = [];
        workspace.set(wsId, batch);
        queueMicrotask(() => {
          const requests = workspace.get(wsId)!;
          workspace.delete(wsId);
          for (let i = 0; i < requests.length; i += BATCH_SIZE) {
            void flush(wsId, requests.slice(i, i + BATCH_SIZE));
          }
        });
      }
      batch.push({ id, resolve, reject });
    }),
  });
}

// Exports may span more rows than the visible table. Resolve unique targets
// in bounded pages and recheck visibility before writing titles to a file.
export async function issueReferenceLabels(wsId: string, ids: Set<string>) {
  const labels = new Map<string, string>();
  const unique = [...ids];
  for (let i = 0; i < unique.length; i += BATCH_SIZE) {
    const issues = await api.listIssueReferences(wsId, unique.slice(i, i + BATCH_SIZE));
    for (const issue of issues) labels.set(issue.id, `${issue.identifier} ${issue.title}`);
  }
  return labels;
}
