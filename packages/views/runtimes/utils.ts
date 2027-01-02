import type {
  AgentRuntime,
  RuntimeUsage,
  RuntimeUsageByAgent,
} from "@multica/core/types";
import { getCustomPricing } from "@multica/core/runtimes/custom-pricing-store";
import {
  lookupServerPrice,
  type ModelPricingTier,
} from "@multica/core/runtimes/server-pricing";

// A live local daemon re-registers itself within seconds of a server-side
// delete (daemon self-heal, #2404), so deleting an online local runtime from
// the UI has no lasting effect. Both the detail page and the list row menu
// gate their Delete affordance on this same predicate.
export function isSelfHealingRuntime(runtime: AgentRuntime): boolean {
  return runtime.runtime_mode === "local" && runtime.status === "online";
}

// Formatting helpers

// Turns the back-end's `device_info` string ("MacBook-Pro · darwin-amd64",
// "some-host · linux-amd64") into something humans recognise. We don't have
// hardware model or geo data on the wire today, so we settle for an OS-aware
// rewrite of the GOOS/GOARCH suffix while preserving the hostname.
export function formatDeviceInfo(raw: string | null): string | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  return trimmed
    .split(" · ")
    .map((part) => prettifyOsArch(part))
    .join(" · ");
}

function prettifyOsArch(part: string): string {
  const lower = part.toLowerCase();
  // Pattern: <os>-<arch>; e.g. darwin-amd64, linux-arm64, windows-amd64.
  const match = lower.match(/^(darwin|linux|windows|freebsd|openbsd|netbsd)-(amd64|arm64|386|arm)$/);
  if (!match) return part;
  const os = match[1] ?? "";
  const arch = match[2] ?? "";
  const osLabel = OS_LABEL[os] ?? os;
  const archLabel = ARCH_LABEL[arch] ?? arch;
  return `${osLabel} (${archLabel})`;
}

const OS_LABEL: Record<string, string> = {
  darwin: "macOS",
  linux: "Linux",
  windows: "Windows",
  freebsd: "FreeBSD",
  openbsd: "OpenBSD",
  netbsd: "NetBSD",
};

const ARCH_LABEL: Record<string, string> = {
  amd64: "x86_64",
  arm64: "arm64",
  "386": "x86",
  arm: "arm",
};

const TOKEN_UNITS = [
  { divisor: 1, suffix: "" },
  { divisor: 1_000, suffix: "K" },
  { divisor: 1_000_000, suffix: "M" },
  { divisor: 1_000_000_000, suffix: "B" },
  { divisor: 1_000_000_000_000, suffix: "T" },
] as const;

export function formatTokens(n: number): string {
  const magnitude = Math.abs(n);
  let unitIndex = TOKEN_UNITS.findLastIndex(
    ({ divisor }) => magnitude >= divisor,
  );
  unitIndex = Math.max(unitIndex, 0);

  let unit = TOKEN_UNITS[unitIndex]!;
  let scaled = n / unit.divisor;

  // Promote values that round across a unit boundary (999,999 -> 1M), so a
  // compact label never renders as 1000K / 1000M and grows unnecessarily.
  if (
    Math.abs(Number(scaled.toFixed(1))) >= 1_000 &&
    unitIndex < TOKEN_UNITS.length - 1
  ) {
    unit = TOKEN_UNITS[unitIndex + 1]!;
    scaled = n / unit.divisor;
  }

  return `${Number(scaled.toFixed(1))}${unit.suffix}`;
}

/**
 * Whole-number prompt-cache hit rate across mutually exclusive input buckets.
 * Callers must sum each bucket before calling so the result is a ratio of sums,
 * never an average of per-row percentages. Output tokens are not input-side
 * traffic and therefore do not belong in the denominator.
 *
 * Returns null when no input-side usage was reported. Round ordinary values to
 * the nearest percent, but reserve 100% for a genuinely complete cache hit.
 */
export function cacheHitRatePercent(
  inputTokens: number,
  cacheReadTokens: number,
  cacheWriteTokens: number,
): number | null {
  const inputSideTokens = inputTokens + cacheReadTokens + cacheWriteTokens;
  if (inputSideTokens <= 0) return null;

  const percent = (cacheReadTokens / inputSideTokens) * 100;
  return percent === 100 ? 100 : Math.min(Math.round(percent), 99);
}

// Cents below $100, whole dollars above — two decimals on a four-figure spend
// is noise, and dropping them below $100 would round most single runs to $0.
export function formatUsd(n: number): string {
  if (n >= 100) return `$${n.toFixed(0)}`;
  return `$${n.toFixed(2)}`;
}

export type CostStatus = "complete" | "partial" | "unavailable";

export interface CostCompleteness {
  status: CostStatus;
  hasPendingOrFailed: boolean;
  hasMissingRates: boolean;
  hasPricedRows: boolean;
}

export const COMPLETE_COST_COMPLETENESS: CostCompleteness = {
  status: "complete",
  hasPendingOrFailed: false,
  hasMissingRates: false,
  hasPricedRows: false,
};

export function costStatusFromFlags(flags: {
  hasPendingOrFailed: boolean;
  hasMissingRates: boolean;
  hasPricedRows: boolean;
}): CostStatus {
  if (flags.hasPendingOrFailed) return "unavailable";
  if (!flags.hasMissingRates) return "complete";
  return flags.hasPricedRows ? "partial" : "unavailable";
}

export function mergeCostCompleteness(
  items: readonly (CostCompleteness | undefined)[],
): CostCompleteness {
  let hasPendingOrFailed = false;
  let hasMissingRates = false;
  let hasPricedRows = false;
  for (const item of items) {
    if (!item) continue;
    hasPendingOrFailed ||= item.hasPendingOrFailed;
    hasMissingRates ||= item.hasMissingRates;
    hasPricedRows ||= item.hasPricedRows;
  }
  return {
    status: costStatusFromFlags({
      hasPendingOrFailed,
      hasMissingRates,
      hasPricedRows,
    }),
    hasPendingOrFailed,
    hasMissingRates,
    hasPricedRows,
  };
}

export function formatUsdWithStatus(n: number, status: CostStatus): string {
  if (status === "unavailable") return "—";
  const formatted = formatUsd(n);
  return status === "partial" ? `≥${formatted}` : formatted;
}

export function formatCredits(n: number): string {
  if (n >= 1000) return formatTokens(n);
  if (n >= 100) return n.toFixed(0);
  return String(Number(n.toFixed(2)));
}

/**
 * A run's spend for display. Credits have no USD rate, so a credit-billed run
 * shows its credits and a mix shows both; `creditsLabel` supplies the
 * translated unit and provider name. Different providers' credits cannot
 * be added together or combined with Multica's own billing credits.
 */
