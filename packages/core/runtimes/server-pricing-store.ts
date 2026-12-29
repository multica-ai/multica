import { useMemo } from "react";
import { create } from "zustand";
import { api } from "../api";
import { useCustomPricingStore } from "./custom-pricing-store";

// Server-resolved per-million-token USD pricing cache.
//
// The backend pricing table (`server/internal/metrics/pricing.go` and
// `cursor_pricing.go`) is the single source of truth for model rates.
// Web and desktop usage views query `POST /api/usage/prices` lazily on demand
// and batch every pair requested within the same render pass into one request
// (up to MAX_BATCH pairs per call).
//
// Cache lifecycle:
//   - Valid responses ("priced" or "unpriced") stay fresh for CACHE_TTL_MS
//     (1 hour). Reads past TTL return the cached rate while scheduling a
//     background refresh so totals do not flash back to "—".
//   - Failed lookups stay in "failed" state for RETRY_BACKOFF_MS (30s) before
//     a subsequent read retries, preventing tight retry loops against an older
//     server that does not implement POST /api/usage/prices.
//   - `clearServerPricing()` drops all cached entries and bumps a generation
//     counter so in-flight responses from a previous session never populate
//     the next session's cache.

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

interface CacheEntry {
  state: "priced" | "unpriced" | "pending" | "failed";
  tier?: ModelPricingTier;
  updatedAt: number;
}

const MAX_BATCH = 200;
const MAX_FIELD_BYTES = 256;
// Matches the server's 128 KiB request body cap so batches containing escaped
// characters (e.g. backslashes or quotes) are split before serializing past it.
const MAX_BODY_BYTES = 128 * 1024;
const BATCH_WRAPPER_BYTES = '{"models":[]}'.length;
const CACHE_TTL_MS = 60 * 60 * 1000;
const RETRY_BACKOFF_MS = 30 * 1000;

interface ServerPricingStoreState {
  // Incremented whenever cached entries transition so subscribed views
  // recompute their memoized cost figures.
  version: number;
}

export const useServerPricingStore = create<ServerPricingStoreState>(() => ({
  version: 0,
}));

const cache = new Map<string, CacheEntry>();
const pendingQueue = new Map<string, { provider: string; model: string }>();
const inFlightKeys = new Set<string>();
let flushScheduled = false;
let generation = 0;

// Test hook: lets unit and component tests resolve rates synchronously without
// hitting the network. Accepts either a full ServerPriceLookup (for simulating
// pending/failed states) or a ModelPricingTier / null shorthand.
type TestResolver = (
  provider: string,
  model: string,
) => ServerPriceLookup | ModelPricingTier | null;

let testResolver: TestResolver | null = null;

const utf8Encoder = typeof TextEncoder !== "undefined" ? new TextEncoder() : null;

function utf8ByteLength(value: string): number {
  if (utf8Encoder) return utf8Encoder.encode(value).length;
  return new Blob([value]).size;
}

function normalizeProvider(provider?: string): string {
  return (provider ?? "").trim().toLowerCase();
}

export function serverPricingKey(provider: string | undefined, model: string): string {
  return `${normalizeProvider(provider)}\0${model.trim()}`;
}

function bumpVersion(): void {
  useServerPricingStore.setState((s) => ({ version: s.version + 1 }));
}

function scheduleFlush(): void {
  if (flushScheduled) return;
  flushScheduled = true;
  queueMicrotask(() => {
    flushScheduled = false;
    void flushPending();
  });
}

