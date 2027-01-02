import { useContext, useEffect, useMemo, useSyncExternalStore } from "react";
import {
  QueryClient,
  QueryClientContext,
  queryOptions,
  useQueries,
} from "@tanstack/react-query";
import { api } from "../api";
import { useCustomPricingStore } from "./custom-pricing-store";

// Server-resolved per-million-token USD pricing backed by TanStack Query.
//
// The backend pricing table (`server/internal/metrics/pricing.go` and
// `cursor_pricing.go`) is the single source of truth for model rates.
// Usage views observe the (provider, model) pairs present in their rows via
// `usePricingSnapshot(rows)`, which mounts TanStack Query observers through
// `useQueries`. Individual queryFns coalesce within a short per-QueryClient
// batch window (BATCH_WINDOW_MS) into batched `POST /api/usage/prices` calls
// (up to MAX_BATCH pairs and MAX_BODY_BYTES per request), so both initial
// renders and simultaneous retries / 30s error polls stay batched.
//
// Cache lifecycle (owned by TanStack Query):
//   - Valid responses ("priced" or "unpriced") stay fresh for
//     USAGE_PRICE_STALE_TIME_MS (1 hour). Stale refetches preserve existing
//     data so totals never flash back to "—".
//   - Failed lookups retry transient errors immediately once, then re-attempt
//     on USAGE_PRICE_RETRY_INTERVAL_MS (30s) and on reconnect while the page
//     stays open so an open view recovers automatically without a re-render.
//   - `clearClientSessionData(queryClient)` clears the QueryClient on logout,
//     session expiry, and server switch so cached rates never cross accounts.

export interface ModelPricingTier {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
}

export type ServerPriceLookup =
  | { state: "priced"; tier: ModelPricingTier }
  | { state: "unpriced" }
  | { state: "pending" }
  | { state: "failed" };

export interface PricingSubject {
  provider?: string | null;
  model?: string | null;
}

export const usagePriceKeys = {
  all: ["usage", "prices"] as const,
  pair: (provider: string, model: string) =>
    ["usage", "prices", provider, model] as const,
};

const MAX_BATCH = 200;
const MAX_FIELD_BYTES = 256;
// Matches the server's 128 KiB request body cap so batches containing escaped
// characters (e.g. backslashes or quotes) are split before serializing past it.
const MAX_BODY_BYTES = 128 * 1024;
const BATCH_WRAPPER_BYTES = '{"models":[]}'.length;
// Short macrotask coalescing window so simultaneous query retries (retryDelay)
// and 30s error-poll ticks (refetchInterval) batch into one POST instead of
// fanning out into one request per model.
const BATCH_WINDOW_MS = 10;

export const USAGE_PRICE_STALE_TIME_MS = 60 * 60 * 1000;
export const USAGE_PRICE_GC_TIME_MS = 2 * 60 * 60 * 1000;
export const USAGE_PRICE_RETRY_INTERVAL_MS = 30 * 1000;

interface BatchWaiter {
  resolve: (value: ModelPricingTier | null) => void;
  reject: (reason?: unknown) => void;
  signal?: AbortSignal;
  onAbort?: () => void;
}

interface PendingBatchEntry {
  provider: string;
  model: string;
  waiters: BatchWaiter[];
}

interface ClientBatcher {
  pending: Map<string, PendingBatchEntry>;
  timer: ReturnType<typeof setTimeout> | null;
}

// Per-QueryClient batcher. WeakMap ties its lifetime to the QueryClient so
// isolated test clients never share a queue and get collected.
const batchers = new WeakMap<QueryClient, ClientBatcher>();

// Empty QueryClient created lazily and passed to `useQueries({ queries: [] })`
// only in isolated component unit tests that render without a
// QueryClientProvider. Lazy construction keeps importing this module safe in
// test suites that mock `@tanstack/react-query` without exporting `QueryClient`.
let noopQueryClient: QueryClient | null = null;
function getNoopQueryClient(): QueryClient {
  if (!noopQueryClient) {
    noopQueryClient = new QueryClient();
  }
  return noopQueryClient;
}