export function formatSpend(
  usage: Pick<TaskUsageSummary, "cost" | "credits"> & { costStatus?: CostStatus },
  creditsLabel: (credits: string, provider: string) => string,
): string {
  const status = usage.costStatus ?? "complete";
  const parts: string[] = [];
  if (status === "unavailable") {
    parts.push("—");
  } else if (status === "partial") {
    parts.push(`≥${formatUsd(usage.cost)}`);
  } else if (usage.cost > 0 || usage.credits.size === 0) {
    parts.push(formatUsd(usage.cost));
  }
  for (const [provider, credits] of usage.credits) {
    parts.push(creditsLabel(formatCredits(credits), provider));
  }
  return parts.join(" + ");
}

/** False for usage billed only in credits, whose token count is not reported. */
export function hasTokenFigure(usage: Pick<TaskUsageSummary, "tokens" | "credits">): boolean {
  return usage.tokens > 0 || usage.credits.size === 0;
}

// Cost estimation
//
// Canonical per-million-token USD rates live on the server
// (server/internal/metrics/pricing.go and cursor_pricing.go) and are fetched
// via POST /api/usage/prices through TanStack Query (`server-pricing.ts`).
//
// Precedence:
//   1. Provider-reported authoritative cost (`cost_usd_ticks`) covers the
//      already-costed portion of each row.
//   2. Server rate from `lookupServerPrice(provider, model)` covers uncosted
//      tokens when available.
//   3. User-supplied local override (`custom-pricing-store`) applies ONLY when
//      the server confirms it has no rate (`state === "unpriced"`), so local
//      overrides never shadow server-maintained rates or fire while rates are
//      still loading/unavailable.

// Canonical provider token for keying: trimmed + lowercased so lookup keys,
// storage keys, and grouping labels tolerate case drift in the stored value.
// Returns "" when no provider is known.
function normalizeProvider(provider?: string): string {
  return provider?.trim().toLowerCase() ?? "";
}

// Provider-qualify a key, skipping the prefix when the key already carries
// this provider (an upstream-qualified `cursor/auto` must not become
// `cursor/cursor/auto`). `provider` must already be normalized.
function qualify(provider: string, key: string): string {
  return key.startsWith(`${provider}/`) ? key : `${provider}/${key}`;
}

// Lookup keys for the user-supplied local custom-pricing store, tried only
// after the server confirms a pair is unpriced. Preserves the same alias
// canonicalization and Cursor Fast-mode isolation the client table used before,
// so existing saved custom overrides keep matching identically.
function pricingCandidates(model: string, provider?: string): string[] {
  const base = canonicalCandidates(model);
  const p = normalizeProvider(provider);
  if (!p) return base;
  if (p === "cursor") return cursorPricingCandidates(model, base);
  if (p === "antigravity") return antigravityPricingCandidates(model, base, p);
  return [...base.map((c) => qualify(p, c)), ...base];
}

// Cursor's catalog ids are a base model plus variant parts, in no fixed
// order: `claude-opus-4-7-thinking-high-fast`, `claude-4.6-sonnet-medium-thinking`,
// `cursor-grok-4.6-high`, or the parameterized
// `claude-opus-4-8[context=1m,effort=high,fast=true]`.
const CURSOR_VARIANT_SUFFIX = /-(?:fast|thinking|none|minimal|low|medium|high|xhigh|extra-high|max)$/;

function cursorBaseModel(model: string): { base: string; fast: boolean } {
  let id = model.trim().toLowerCase();
  let fast = false;
  const params = id.match(/\[([^\]]*)\]$/);
  if (params) {
    fast = /(?:^|,)\s*fast\s*=\s*true\s*(?:,|$)/.test(params[1] ?? "");
    id = id.slice(0, params.index);
  }
  for (let m = id.match(CURSOR_VARIANT_SUFFIX); m; m = id.match(CURSOR_VARIANT_SUFFIX)) {
    if (m[0] === "-fast") fast = true;
    id = id.slice(0, m.index);
  }
  return { base: id.replace(/^cursor-/, ""), fast };
}

// Fast mode bills above the standard rate, so a Fast variant resolves only
// through its exact id or its own `cursor/<base>-fast` row — never through a
// canonical form (`[fast=true]` stripped as a context tag) or the base
// model's price. Standard variants try the exact ids, then the Cursor base
// row, then the bare vendor row for the same SKU.
function cursorPricingCandidates(model: string, canonical: string[]): string[] {
  const { base, fast } = cursorBaseModel(model);
  if (fast) return [qualify("cursor", model), `cursor/${base}-fast`];
  const qualified = canonical.map((c) => qualify("cursor", c));
  if (!base) return [...qualified, ...canonical];
  return [...new Set([...qualified, `cursor/${base}`, base, ...canonical])];
}

// Antigravity labels Claude models with the reasoning effort or its Thinking
// mode, as a slug suffix (`claude-opus-5-5-high`, `claude-opus-4-6-thinking`)
// or a display label (`Claude Opus 5.5 (High)`, `Claude Opus 5.5 (Thinking)`);
// both select reasoning, not a SKU, so they price at the base tier like
// canonGemini, scoped to antigravity — a bare `claude-opus-5-5-high`
// elsewhere stays unmapped. GPT-OSS 120B arrives as `GPT-OSS 120B (Medium)`
// or an effort-suffixed slug and resolves to `antigravity/gpt-oss-120b`.
const ANTIGRAVITY_CLAUDE_DISPLAY =
  /^(?:[a-z][a-z0-9_-]*[/:])*claude (opus|sonnet|haiku|fable) (\d+(?:[.-]\d+)?)(?: \((?:minimal|low|medium|high|thinking)\))?$/i;
const ANTIGRAVITY_CLAUDE_EFFORT =
  /^(?:[a-z][a-z0-9_-]*[/:])*(claude-(?:opus|sonnet|haiku|fable)-\d+(?:[.-]\d+)?)-(?:minimal|low|medium|high|thinking)$/i;
const ANTIGRAVITY_GPT_OSS_120B =
  /^(?:[a-z][a-z0-9_-]*[/:])*gpt-oss(?:-120b(?:-(?:low|medium|high))?| 120b(?: \((?:low|medium|high)\))?)$/i;

function antigravityBaseModel(model: string): string | undefined {
  const id = model.trim().replace(/\[[^\]]+\]$/, "");
  const display = ANTIGRAVITY_CLAUDE_DISPLAY.exec(id);
  if (display) return `claude-${display[1]}-${display[2]!.replace(/\./g, "-")}`.toLowerCase();
  const effort = ANTIGRAVITY_CLAUDE_EFFORT.exec(id);
  if (effort) return effort[1]!.replace(/\./g, "-").toLowerCase();
  return ANTIGRAVITY_GPT_OSS_120B.test(id) ? "gpt-oss-120b" : undefined;
}