async function flushPending(): Promise<void> {
  if (pendingQueue.size === 0) return;

  const items = Array.from(pendingQueue.entries());
  pendingQueue.clear();

  let chunk: Array<[string, { provider: string; model: string }]> = [];
  let chunkBytes = BATCH_WRAPPER_BYTES;

  const dispatch = () => {
    if (chunk.length === 0) return;
    const toSend = chunk;
    chunk = [];
    chunkBytes = BATCH_WRAPPER_BYTES;
    for (const [key] of toSend) {
      inFlightKeys.add(key);
    }
    void fetchChunk(toSend, generation);
  };

  for (const item of items) {
    const itemBytes = utf8ByteLength(JSON.stringify(item[1]));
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

async function fetchChunk(
  chunk: Array<[string, { provider: string; model: string }]>,
  gen: number,
): Promise<void> {
  const models = chunk.map(([, q]) => q);
  try {
    const resp = await api.getUsagePrices(models);
    if (gen !== generation) return;
    const now = Date.now();
    const returnedKeys = new Set<string>();
    for (const item of resp.prices) {
      const key = serverPricingKey(item.provider, item.model);
      returnedKeys.add(key);
      if (item.price) {
        cache.set(key, {
          state: "priced",
          tier: {
            input: item.price.input,
            output: item.price.output,
            cacheRead: item.price.cache_read,
            cacheWrite: item.price.cache_write,
          },
          updatedAt: now,
        });
      } else {
        cache.set(key, { state: "unpriced", updatedAt: now });
      }
    }
    // If a proxy or incompatible server omitted a requested pair from its
    // response, treat that pair as failed rather than unpriced so callers
    // render "—" and retry after backoff instead of mislabeling it unmapped.
    for (const [key] of chunk) {
      if (!returnedKeys.has(key)) {
        cache.set(key, { state: "failed", updatedAt: now });
      }
    }
    bumpVersion();
  } catch {
    if (gen !== generation) return;
    const now = Date.now();
    for (const [key] of chunk) {
      const existing = cache.get(key);
      // Stale-while-revalidate refresh failure: preserve the previous valid
      // rate rather than wiping it out with "—", and retry on the next read
      // past TTL.
      if (existing && (existing.state === "priced" || existing.state === "unpriced")) {
        cache.set(key, { ...existing, updatedAt: now - CACHE_TTL_MS + RETRY_BACKOFF_MS });
      } else {
        cache.set(key, { state: "failed", updatedAt: now });
      }
    }
    bumpVersion();
  } finally {
    if (gen === generation) {
      for (const [key] of chunk) {
        inFlightKeys.delete(key);
      }
    }
  }
}

function enqueuePair(provider: string, model: string): void {
  const key = serverPricingKey(provider, model);
  if (pendingQueue.has(key) || inFlightKeys.has(key)) return;
  pendingQueue.set(key, { provider, model });
  scheduleFlush();
}

function normalizeTestResult(
  result: ServerPriceLookup | ModelPricingTier | null,
): ServerPriceLookup {
  if (result === null) return { state: "unpriced" };
  if ("state" in result) return result;
  return { state: "priced", tier: result };
}

/**
 * Look up a (provider, model) pair in the server pricing cache. On a cache
 * miss, marks the key pending and schedules a batched POST /api/usage/prices
 * request in the current microtask.
 *
 * Blank models resolve locally as "unpriced" without hitting the network.
 * Strings exceeding the server's 256-byte limit resolve locally as "failed"
 * (unavailable) without hitting the network, so an overlong stored model name
 * cannot reject an entire batch, cannot activate unconfirmed local overrides,
 * and does not prompt the user to configure custom pricing.
 */
export function lookupServerPrice(
  provider: string | undefined,
  model: string,
): ServerPriceLookup {
  const normModel = model.trim();
  if (!normModel) return { state: "unpriced" };
  const normProvider = normalizeProvider(provider);

  if (
    utf8ByteLength(normProvider) > MAX_FIELD_BYTES ||
    utf8ByteLength(normModel) > MAX_FIELD_BYTES
  ) {
    return { state: "failed" };
  }

  if (testResolver) {
    return normalizeTestResult(testResolver(normProvider, normModel));
  }

  const key = serverPricingKey(normProvider, normModel);
  const now = Date.now();
  const entry = cache.get(key);

  if (entry) {
    if (entry.state === "priced" && entry.tier) {
      if (now - entry.updatedAt >= CACHE_TTL_MS) {
        enqueuePair(normProvider, normModel);
      }
      return { state: "priced", tier: entry.tier };
    }
    if (entry.state === "unpriced") {
      if (now - entry.updatedAt >= CACHE_TTL_MS) {
        enqueuePair(normProvider, normModel);
      }
      return { state: "unpriced" };
    }
    if (entry.state === "pending") {
      return { state: "pending" };
    }
    if (entry.state === "failed") {
      if (now - entry.updatedAt >= RETRY_BACKOFF_MS) {
        cache.set(key, { state: "pending", updatedAt: now });
        enqueuePair(normProvider, normModel);
        return { state: "pending" };
      }
      return { state: "failed" };
    }
  }

  cache.set(key, { state: "pending", updatedAt: now });
  enqueuePair(normProvider, normModel);
  return { state: "pending" };
}

/**
 * Subscribe a React component to both server-resolved rates and local custom
 * rate overrides. Pass the returned value in `useMemo` dependency arrays for
 * any derived cost calculation so it recomputes whenever either source updates.
 */
export function usePricingSnapshot(): {
  serverVersion: number;
  customPricings: ReturnType<typeof useCustomPricingStore.getState>["pricings"];
} {
  const serverVersion = useServerPricingStore((s) => s.version);
  const customPricings = useCustomPricingStore((s) => s.pricings);
  return useMemo(
    () => ({ serverVersion, customPricings }),
    [serverVersion, customPricings],
  );
}

/**
 * Clear all cached server rates and invalidate any in-flight lookups. Called
 * on login, logout, and session expiry so rates never leak across accounts or
 * servers.
 */
export function clearServerPricing(): void {
  generation += 1;
  cache.clear();
  pendingQueue.clear();
  inFlightKeys.clear();
  bumpVersion();
}

export function setServerPriceResolverForTest(fn: TestResolver | null): void {
  testResolver = fn;
  bumpVersion();
}

export function seedServerPricesForTest(
  entries: Array<{ provider?: string; model: string; tier: ModelPricingTier | null }>,
): void {
  const now = Date.now();
  for (const entry of entries) {
    const key = serverPricingKey(entry.provider, entry.model);
    if (entry.tier) {
      cache.set(key, { state: "priced", tier: entry.tier, updatedAt: now });
    } else {
      cache.set(key, { state: "unpriced", updatedAt: now });
    }
  }
  bumpVersion();
}

export function resetServerPricingForTest(): void {
  testResolver = null;
  clearServerPricing();
}
