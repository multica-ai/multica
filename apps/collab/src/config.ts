/** Each live doc lives in this process's memory, so the service runs as one
 *  replica: a second one would hold its own copy of the same doc. Scaling out
 *  needs Hocuspocus's Redis extension or routing by doc id first. */
export interface CollabConfig {
  port: number;
  /** Interface to listen on; undefined means every interface. */
  host: string | undefined;
  /** Shared with the Go API: signs editor tickets and authenticates the
   *  internal calls in both directions. */
  secret: string;
  /** Base URL of the Go API's collaboration callbacks: its
   *  COLLAB_CALLBACK_ADDR listener, not the public one. */
  apiUrl: string;
  cdnDomain: string;
  /** Quiet period before a changed document is written back. Every store
   *  rewrites the doc, its version and a revision in Postgres. Agents' reads
   *  and every API write flush the live doc first, so they never wait on it. */
  storeDebounceMs: number;
  /** Longest a continuously edited document goes unsaved. */
  storeMaxDebounceMs: number;
  /** Largest WebSocket message accepted, before authentication too. The API
   *  stores at most 65,536 characters of Markdown, but a sync carries the Yjs
   *  state, which keeps the document's history and grows well past that. */
  maxMessageBytes: number;
  /** Live connections one person or agent may hold across all documents. */
  maxConnectionsPerActor: number;
  /** Documents one workspace may hold in memory at once. */
  maxDocumentsPerWorkspace: number;
  /** Share of the V8 heap limit past which no further document is loaded;
   *  those already open keep working. */
  maxHeapRatio: number;
}

function positive(env: NodeJS.ProcessEnv, name: string, fallback: number): number {
  const raw = env[name]?.trim();
  if (!raw) return fallback;
  const value = Number(raw);
  if (!Number.isFinite(value) || value <= 0) throw new Error(`${name} must be a positive number`);
  return value;
}

export function loadConfig(env: NodeJS.ProcessEnv = process.env): CollabConfig {
  const secret = env.COLLAB_SECRET?.trim() ?? "";
  const apiUrl = env.MULTICA_API_URL?.trim().replace(/\/+$/, "") ?? "";
  if (!secret) throw new Error("COLLAB_SECRET is required");
  if (!apiUrl) throw new Error("MULTICA_API_URL is required");
  const maxHeapRatio = positive(env, "COLLAB_MAX_HEAP_RATIO", 0.8);
  if (maxHeapRatio > 1) throw new Error("COLLAB_MAX_HEAP_RATIO must be at most 1");
  return {
    port: Number(env.COLLAB_PORT || 8095),
    host: env.COLLAB_HOST?.trim() || undefined,
    secret,
    apiUrl,
    cdnDomain: env.MULTICA_CDN_DOMAIN?.trim() ?? "",
    storeDebounceMs: Number(env.COLLAB_STORE_DEBOUNCE_MS || 5000),
    storeMaxDebounceMs: Number(env.COLLAB_STORE_MAX_DEBOUNCE_MS || 30000),
    maxMessageBytes: positive(env, "COLLAB_MAX_MESSAGE_BYTES", 8 << 20),
    maxConnectionsPerActor: positive(env, "COLLAB_MAX_CONNECTIONS_PER_ACTOR", 100),
    maxDocumentsPerWorkspace: positive(env, "COLLAB_MAX_DOCUMENTS_PER_WORKSPACE", 500),
    maxHeapRatio,
  };
}