function antigravityPricingCandidates(model: string, base: string[], provider: string): string[] {
  const resolved = antigravityBaseModel(model);
  if (!resolved) return [...base.map((c) => qualify(provider, c)), ...base];
  return [...base.map((c) => qualify(provider, c)), `${provider}/${resolved}`, ...base, resolved];
}

const canonicalCandidatesCache = new Map<string, string[]>();
function canonicalCandidates(model: string): string[] {
  const cached = canonicalCandidatesCache.get(model);
  if (cached) return cached;
  const seen = new Set<string>();
  const out: string[] = [];
  const push = (s: string) => {
    if (!s || seen.has(s)) return;
    seen.add(s);
    out.push(s);
  };
  const stripDate = (s: string) =>
    s.replace(/-(20\d{2}-\d{2}-\d{2}|20\d{6}|latest)$/, "");
  const stripProvider = (s: string) => {
    let cur = s;
    for (;;) {
      const i = cur.indexOf("/");
      const j = cur.indexOf(":");
      const sep = i === -1 ? j : j === -1 ? i : Math.min(i, j);
      if (sep <= 0 || !/^[a-z][a-z0-9_-]*$/i.test(cur.slice(0, sep))) break;
      cur = cur.slice(sep + 1);
    }
    return cur;
  };
  const canonAnthropic = (s: string) =>
    s.startsWith("claude-") ? s.replace(/\./g, "-") : s;
  const canonMinimax = (s: string) =>
    /^minimax-/i.test(s) ? s.toLowerCase() : s;
  // Amazon Bedrock prefixes Anthropic ids with a region family (`us.`, `eu.`,
  // `apac.`, `global.`) and the vendor (`anthropic.`), and appends the
  // inference-profile version to snapshot ids (`...-20250929-v1:0`). Only the
  // vendor-prefixed forms are rewritten so local custom-pricing overrides match
  // the same canonical ids; `us.amazon.nova-*` stays unrewritten. Mirrors
  // `NormalizeBedrock` in server/pkg/modelid/bedrock.go.
  const stripBedrock = (s: string) => {
    const prefix = /^(?:(?:us|eu|apac|global)\.)?anthropic\.(claude-)/;
    if (!prefix.test(s)) return s;
    return s
      .replace(prefix, "$1")
      .replace(/-v\d+:\d+(\[[^\]]+\])?$/, "$1");
  };
  const stripContextTag = (s: string) => s.replace(/\[[^\]]+\]$/, "");
  const canonGemini = (s: string) => {
    const display =
      /^gemini (\d+(?:\.\d+)?) (flash(?:-lite)?|pro|argon|carbon|hydrogen|neon)(?: \((?:minimal|low|medium|high|extra)\))?$/i.exec(
        s,
      );
    if (display) return `gemini-${display[1]}-${display[2]}`.toLowerCase();
    const slug =
      /^(gemini-\d+(?:\.\d+)?-(?:flash(?:-lite)?|pro|argon|carbon|hydrogen|neon))(?:-(?:minimal|low|medium|high|xhigh))?$/i.exec(
        s,
      );
    return slug ? slug[1]!.toLowerCase() : s;
  };

  const raw = model;
  const noProvider = stripProvider(raw);
  const dashed = canonAnthropic(noProvider);
  const noTag = stripContextTag(dashed);
  const bedrock = canonAnthropic(stripContextTag(stripBedrock(noProvider)));

  push(raw);
  push(noProvider);
  push(dashed);
  push(noTag);
  push(bedrock);
  push(stripDate(raw));
  push(stripDate(noProvider));
  push(stripDate(dashed));
  push(stripDate(noTag));
  push(stripDate(bedrock));
  push(canonGemini(noTag));
  push(canonGemini(stripDate(noTag)));
  push(canonMinimax(noTag));
  canonicalCandidatesCache.set(model, out);
  return out;
}

function resolveCustomPricing(
  model: string,
  provider?: string,
): ModelPricingTier | undefined {
  for (const candidate of pricingCandidates(model, provider)) {
    const hit = getCustomPricing(candidate);
    if (hit) return hit;
  }
  return undefined;
}

function resolvePricing(
  model: string,
  provider?: string,
): ModelPricingTier | undefined {
  if (!model) return undefined;
  const server = lookupServerPrice(provider, model);
  if (server.state === "priced") return server.tier;
  if (server.state !== "unpriced") return undefined;
  return resolveCustomPricing(model, provider);
}

// The canonical storage/diagnostic key for a (model, provider) pair: the
// provider-qualified form when a provider is known, else the bare model.
// `collectUnmappedModels` returns these, and the custom-pricing dialog keys
// overrides by them, so a user-entered rate for `cursor/auto` resolves only
// for Cursor rows — not for another provider that also reports `auto`.
export function pricingKey(model: string, provider?: string): string {
  const p = normalizeProvider(provider);
  return p ? qualify(p, model) : model;
}

// Display/grouping key for a usage row's model. Self-resolving ids
// (vendor-prefixed SKUs like `claude-opus-4-7`, and the legacy `cursor`
// fallback whose key equals the provider name) stay bare; a generic id that
// only prices under a provider (`auto`, `composer-*`) is provider-qualified
// so two providers reporting the same bare id don't merge into one mislabelled
// row, and the label matches what `collectUnmappedModels` / the pricing dialog
// surface.
export function modelGroupingKey(model: string, provider?: string): string {
  if (!model) return normalizeProvider(provider) || "unknown";
  return isSelfResolvingId(model) ? model : pricingKey(model, provider);
}

// Whether a model id prices on its own without a provider qualifier (a
// vendor-prefixed SKU, or the legacy `cursor` fallback). Probes the BARE
// model on purpose so a provider-qualified row never collapses to a bare key.
function isSelfResolvingId(model: string): boolean {
  return isModelPriced(model);
}

// Whether a (model, provider) pair currently resolves to a known rate (either
// from the server pricing table or a local custom override once the server
// confirmed no built-in rate exists).
export function isModelPriced(model: string, provider?: string): boolean {
  return resolvePricing(model, provider) !== undefined;
}

function hasUncostedTokens(usage: Priceable): boolean {
  const uncosted = uncostedTokens(usage);
  return (
    uncosted.input > 0 ||
    uncosted.output > 0 ||
    uncosted.cacheRead > 0 ||
    uncosted.cacheWrite > 0
  );
}