// Mounted QueryClients bound for synchronous utility reads (`lookupServerPrice`).
// Uses a ref-counted stack so unmounting a child modal does not unbind the
// root QueryProvider's client. `activeRenderClient` tracks the provider
// currently rendering `usePricingSnapshot` so multi-provider trees read from
// their own QueryClient during render without depending on mount order.
const boundClients: QueryClient[] = [];
let activeRenderClient: QueryClient | null = null;

// Test hook: lets unit and component tests resolve rates synchronously without
// hitting the network. Accepts either a full ServerPriceLookup (for simulating
// pending/failed states) or a ModelPricingTier / null shorthand.
type TestResolver = (
  provider: string,
  model: string,
) => ServerPriceLookup | ModelPricingTier | null;

let testResolver: TestResolver | null = null;
let testResolverVersion = 0;
const testResolverListeners = new Set<() => void>();

function subscribeTestResolver(listener: () => void): () => void {
  testResolverListeners.add(listener);
  return () => {
    testResolverListeners.delete(listener);
  };
}

function getTestResolverVersion(): number {
  return testResolverVersion;
}

function notifyTestResolverChanged(): void {
  testResolverVersion += 1;
  for (const listener of testResolverListeners) {
    listener();
  }
}

const utf8Encoder = typeof TextEncoder !== "undefined" ? new TextEncoder() : null;

function utf8ByteLength(value: string): number {
  if (utf8Encoder) return utf8Encoder.encode(value).length;
  return new Blob([value]).size;
}

function normalizeProvider(provider?: string | null): string {
  return (provider ?? "").trim().toLowerCase();
}

export function serverPricingKey(
  provider: string | null | undefined,
  model: string,
): string {
  return `${normalizeProvider(provider)}\0${model.trim()}`;
}

function isValidPair(normProvider: string, normModel: string): boolean {
  return (
    normModel.length > 0 &&
    utf8ByteLength(normProvider) <= MAX_FIELD_BYTES &&
    utf8ByteLength(normModel) <= MAX_FIELD_BYTES
  );
}

function errorHttpStatus(error: unknown): number | null {
  if (!error || typeof error !== "object") return null;
  const status = (error as { status?: unknown }).status;
  return typeof status === "number" ? status : null;
}

function shouldRetryUsagePrice(failureCount: number, error: unknown): boolean {
  const status = errorHttpStatus(error);
  if (status !== null && status >= 400 && status < 500) {
    return false;
  }
  return failureCount < 1;
}

function shouldPollOnError(error: unknown): boolean {
  const status = errorHttpStatus(error);
  // Don't keep polling when the request itself was rejected or unauthenticated;
  // 404 (older server upgrading), 408, 429, 5xx, network failures, and omitted
  // batch entries retry on the backoff interval while the view remains mounted.
  if (status === 400 || status === 401 || status === 403) {
    return false;
  }
  return true;
}

function getBatcher(client: QueryClient): ClientBatcher {
  let batcher = batchers.get(client);
  if (!batcher) {
    batcher = { pending: new Map(), timer: null };
    batchers.set(client, batcher);
  }
  return batcher;
}

function createAbortError(signal?: AbortSignal): Error {
  if (signal?.reason instanceof Error) return signal.reason;
  const err = new Error("Pricing lookup aborted");
  err.name = "AbortError";
  return err;
}

function detachWaiterAbort(waiter: BatchWaiter): void {
  if (waiter.signal && waiter.onAbort) {
    waiter.signal.removeEventListener("abort", waiter.onAbort);
    waiter.onAbort = undefined;
  }
}

