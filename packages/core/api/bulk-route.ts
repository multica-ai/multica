import { configStore } from "../config";
import { getCurrentSlug } from "../platform/workspace-storage";

/**
 * The second address some deployments serve this API on (`bulk_api_url` in
 * /api/config, MUL-12261). The reads listed here and the realtime socket use
 * it in workspaces whose `bulk_api_route` flag is on. Everything else, and
 * every request while the address is unset, uses the normal one.
 */

// Whole paths, never prefixes: `/api/inbox/unread-summary` and the other small
// reads next to these stay on the normal address.
const BULK_READS = [
  /^\/api\/inbox$/,
  /^\/api\/agents$/,
  /^\/api\/agents\/[^/]+\/tasks$/,
  /^\/api\/issues\/[^/]+\/timeline$/,
  /^\/api\/tasks\/[^/]+\/messages$/,
  /^\/api\/agent-task-snapshot$/,
  /^\/api\/chat\/sessions\/[^/]+\/messages\/page$/,
];

/** How long the bulk address may take to answer before the normal one is used. */
export const BULK_ROUTE_TIMEOUT_MS = 10_000;
/** How long the bulk address stays unused after it failed. */
export const BULK_ROUTE_SUSPEND_MS = 30 * 60_000;

type WorkspaceFlagLookup = (slug: string) => boolean;

const off: WorkspaceFlagLookup = () => false;
let enabledForWorkspace: WorkspaceFlagLookup = off;
let suspendedUntil = 0;

/** Bind the workspace flag lookup; same contract as `setWorkspaceSlugLookup`. */
export function setBulkRouteLookup(next: WorkspaceFlagLookup): () => void {
  enabledForWorkspace = next;
  return () => {
    if (enabledForWorkspace === next) enabledForWorkspace = off;
  };
}

function bulkBaseUrl(): string | null {
  const { bulkApiUrl } = configStore.getState();
  if (!bulkApiUrl || Date.now() < suspendedUntil) return null;
  const slug = getCurrentSlug();
  return slug && enabledForWorkspace(slug) ? bulkApiUrl : null;
}

/** The base URL for this request on the bulk address, or null for the normal one. */
export function bulkReadBaseUrl(method: string, path: string): string | null {
  if (method !== "GET") return null;
  const pathname = path.split("?", 1)[0]!;
  return BULK_READS.some((read) => read.test(pathname)) ? bulkBaseUrl() : null;
}

/** The realtime URL on the bulk address, or null for the normal one. */
export function bulkWsUrl(): string | null {
  const base = bulkBaseUrl();
  return base && `${base.replace(/^http/, "ws")}/ws`;
}

/**
 * Stop using the bulk address for a while. Call it only once the normal
 * address has worked where the bulk one failed; when both fail, the network is
 * down and says nothing about either.
 */
export function suspendBulkRoute() {
  suspendedUntil = Date.now() + BULK_ROUTE_SUSPEND_MS;
}

/**
 * Send a read to the bulk address, and again to the normal one if no response
 * arrives. Any HTTP status is a response and is returned as is.
 */
export async function fetchBulkRead(
  bulk: (signal: AbortSignal) => Promise<Response>,
  normal: () => Promise<Response>,
  signal?: AbortSignal | null,
): Promise<Response> {
  // Covers the wait for headers only, so a large body may take longer.
  const timeout = new AbortController();
  const timer = setTimeout(() => timeout.abort(), BULK_ROUTE_TIMEOUT_MS);
  try {
    return await bulk(signal ? AbortSignal.any([signal, timeout.signal]) : timeout.signal);
  } catch (err) {
    if (signal?.aborted) throw err;
  } finally {
    clearTimeout(timer);
  }
  const res = await normal();
  suspendBulkRoute();
  return res;
}