// Inspect whether a single usage row's cost is complete, partial, or
// unavailable. Rows fully covered by provider-reported `cost_usd_ticks`
// (no uncosted tokens remaining) are always complete and never block on
// server rate fetches.
export function inspectRowCostStatus(row: Priceable): CostCompleteness {
  const hasAuthoritative = (row.cost_usd_ticks ?? 0) > 0;
  if (!hasUncostedTokens(row)) {
    return {
      status: "complete",
      hasPendingOrFailed: false,
      hasMissingRates: false,
      hasPricedRows: hasAuthoritative,
    };
  }
  if (!row.model) {
    return {
      status: hasAuthoritative ? "partial" : "unavailable",
      hasPendingOrFailed: false,
      hasMissingRates: true,
      hasPricedRows: hasAuthoritative,
    };
  }
  const server = lookupServerPrice(row.provider, row.model);
  if (server.state === "priced") {
    return {
      status: "complete",
      hasPendingOrFailed: false,
      hasMissingRates: false,
      hasPricedRows: true,
    };
  }
  if (server.state === "pending" || server.state === "failed") {
    return {
      status: "unavailable",
      hasPendingOrFailed: true,
      hasMissingRates: false,
      hasPricedRows: hasAuthoritative,
    };
  }
  if (resolveCustomPricing(row.model, row.provider)) {
    return {
      status: "complete",
      hasPendingOrFailed: false,
      hasMissingRates: false,
      hasPricedRows: true,
    };
  }
  return {
    status: hasAuthoritative ? "partial" : "unavailable",
    hasPendingOrFailed: false,
    hasMissingRates: true,
    hasPricedRows: hasAuthoritative,
  };
}

// Inspect cost completeness across a collection of usage rows:
//   - "unavailable" when any needed rate is loading/failed, OR every row with
//     uncosted tokens is unpriced and no authoritative cost exists ("—").
//   - "partial" when some rows have priced/authoritative cost and others are
//     confirmed unpriced ("≥$X.XX").
//   - "complete" when every row with uncosted tokens has a rate ("$X.XX").
export function inspectRowsCostStatus(rows: readonly Priceable[]): CostCompleteness {
  let hasPendingOrFailed = false;
  let hasMissingRates = false;
  let hasPricedRows = false;
  for (const row of rows) {
    const c = inspectRowCostStatus(row);
    hasPendingOrFailed ||= c.hasPendingOrFailed;
    hasMissingRates ||= c.hasMissingRates;
    hasPricedRows ||= c.hasPricedRows;
  }
  return {
    status: costStatusFromFlags({
      hasPendingOrFailed,
      hasMissingRates,
      hasPricedRows,
    }),
    hasPendingOrFailed,
    hasMissingRates,
    hasPricedRows,
  };
}

// Inspect whether cache-savings estimates across `rows` are complete, partial,
// or unavailable. Only rows with `cache_read_tokens > 0` depend on a rate.
export function inspectCacheSavingsStatus(rows: readonly Priceable[]): CostStatus {
  let hasPendingOrFailed = false;
  let hasMissingRates = false;
  let hasPricedRows = false;
  for (const row of rows) {
    if (row.cache_read_tokens <= 0) continue;
    if (!row.model) {
      hasMissingRates = true;
      continue;
    }
    const server = lookupServerPrice(row.provider, row.model);
    if (server.state === "priced") {
      hasPricedRows = true;
    } else if (server.state === "pending" || server.state === "failed") {
      hasPendingOrFailed = true;
    } else if (resolveCustomPricing(row.model, row.provider)) {
      hasPricedRows = true;
    } else {
      hasMissingRates = true;
    }
  }
  return costStatusFromFlags({
    hasPendingOrFailed,
    hasMissingRates,
    hasPricedRows,
  });
}

// Returns the unique, sorted list of pricing keys present in `rows` that the
// server confirmed have no rate and no local custom override covers. Pending
// and failed server lookups are excluded so the UI renders "—" without
// flashing a misleading "Set custom prices" banner during load or against an
// older server.
export function collectUnmappedModels(rows: readonly Priceable[]): string[] {
  const set = new Set<string>();
  for (const r of rows) {
    if (!r.model) continue;
    const needsEstimate = hasUncostedTokens(r);
    if (!needsEstimate && (r.cost_usd_ticks ?? 0) > 0) continue;
    const server = lookupServerPrice(r.provider, r.model);
    if (server.state !== "unpriced") continue;
    if (resolveCustomPricing(r.model, r.provider)) continue;
    set.add(pricingKey(r.model, r.provider));
  }
  return Array.from(set).toSorted();
}

// Anything carrying per-model token totals can be priced — RuntimeUsage and
// RuntimeUsageByAgent share this shape on purpose
// (the back-end keeps the model dimension specifically so the client can
// run this calculation for any aggregation axis).
// `provider` is optional so callers with provider-less rows (and existing
// test fixtures) still type-check; when present it disambiguates generic
// model ids during pricing. RuntimeUsage / RuntimeUsageByAgent /
// DashboardUsageDaily / DashboardUsageByAgent all carry it on the wire.
export type Priceable = Pick<
  RuntimeUsage,
  | "model"
  | "input_tokens"
  | "output_tokens"
  | "cache_read_tokens"
  | "cache_write_tokens"
> & {
  provider?: string;
  cost_usd_ticks?: number;
  credits_micros?: number;
  uncosted_input_tokens?: number;
  uncosted_output_tokens?: number;
  uncosted_cache_read_tokens?: number;
  uncosted_cache_write_tokens?: number;
};

// Providers report cost in ticks of 1e-10 USD (xAI's unit), which keeps
// sub-cent turn costs exact as integers all the way from the agent to here.
const COST_USD_TICKS_PER_USD = 10_000_000_000;

// The tokens in a row that still need pricing from the table above, i.e. the
// ones no provider priced for us.
//
// A backend older than the cost split sends no `uncosted_*` at all. Treating
// that as "0 tokens left to estimate" would report $0 for every row, so
// `undefined` falls back to the full token counts — exactly the pre-split
// behaviour. The one exception is a row that DOES carry an authoritative cost
// without the split: adding a full-token estimate on top would double-charge
// it, so the authoritative figure stands alone. A current backend always sends
// both, so this only guards against version drift.
function uncostedTokens(usage: Priceable): {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
} {
  if (usage.uncosted_input_tokens === undefined) {
    if ((usage.cost_usd_ticks ?? 0) > 0) {
      return { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 };
    }
    return {
      input: usage.input_tokens,
      output: usage.output_tokens,
      cacheRead: usage.cache_read_tokens,
      cacheWrite: usage.cache_write_tokens,
    };
  }
  return {
    input: usage.uncosted_input_tokens,
    output: usage.uncosted_output_tokens ?? 0,
    cacheRead: usage.uncosted_cache_read_tokens ?? 0,
    cacheWrite: usage.uncosted_cache_write_tokens ?? 0,
  };
}