function batchFetchUsagePrice(
  client: QueryClient,
  provider: string,
  model: string,
  signal?: AbortSignal,
): Promise<ModelPricingTier | null> {
  if (signal?.aborted) {
    return Promise.reject(createAbortError(signal));
  }

  const batcher = getBatcher(client);
  const key = serverPricingKey(provider, model);

  return new Promise<ModelPricingTier | null>((resolve, reject) => {
    const waiter: BatchWaiter = { resolve, reject, signal };
    const existing = batcher.pending.get(key);
    const entry: PendingBatchEntry = existing ?? {
      provider,
      model,
      waiters: [],
    };
    entry.waiters.push(waiter);
    if (!existing) {
      batcher.pending.set(key, entry);
    }

    if (signal) {
      const onAbort = () => {
        waiter.onAbort = undefined;
        const current = batcher.pending.get(key);
        if (current) {
          const idx = current.waiters.indexOf(waiter);
          if (idx !== -1) current.waiters.splice(idx, 1);
          if (current.waiters.length === 0) {
            batcher.pending.delete(key);
          }
        }
        if (batcher.pending.size === 0 && batcher.timer !== null) {
          clearTimeout(batcher.timer);
          batcher.timer = null;
        }
        reject(createAbortError(signal));
      };
      waiter.onAbort = onAbort;
      signal.addEventListener("abort", onAbort, { once: true });
    }

    if (batcher.timer === null) {
      batcher.timer = setTimeout(() => {
        batcher.timer = null;
        void flushBatcher(batcher);
      }, BATCH_WINDOW_MS);
    }
  });
}

async function flushBatcher(batcher: ClientBatcher): Promise<void> {
  if (batcher.pending.size === 0) return;

  const rawItems = Array.from(batcher.pending.entries());
  batcher.pending.clear();

  const items: Array<[string, PendingBatchEntry]> = [];
  for (const [key, entry] of rawItems) {
    const liveWaiters: BatchWaiter[] = [];
    for (const waiter of entry.waiters) {
      detachWaiterAbort(waiter);
      if (waiter.signal?.aborted) {
        waiter.reject(createAbortError(waiter.signal));
      } else {
        liveWaiters.push(waiter);
      }
    }
    if (liveWaiters.length > 0) {
      items.push([key, { provider: entry.provider, model: entry.model, waiters: liveWaiters }]);
    }
  }
  if (items.length === 0) return;

  let chunk: Array<[string, PendingBatchEntry]> = [];
  let chunkBytes = BATCH_WRAPPER_BYTES;

  const dispatch = () => {
    if (chunk.length === 0) return;
    const toSend = chunk;
    chunk = [];
    chunkBytes = BATCH_WRAPPER_BYTES;
    void sendBatchChunk(toSend);
  };

  for (const item of items) {
    const [, entry] = item;
    const itemBytes = utf8ByteLength(
      JSON.stringify({ provider: entry.provider, model: entry.model }),
    );
    const sepBytes = chunk.length > 0 ? 1 : 0;
    if (
      chunk.length >= MAX_BATCH ||
      (chunk.length > 0 && chunkBytes + sepBytes + itemBytes > MAX_BODY_BYTES)
    ) {
      dispatch();
    }
    chunkBytes += (chunk.length > 0 ? 1 : 0) + itemBytes;
    chunk.push(item);
  }
  dispatch();
}

async function sendBatchChunk(
  chunk: Array<[string, PendingBatchEntry]>,
): Promise<void> {
  const models = chunk.map(([, entry]) => ({
    provider: entry.provider,
    model: entry.model,
  }));
  try {
    const resp = await api.getUsagePrices(models);
    const resolvedByKey = new Map<string, ModelPricingTier | null>();
    for (const item of resp.prices) {
      const key = serverPricingKey(item.provider, item.model);
      resolvedByKey.set(
        key,
        item.price
          ? {
              input: item.price.input,
              output: item.price.output,
              cacheRead: item.price.cache_read,
              cacheWrite: item.price.cache_write,
            }
          : null,
      );
    }

    for (const [key, entry] of chunk) {
      if (resolvedByKey.has(key)) {
        const tier = resolvedByKey.get(key) ?? null;
        for (const waiter of entry.waiters) {
          if (waiter.signal?.aborted) {
            waiter.reject(createAbortError(waiter.signal));
          } else {
            waiter.resolve(tier);
          }
        }
      } else {
        // If a proxy or incompatible server omitted a requested pair from its
        // response, reject that pair so TanStack Query marks it failed ("—")
        // and schedules a retry rather than caching it as unpriced.
        const err = new Error(`Server omitted price entry for ${entry.provider}/${entry.model}`);
        for (const waiter of entry.waiters) {
          waiter.reject(waiter.signal?.aborted ? createAbortError(waiter.signal) : err);
        }
      }
    }
  } catch (err) {
    for (const [, entry] of chunk) {
      for (const waiter of entry.waiters) {
        waiter.reject(waiter.signal?.aborted ? createAbortError(waiter.signal) : err);
      }
    }
  }
}