// Cost of a usage row: what the provider actually charged, plus a rate-table
// estimate for whatever it didn't charge for.
//
// The rate table cannot express request-level pricing rules — xAI bills a Grok
// request at 2x once its prompt reaches 200K tokens, and these rows aggregate
// every model call in a turn, so the token counts genuinely cannot say which
// tier a given request hit. Where the provider tells us its own price, that
// number is the bill and no estimate can improve on it.
//
// Both halves are summed rather than one winning outright because a single row
// can aggregate both kinds of source row (two providers in a bucket, or Grok
// either side of a CLI upgrade). Custom pricing overrides still apply — but
// only to the estimated half, since they are a user's guess at a rate and the
// authoritative half is not a guess.
export function estimateCost(usage: Priceable): number {
  const authoritative = (usage.cost_usd_ticks ?? 0) / COST_USD_TICKS_PER_USD;
  const pricing = resolvePricing(usage.model, usage.provider);
  if (!pricing) return authoritative;
  const uncosted = uncostedTokens(usage);
  return (
    authoritative +
    (uncosted.input * pricing.input +
      uncosted.output * pricing.output +
      uncosted.cacheRead * pricing.cacheRead +
      uncosted.cacheWrite * pricing.cacheWrite) /
      1_000_000
  );
}

export interface CostBreakdown {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
}

// Per-token-type split of `estimateCost`. The estimated half splits naturally;
// the authoritative half arrives as one number per row, so it is distributed
// across the buckets in the same proportions the rate table would have charged.
// Only the total is authoritative — the split is presentation, and doing it
// this way keeps the stacked chart summing to the headline figure instead of
// silently under-drawing every Grok row.
export function estimateCostBreakdown(usage: Priceable): CostBreakdown {
  const pricing = resolvePricing(usage.model, usage.provider);
  if (!pricing) {
    // No rates to split by, but the provider may still have priced the turn
    // itself. Returning zeros here would make the stacked chart disagree with
    // the headline `estimateCost` on exactly the rows whose cost is EXACT, so
    // the charge lands whole in one bucket instead.
    return {
      input: (usage.cost_usd_ticks ?? 0) / COST_USD_TICKS_PER_USD,
      output: 0,
      cacheRead: 0,
      cacheWrite: 0,
    };
  }
  const uncosted = uncostedTokens(usage);
  const breakdown: CostBreakdown = {
    input: (uncosted.input * pricing.input) / 1_000_000,
    output: (uncosted.output * pricing.output) / 1_000_000,
    cacheRead: (uncosted.cacheRead * pricing.cacheRead) / 1_000_000,
    cacheWrite: (uncosted.cacheWrite * pricing.cacheWrite) / 1_000_000,
  };

  const authoritative = (usage.cost_usd_ticks ?? 0) / COST_USD_TICKS_PER_USD;
  if (authoritative <= 0) return breakdown;

  // Shape the authoritative charge like the rate table would have priced the
  // tokens it covers — the row's full tokens minus the estimated ones.
  const shape = {
    input: ((usage.input_tokens - uncosted.input) * pricing.input) / 1_000_000,
    output: ((usage.output_tokens - uncosted.output) * pricing.output) / 1_000_000,
    cacheRead:
      ((usage.cache_read_tokens - uncosted.cacheRead) * pricing.cacheRead) / 1_000_000,
    cacheWrite:
      ((usage.cache_write_tokens - uncosted.cacheWrite) * pricing.cacheWrite) / 1_000_000,
  };
  const shapeTotal = shape.input + shape.output + shape.cacheRead + shape.cacheWrite;
  if (shapeTotal <= 0) {
    // Nothing to shape it with (unpriced tokens, or a row carrying cost but no
    // tokens). Keep the money in the total rather than dropping it.
    return { ...breakdown, input: breakdown.input + authoritative };
  }
  const scale = authoritative / shapeTotal;
  return {
    input: breakdown.input + shape.input * scale,
    output: breakdown.output + shape.output * scale,
    cacheRead: breakdown.cacheRead + shape.cacheRead * scale,
    cacheWrite: breakdown.cacheWrite + shape.cacheWrite * scale,
  };
}

// Per-run usage

/** Collapsed usage for one agent run, or for a set of runs. */
export interface TaskUsageSummary {
  /** input + output + cacheRead + cacheWrite, matching the usage page's headline. */
  tokens: number;
  cost: number;
  costStatus: CostStatus;
  costCompleteness: CostCompleteness;
  cacheSavings: number;
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
  /** Distinct models this run touched, in first-seen order. Usually one. */
  models: string[];
  /** Credits grouped by provider, since their credit units are not interchangeable. */
  credits: ReadonlyMap<string, number>;
}

/**
 * Collapse a run's per-model usage slices into one summary.
 *
 * Cost is summed per slice rather than computed from the totals, because each
 * slice may be priced by a different rate — a run that spilled from Sonnet to
 * Opus has two rows and pricing their sum at either rate would be wrong. This
 * is the same reason the wire format keeps the model dimension at all.
 *
 * Returns `null` for both `undefined` and `[]`: neither means "this run was
 * free", they mean "we have no figure", and the UI must render an em dash. A
 * caller that summed to 0 instead would silently claim a run cost nothing.
 */
export function summarizeTaskUsage(
  usage: readonly Priceable[] | undefined,
): TaskUsageSummary | null {
  if (!usage || usage.length === 0) return null;

  const models: string[] = [];
  const credits = new Map<string, number>();
  const completeness = inspectRowsCostStatus(usage);
  const summary: TaskUsageSummary = {
    tokens: 0, cost: 0, costStatus: completeness.status, costCompleteness: completeness, cacheSavings: 0,
    input: 0, output: 0, cacheRead: 0, cacheWrite: 0,
    models, credits,
  };

  for (const slice of usage) {
    summary.input += slice.input_tokens;
    summary.output += slice.output_tokens;
    summary.cacheRead += slice.cache_read_tokens;
    summary.cacheWrite += slice.cache_write_tokens;
    summary.cost += estimateCost(slice);
    summary.cacheSavings += estimateCacheSavings(slice);
    if (slice.model && !models.includes(slice.model)) models.push(slice.model);
    if (slice.credits_micros != null) {
      const provider = slice.provider || "unknown";
      credits.set(provider, (credits.get(provider) ?? 0) + slice.credits_micros / 1e6);
    }
  }
  summary.tokens =
    summary.input + summary.output + summary.cacheRead + summary.cacheWrite;

  return summary;
}

/**
 * Sum many runs' usage into one figure — the issue-level total shown on the
 * execution-log header. Runs with no recorded usage contribute nothing and do
 * not make the total null; the total is null only when NO run has usage, i.e.
 * when there is genuinely nothing to show.
 */
export function summarizeTaskUsageAcross(
  runs: readonly (readonly Priceable[] | undefined)[],
): TaskUsageSummary | null {
  return summarizeTaskUsage(runs.flatMap((u) => u ?? []));
}