export function usagePriceQueryOptions(
  queryClient: QueryClient,
  provider: string | null | undefined,
  model: string,
  options?: { enabled?: boolean },
) {
  const normProvider = normalizeProvider(provider);
  const normModel = model.trim();
  const valid = isValidPair(normProvider, normModel);
  return queryOptions<ModelPricingTier | null>({
    queryKey: usagePriceKeys.pair(normProvider, normModel),
    queryFn: ({ signal }) =>
      batchFetchUsagePrice(queryClient, normProvider, normModel, signal),
    enabled: (options?.enabled ?? true) && valid,
    staleTime: USAGE_PRICE_STALE_TIME_MS,
    gcTime: USAGE_PRICE_GC_TIME_MS,
    retry: shouldRetryUsagePrice,
    retryDelay: (attempt) => Math.min(1000 * 2 ** attempt, 10_000),
    refetchInterval: (query) =>
      query.state.status === "error" && shouldPollOnError(query.state.error)
        ? USAGE_PRICE_RETRY_INTERVAL_MS
        : false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: true,
  });
}

/**
 * Bind `queryClient` as the active client for synchronous `lookupServerPrice`
 * reads. Owned by mounted providers/views rather than `createQueryClient` so
 * React StrictMode's discarded client never stays bound.
 */
export function bindServerPricingClient(queryClient: QueryClient): () => void {
  boundClients.push(queryClient);
  return () => {
    const idx = boundClients.lastIndexOf(queryClient);
    if (idx !== -1) boundClients.splice(idx, 1);
    if (activeRenderClient === queryClient) {
      activeRenderClient = boundClients[boundClients.length - 1] ?? null;
    }
  };
}

function activePricingClient(explicit?: QueryClient | null): QueryClient | null {
  if (explicit) return explicit;
  return activeRenderClient ?? boundClients[boundClients.length - 1] ?? null;
}

function normalizeTestResult(
  result: ServerPriceLookup | ModelPricingTier | null,
): ServerPriceLookup {
  if (result === null) return { state: "unpriced" };
  if ("state" in result) return result;
  return { state: "priced", tier: result };
}

/**
 * Read a (provider, model) pair's server rate from the active TanStack Query
 * cache. Pure cache read: views trigger and observe fetches via
 * `usePricingSnapshot(rows)`.
 *
 * Blank models resolve locally as "unpriced". Strings exceeding the server's
 * 256-byte limit resolve locally as "failed" (unavailable) without hitting the
 * network, so an overlong stored model name cannot reject a batch, cannot
 * activate unconfirmed local overrides, and does not prompt for custom pricing.
 */
export function lookupServerPrice(
  provider: string | null | undefined,
  model: string,
  queryClient?: QueryClient | null,
): ServerPriceLookup {
  const normModel = model.trim();
  if (!normModel) return { state: "unpriced" };
  const normProvider = normalizeProvider(provider);

  if (!isValidPair(normProvider, normModel)) {
    return { state: "failed" };
  }

  if (testResolver) {
    return normalizeTestResult(testResolver(normProvider, normModel));
  }

  const client = activePricingClient(queryClient);
  if (!client) return { state: "pending" };

  const state = client.getQueryState<ModelPricingTier | null>(
    usagePriceKeys.pair(normProvider, normModel),
  );
  if (!state) return { state: "pending" };

  // Preserve valid cached data while a stale-while-revalidate refresh is in
  // flight or failed, so totals never flash back to "—".
  if (state.data !== undefined) {
    return state.data
      ? { state: "priced", tier: state.data }
      : { state: "unpriced" };
  }
  if (state.status === "error") {
    return { state: "failed" };
  }
  return { state: "pending" };
}

export interface PricingSnapshotOptions {
  /**
   * Also fetch the bare `("", model)` pair for provider-qualified subjects so
   * views that group rows by model (`modelGroupingKey` / `aggregateCostByModel`)
   * can determine on a cold cache whether a model resolves without a provider
   * qualifier. Defaults to `false` so other views don't double their lookups.
   */
  includeBareModels?: boolean;
}

function collectUniquePricingPairs(
  subjects: readonly PricingSubject[] | null | undefined,
  includeBareModels = false,
): Array<{ provider: string; model: string }> {
  if (!subjects || subjects.length === 0) return [];
  const seen = new Map<string, { provider: string; model: string }>();
  const addPair = (normProvider: string, normModel: string) => {
    const key = `${normProvider}\0${normModel}`;
    if (!seen.has(key)) {
      seen.set(key, { provider: normProvider, model: normModel });
    }
  };
  for (const subject of subjects) {
    const normModel = (subject.model ?? "").trim();
    if (!normModel) continue;
    const normProvider = normalizeProvider(subject.provider);
    if (!isValidPair(normProvider, normModel)) continue;
    addPair(normProvider, normModel);
    if (includeBareModels && normProvider) {
      addPair("", normModel);
    }
  }
  return Array.from(seen.entries())
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
    .map(([, pair]) => pair);
}

/**
 * Observe server-resolved rates (via TanStack Query `useQueries`) for every
 * (provider, model) pair in `subjects`, along with local custom rate overrides.
 * Pass the returned value in `useMemo` dependency arrays for any derived cost
 * calculation so it recomputes whenever server rates arrive, retry, refresh,
 * or custom overrides change.
 */
export function usePricingSnapshot(
  subjects?: readonly PricingSubject[] | null,
  options?: PricingSnapshotOptions,
): {
  serverSignature: string;
  customPricings: ReturnType<typeof useCustomPricingStore.getState>["pricings"];
  testVersion: number;
  queryClient: QueryClient | null;
  lookup: (provider: string | null | undefined, model: string) => ServerPriceLookup;
} {
  const queryClient = useContext(QueryClientContext) ?? null;
  if (queryClient) {
    activeRenderClient = queryClient;
  }

  useEffect(() => {
    if (!queryClient) return;
    return bindServerPricingClient(queryClient);
  }, [queryClient]);

  const testVersion = useSyncExternalStore(
    subscribeTestResolver,
    getTestResolverVersion,
    getTestResolverVersion,
  );

  const includeBareModels = options?.includeBareModels === true;
  const rawPairs = collectUniquePricingPairs(subjects, includeBareModels);
  const pairsKey = rawPairs.map((p) => `${p.provider}\0${p.model}`).join("\x01");
  // eslint-disable-next-line react-hooks/exhaustive-deps -- `pairsKey` structurally captures `rawPairs`
  const pairs = useMemo(() => rawPairs, [pairsKey]);

  const hasTestResolver = testResolver !== null;
  const queries = useMemo(
    () =>
      queryClient && !hasTestResolver
        ? pairs.map(({ provider, model }) =>
            usagePriceQueryOptions(queryClient, provider, model),
          )
        : [],
    [queryClient, pairs, hasTestResolver],
  );

  const results = useQueries(
    { queries },
    queryClient ?? getNoopQueryClient(),
  );

  const serverSignature = results
    .map((r) => `${r.status}:${r.dataUpdatedAt}:${r.errorUpdatedAt}`)
    .join("|");
  const customPricings = useCustomPricingStore((s) => s.pricings);

  return useMemo(
    () => ({
      serverSignature,
      customPricings,
      testVersion,
      queryClient,
      lookup: (provider: string | null | undefined, model: string) =>
        lookupServerPrice(provider, model, queryClient),
    }),
    [serverSignature, customPricings, testVersion, queryClient],
  );
}

export function setServerPriceResolverForTest(fn: TestResolver | null): void {
  testResolver = fn;
  notifyTestResolverChanged();
}

export function seedServerPricesForTest(
  queryClient: QueryClient,
  entries: Array<{ provider?: string; model: string; tier: ModelPricingTier | null }>,
): void {
  for (const entry of entries) {
    queryClient.setQueryData(
      usagePriceKeys.pair(normalizeProvider(entry.provider), entry.model.trim()),
      entry.tier,
    );
  }
}

export function resetServerPricingForTest(): void {
  testResolver = null;
  boundClients.length = 0;
  activeRenderClient = null;
  notifyTestResolverChanged();
}