// Cache savings: what cache *reads* would have cost at full input pricing
// minus what they actually cost at the discounted cache-hit rate. This is a
// reconstruction of "money the cache saved you", not real-world spend.
export function estimateCacheSavings(usage: Priceable): number {
  const pricing = resolvePricing(usage.model, usage.provider);
  if (!pricing) return 0;
  const wouldHaveCost = (usage.cache_read_tokens * pricing.input) / 1_000_000;
  const actualCost = (usage.cache_read_tokens * pricing.cacheRead) / 1_000_000;
  return wouldHaveCost - actualCost;
}

// Data aggregation

export interface DailyTokenData {
  date: string;
  label: string;
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
}

export interface DailyCostData {
  date: string;
  label: string;
  cost: number;
}

// Stacked variant — splits the daily $ figure into the four components that
// drive billing. Every component `estimateCost` charges for has to be here:
// `total` is what the tooltip and the empty-state check read, so a component
// missing from the stack is money missing from the user's cost figure.
//
// Cache reads were once excluded on the theory that their rate was too small
// to see. It isn't: across the current rate table cached input is ~10x cheaper
// than uncached, not ~100x, and agent sessions routinely read tens of times
// more cached tokens than uncached ones — so cache read is often the LARGEST
// segment, and dropping it understated some buckets by >50% (MUL-6334).
//
// Cache *savings* — a reconstruction of what the discount avoided — is a
// separate KPI and deliberately not part of this stack; savings is not spend.
export interface DailyCostStackData {
  date: string;
  label: string;
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
  total: number;
  costStatus?: CostStatus;
}

export interface ModelDistribution {
  model: string;
  tokens: number;
  cost: number;
}

export interface WeeklyTokenData {
  weekStart: string;
  weekEnd: string;
  // X-axis tick — Monday of the week, e.g. "May 12".
  label: string;
  // Tooltip header — inclusive range, e.g. "May 12 – May 18".
  rangeLabel: string;
  // True when `weekEnd` is in the future (today is mid-week). Surface this
  // in the chart so the bar can be drawn at reduced opacity / striped to
  // signal "don't read this as a finished week".
  partial: boolean;
  daysCovered: number;
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
}

export interface WeeklyCostStackData {
  weekStart: string;
  weekEnd: string;
  label: string;
  rangeLabel: string;
  partial: boolean;
  daysCovered: number;
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
  total: number;
  costStatus?: CostStatus;
}

export function aggregateByDate(usage: RuntimeUsage[]): {
  dailyTokens: DailyTokenData[];
  dailyCost: DailyCostData[];
  dailyCostStack: DailyCostStackData[];
  modelDist: ModelDistribution[];
} {
  const dateMap = new Map<string, Omit<DailyTokenData, "label">>();
  const costMap = new Map<string, number>();
  const stackMap = new Map<
    string,
    {
      input: number;
      output: number;
      cacheRead: number;
      cacheWrite: number;
      completeness: CostCompleteness;
    }
  >();
  const modelMap = new Map<string, { tokens: number; cost: number }>();

  for (const u of usage) {
    const existing = dateMap.get(u.date) ?? {
      date: u.date,
      input: 0,
      output: 0,
      cacheRead: 0,
      cacheWrite: 0,
    };
    existing.input += u.input_tokens;
    existing.output += u.output_tokens;
    existing.cacheRead += u.cache_read_tokens;
    existing.cacheWrite += u.cache_write_tokens;
    dateMap.set(u.date, existing);

    const dayCost = (costMap.get(u.date) ?? 0) + estimateCost(u);
    costMap.set(u.date, dayCost);

    const breakdown = estimateCostBreakdown(u);
    const stack = stackMap.get(u.date) ?? {
      input: 0,
      output: 0,
      cacheRead: 0,
      cacheWrite: 0,
      completeness: COMPLETE_COST_COMPLETENESS,
    };
    stack.input += breakdown.input;
    stack.output += breakdown.output;
    stack.cacheRead += breakdown.cacheRead;
    stack.cacheWrite += breakdown.cacheWrite;
    stack.completeness = mergeCostCompleteness([
      stack.completeness,
      inspectRowCostStatus(u),
    ]);
    stackMap.set(u.date, stack);

    const modelName = modelGroupingKey(u.model, u.provider);
    const m = modelMap.get(modelName) ?? { tokens: 0, cost: 0 };
    m.tokens +=
      u.input_tokens + u.output_tokens + u.cache_read_tokens + u.cache_write_tokens;
    m.cost += estimateCost(u);
    modelMap.set(modelName, m);
  }

  const formatLabel = (d: string) => {
    const date = new Date(d + "T00:00:00");
    return `${date.getMonth() + 1}/${date.getDate()}`;
  };

  const dailyTokens = Array.from(dateMap.values())
    .toSorted((a, b) => a.date.localeCompare(b.date))
    .map((d) => ({ ...d, label: formatLabel(d.date) }));

  const dailyCost = Array.from(costMap.entries())
    .toSorted(([a], [b]) => a.localeCompare(b))
    .map(([date, cost]) => ({
      date,
      label: formatLabel(date),
      cost: Math.round(cost * 100) / 100,
    }));

  const dailyCostStack = Array.from(stackMap.entries())
    .toSorted(([a], [b]) => a.localeCompare(b))
    .map(([date, s]) => {
      const round = (n: number) => Math.round(n * 100) / 100;
      const input = round(s.input);
      const output = round(s.output);
      const cacheRead = round(s.cacheRead);
      const cacheWrite = round(s.cacheWrite);
      return {
        date,
        label: formatLabel(date),
        input,
        output,
        cacheRead,
        cacheWrite,
        // Rounded components, not round(sum) — the tooltip's Total is the sum
        // of the segments it draws, so totalling the rounded parts is what
        // keeps the footer agreeing with the bars it sits under.
        total: round(input + output + cacheRead + cacheWrite),
        costStatus: s.completeness.status,
      };
    });

  const modelDist = [...modelMap.entries()]
    .map(([model, data]) => ({ model, ...data }))
    .sort((a, b) => b.tokens - a.tokens);

  return { dailyTokens, dailyCost, dailyCostStack, modelDist };
}

// Fold daily-grain rows into ISO calendar weeks (Mon–Sun). Reuses the same
// 180-day cache the daily aggregation reads from — no extra request. The
// latest week is flagged `partial` when today (in the runtime's tz) is
// before Sunday, so the chart can render the in-progress bar at half
// opacity instead of letting the user misread "this week" as a dip.
//
// `weekCount` pins the output to exactly that many trailing calendar weeks
// ending at the week that contains today (in `tz`). Buckets are pre-zeroed,
// so sparse data — including weeks with no usage — renders as empty bars
// rather than disappearing. Rows whose week falls outside the window are
// dropped; without this guard `.slice(-weekCount)` on a sparse 180-day
// aggregate would surface old populated weeks instead of the empty
// in-range buckets the user asked for (MUL-2382 weekly window scoping).
// Accepts any row carrying `date` + token counts + the model needed for
// pricing. Both `RuntimeUsage` (runtime detail) and `DashboardUsageDaily`
// (workspace dashboard) match this shape — there's no behavioural difference,
// just slightly different surrounding fields neither aggregator cares about.
type WeeklyAggregable = Priceable & { date: string };

export function aggregateByWeek(
  usage: readonly WeeklyAggregable[],
  tz: string,
  weekCount: number,
  // The first day the plan lets the dashboard read (MUL-9490); the leftmost
  // week it cuts into is marked partial.
  earliestDay: string | null = null,
): {
  weeklyTokens: WeeklyTokenData[];
  weeklyCostStack: WeeklyCostStackData[];
} {
  const count = Math.max(1, Math.floor(weekCount));
  const today = todayIso(tz);
  const currentWeekStart = weekStartIso(today);
  const firstWeekStart = addDaysIso(currentWeekStart, -(count - 1) * 7);

  type TokenAgg = Omit<WeeklyTokenData, "label" | "rangeLabel" | "partial" | "daysCovered" | "weekEnd">;
  const tokenMap = new Map<string, TokenAgg>();
  const stackMap = new Map<
    string,
    {
      input: number;
      output: number;
      cacheRead: number;
      cacheWrite: number;
      completeness: CostCompleteness;
    }
  >();

  // Pre-seed every trailing calendar week in the window so sparse / empty
  // weeks still render as zero bars instead of being dropped.
  for (let i = 0; i < count; i++) {
    const wkStart = addDaysIso(firstWeekStart, i * 7);
    tokenMap.set(wkStart, {
      weekStart: wkStart,
      input: 0,
      output: 0,
      cacheRead: 0,
      cacheWrite: 0,
    });
    stackMap.set(wkStart, {
      input: 0,
      output: 0,
      cacheRead: 0,
      cacheWrite: 0,
      completeness: COMPLETE_COST_COMPLETENESS,
    });
  }

  for (const u of usage) {
    // Days before the plan's range never count, even when a response from a
    // replica still on the old policy includes them.
    if (earliestDay && u.date < earliestDay) continue;
    const wkStart = weekStartIso(u.date);
    if (wkStart < firstWeekStart || wkStart > currentWeekStart) continue;
    const tokens = tokenMap.get(wkStart);
    if (!tokens) continue;
    tokens.input += u.input_tokens;
    tokens.output += u.output_tokens;
    tokens.cacheRead += u.cache_read_tokens;
    tokens.cacheWrite += u.cache_write_tokens;

    const breakdown = estimateCostBreakdown(u);
    const stack = stackMap.get(wkStart);
    if (!stack) continue;
    stack.input += breakdown.input;
    stack.output += breakdown.output;
    stack.cacheRead += breakdown.cacheRead;
    stack.cacheWrite += breakdown.cacheWrite;
    stack.completeness = mergeCostCompleteness([
      stack.completeness,
      inspectRowCostStatus(u),
    ]);
  }

  const decorate = (weekStart: string) => {
    const weekEnd = addDaysIso(weekStart, 6);
    // Inclusive count of the week's days that have elapsed and that the plan
    // covers: 7 for a closed week, fewer for the current week or the leftmost
    // week a history limit cuts into.
    const from = earliestDay && earliestDay > weekStart ? earliestDay : weekStart;
    const to = today < weekEnd ? today : weekEnd;
    const daysCovered = Math.min(7, Math.max(1, diffDaysIso(from, to) + 1));
    return {
      weekStart,
      weekEnd,
      label: formatShortDate(weekStart),
      rangeLabel: `${formatShortDate(weekStart)} – ${formatShortDate(weekEnd)}`,
      partial: daysCovered < 7,
      daysCovered,
    };
  };

  const weeklyTokens: WeeklyTokenData[] = Array.from(tokenMap.values())
    .toSorted((a, b) => a.weekStart.localeCompare(b.weekStart))
    .map((t) => ({ ...t, ...decorate(t.weekStart) }));

  const weeklyCostStack: WeeklyCostStackData[] = Array.from(stackMap.entries())
    .toSorted(([a], [b]) => a.localeCompare(b))
    .map(([weekStart, s]) => {
      const round = (n: number) => Math.round(n * 100) / 100;
      const input = round(s.input);
      const output = round(s.output);
      const cacheRead = round(s.cacheRead);
      const cacheWrite = round(s.cacheWrite);
      return {
        ...decorate(weekStart),
        input,
        output,
        cacheRead,
        cacheWrite,
        total: round(input + output + cacheRead + cacheWrite),
        costStatus: s.completeness.status,
      };
    });

  return { weeklyTokens, weeklyCostStack };
}

// Slice a daily-grain usage series into the user's selected window AND the
// immediately prior window of equal length. "Today" is read in the runtime's
// timezone so the cutoff lands on the same calendar boundary the backend
// used when bucketing rows — without this the browser/runtime tz gap could
// shift the boundary by a day at the edges (#MUL-2382 sliceWindow tz bug).
export function sliceWindow(
  usage: readonly RuntimeUsage[],
  days: number,
  tz: string,
): { filtered: RuntimeUsage[]; prevFiltered: RuntimeUsage[] } {
  // `days` calendar days including today. The backend's `days=N` series
  // starts one day earlier on purpose, so the cutoff must not be today - N.
  const today = todayIso(tz);
  const isoCurrent = addDaysIso(today, -(days - 1));
  const isoPrev = addDaysIso(today, -(days * 2 - 1));
  return {
    filtered: usage.filter((u) => u.date >= isoCurrent),
    prevFiltered: usage.filter(
      (u) => u.date >= isoPrev && u.date < isoCurrent,
    ),
  };
}

function diffDaysIso(from: string, to: string): number {
  const [y1, m1, d1] = from.split("-").map(Number);
  const [y2, m2, d2] = to.split("-").map(Number);
  const a = Date.UTC(y1 ?? 1970, (m1 ?? 1) - 1, d1 ?? 1);
  const b = Date.UTC(y2 ?? 1970, (m2 ?? 1) - 1, d2 ?? 1);
  return Math.round((b - a) / 86_400_000);
}

// Calendar helpers — all date math runs on YYYY-MM-DD strings in the
// runtime's IANA timezone. The backend already groups daily usage by
// `start-of-day in runtime tz`, so we keep the entire frontend aggregation
// on the same axis (Daily / Weekly) to avoid one-day drift when the browser
// and runtime sit in different time zones.

// Today's calendar date (YYYY-MM-DD) in the given IANA timezone. `en-CA`
// gives ISO-shaped output without us having to assemble Intl parts by hand.
export function todayIso(tz: string): string {
  return new Intl.DateTimeFormat("en-CA", {
    timeZone: tz,
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  }).format(new Date());
}

// Pure date arithmetic on a YYYY-MM-DD string. Uses UTC under the hood so
// DST transitions never shift the result by an hour and round to a
// neighbouring day.
export function addDaysIso(iso: string, days: number): string {
  const [y, m, d] = iso.split("-").map(Number);
  const dt = new Date(Date.UTC(y ?? 1970, (m ?? 1) - 1, d ?? 1));
  dt.setUTCDate(dt.getUTCDate() + days);
  return dt.toISOString().slice(0, 10);
}

// Monday-of-week as YYYY-MM-DD. ISO 8601 week-start, matching the heatmap
// and the team's day-to-day "this week" mental model. Pure string math —
// no `new Date()` reads — so it's stable under any host timezone.
export function weekStartIso(iso: string): string {
  const [y, m, d] = iso.split("-").map(Number);
  const dt = new Date(Date.UTC(y ?? 1970, (m ?? 1) - 1, d ?? 1));
  const day = dt.getUTCDay(); // 0 = Sun, 1 = Mon, ..., 6 = Sat
  const offset = (day + 6) % 7; // distance back to Monday
  dt.setUTCDate(dt.getUTCDate() - offset);
  return dt.toISOString().slice(0, 10);
}

// "May 12" — short, locale-aware month/day for a YYYY-MM-DD string. Parsing
// via UTC keeps the displayed day stable regardless of the browser's tz.
export function formatShortDate(iso: string): string {
  const [y, m, d] = iso.split("-").map(Number);
  const dt = new Date(Date.UTC(y ?? 1970, (m ?? 1) - 1, d ?? 1));
  return dt.toLocaleString("en", {
    month: "short",
    day: "numeric",
    timeZone: "UTC",
  });
}

// Cost-by-X aggregations
//
// All three "Cost by …" tabs share the same shape: a sorted list of rows
// where each row carries a key (agent name, model name, or hour-of-day),
// total tokens and total cost. The chart / list components are oblivious
// to which axis they're rendering — they just see {key, tokens, cost}.

export interface CostByKey {
  key: string;
  tokens: number;
  cost: number;
  costStatus?: CostStatus;
  taskCount: number;
}

// Per-(agent, model) rows → per-agent totals. Cost is summed across all
// models for that agent, then the list is sorted by cost desc so the
// heaviest-spending agent appears first.
export function aggregateCostByAgent(rows: RuntimeUsageByAgent[]): CostByKey[] {
  const map = new Map<
    string,
    { entry: CostByKey; completeness: CostCompleteness }
  >();
  for (const r of rows) {
    const existing = map.get(r.agent_id) ?? {
      entry: {
        key: r.agent_id,
        tokens: 0,
        cost: 0,
        costStatus: "complete" as CostStatus,
        taskCount: 0,
      },
      completeness: COMPLETE_COST_COMPLETENESS,
    };
    existing.entry.tokens +=
      r.input_tokens + r.output_tokens + r.cache_read_tokens + r.cache_write_tokens;
    existing.entry.cost += estimateCost(r);
    existing.entry.taskCount += r.task_count;
    existing.completeness = mergeCostCompleteness([
      existing.completeness,
      inspectRowCostStatus(r),
    ]);
    existing.entry.costStatus = existing.completeness.status;
    map.set(r.agent_id, existing);
  }
  return Array.from(map.values(), (v) => v.entry).toSorted((a, b) => b.cost - a.cost);
}

// Per-(date, model) rows → per-model totals (the "By model" tab reuses the
// daily-grain data we already cache, so no extra request is needed).
export function aggregateCostByModel(rows: RuntimeUsage[]): CostByKey[] {
  const map = new Map<
    string,
    { entry: CostByKey; completeness: CostCompleteness }
  >();
  for (const r of rows) {
    const key = modelGroupingKey(r.model, r.provider);
    const existing = map.get(key) ?? {
      entry: {
        key,
        tokens: 0,
        cost: 0,
        costStatus: "complete" as CostStatus,
        taskCount: 0,
      },
      completeness: COMPLETE_COST_COMPLETENESS,
    };
    existing.entry.tokens +=
      r.input_tokens + r.output_tokens + r.cache_read_tokens + r.cache_write_tokens;
    existing.entry.cost += estimateCost(r);
    existing.completeness = mergeCostCompleteness([
      existing.completeness,
      inspectRowCostStatus(r),
    ]);
    existing.entry.costStatus = existing.completeness.status;
    map.set(key, existing);
  }
  return Array.from(map.values(), (v) => v.entry).toSorted((a, b) => b.cost - a.cost);
}

// Sum of estimated cost over the trailing window
//   [today − offsetDays − daysBack, today − offsetDays).
// `offsetDays = 0, daysBack = 7` → last 7 days.
// `offsetDays = 7, daysBack = 7` → the 7 days *before* the last 7 (the
// "previous" window for the runtime-list ↑/↓ delta).
//
// "Today" is read in `tz` (the viewer's timezone) so the cutoff lands on
// the same calendar boundary the backend used when bucketing rows — the
// rows arrive bucketed in the viewer's tz, so slicing them with the JS
// engine's local tz would shift the window by a day at the edges.
//
// Walks the same daily-grain `RuntimeUsage` rows that `aggregateByDate` uses,
// so the runtime-list cost stays consistent with the runtime-detail KPIs
// (and crucially, hits the same TanStack Query cache key).
export function computeCostInWindow(
  rows: readonly RuntimeUsage[],
  daysBack: number,
  tz: string,
  offsetDays: number = 0,
): number {
  const today = todayIso(tz);
  const isoEnd = addDaysIso(today, -offsetDays);
  const isoStart = addDaysIso(today, -offsetDays - daysBack);
  let total = 0;
  for (const r of rows) {
    if (r.date >= isoStart && r.date < isoEnd) total += estimateCost(r);
  }
  return total;
}

export function computeWindowCostCompleteness(
  rows: readonly RuntimeUsage[],
  daysBack: number,
  tz: string,
  offsetDays: number = 0,
): CostCompleteness {
  const today = todayIso(tz);
  const isoEnd = addDaysIso(today, -offsetDays);
  const isoStart = addDaysIso(today, -offsetDays - daysBack);
  const inWindow = rows.filter((r) => r.date >= isoStart && r.date < isoEnd);
  return inspectRowsCostStatus(inWindow);
}

export function pctChange(current: number, previous: number): number | null {
  if (previous <= 0) return null;
  return Math.round(((current - previous) / previous) * 100);
}
