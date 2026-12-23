// OpenClaw-specific `runtime_config` schema (issue #3260).
//
// Stored under `agent.runtime_config` as freeform JSONB; only meaningful for
// agents whose runtime provider is openclaw. The daemon decodes the same
// schema in `server/internal/daemon/openclaw_runtime_config.go` — keep both
// sides in lockstep when changing field names.

import type { AgentSessionPolicy } from "./session-policy";

export type OpenclawRoutingMode = "local" | "gateway";

export interface OpenclawGatewayPin {
  host?: string;
  port?: number;
  token?: string;
  tls?: boolean;
}

export interface OpenclawRuntimeConfig {
  mode?: OpenclawRoutingMode;
  gateway?: OpenclawGatewayPin;
  // Persistent agent-level model override. `agent.model` selects the OpenClaw
  // identity; this setting selects the underlying LLM for all runs claimed
  // until it is changed or cleared. Each claim receives the current value.
  modelOverride?: string;
  // Shared across providers. Parsed here so saving the OpenClaw tab never
  // drops a session_policy configured through the API or CLI.
  sessionPolicy?: AgentSessionPolicy;
}

// Sentinel the API substitutes for a non-empty `gateway.token` on every read.
// When the form re-submits the same sentinel, the backend's matching
// preserve hook restores the persisted token instead of overwriting it.
// Mirrors `runtimeConfigGatewayTokenMask` in server/internal/handler/agent.go.
export const OPENCLAW_GATEWAY_TOKEN_MASK = "***";

// Parse an arbitrary runtime_config payload into the typed schema. Unknown
// keys are dropped, malformed payloads collapse to an empty object. The form
// never throws on bad input — invalid configs simply render as defaults so
// the user can correct them without a JSON parse error blocking the UI.
export function parseOpenclawRuntimeConfig(
  raw: unknown,
): OpenclawRuntimeConfig {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return {};
  const root = raw as Record<string, unknown>;
  const out: OpenclawRuntimeConfig = {};
  if (root.mode === "local" || root.mode === "gateway") {
    out.mode = root.mode;
  }
  if (typeof root.model_override === "string" && root.model_override.trim() !== "") {
    out.modelOverride = root.model_override.trim();
  }
  if (
    root.session_policy === "auto" ||
    root.session_policy === "fresh" ||
    root.session_policy === "resume"
  ) {
    out.sessionPolicy = root.session_policy;
  }
  if (root.gateway && typeof root.gateway === "object" && !Array.isArray(root.gateway)) {
    const gw = root.gateway as Record<string, unknown>;
    const pin: OpenclawGatewayPin = {};
    if (typeof gw.host === "string" && gw.host !== "") pin.host = gw.host;
    if (typeof gw.port === "number" && Number.isFinite(gw.port) && gw.port > 0) pin.port = gw.port;
    if (typeof gw.token === "string" && gw.token !== "") pin.token = gw.token;
    if (typeof gw.tls === "boolean") pin.tls = gw.tls;
    if (Object.keys(pin).length > 0) out.gateway = pin;
  }
  return out;
}

// Render the typed form state back into the wire shape the API accepts.
// Empty gateway sub-objects collapse to `undefined` so the wire payload
// only carries fields the user actually populated — partial pins (host+port
// only, etc.) work as documented.
export function serializeOpenclawRuntimeConfig(
  cfg: OpenclawRuntimeConfig,
): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  if (cfg.mode) out.mode = cfg.mode;
  if (cfg.modelOverride) out.model_override = cfg.modelOverride;
  if (cfg.sessionPolicy) out.session_policy = cfg.sessionPolicy;
  if (cfg.gateway) {
    const gw: Record<string, unknown> = {};
    if (cfg.gateway.host) gw.host = cfg.gateway.host;
    if (cfg.gateway.port) gw.port = cfg.gateway.port;
    if (cfg.gateway.tls) gw.tls = true;
    // The mask sentinel is the explicit "keep persisted token" signal for
    // the API. Omitting the field means "clear/no token" for partial
    // gateway pins, so the sentinel must survive serialization.
    if (cfg.gateway.token) {
      gw.token = cfg.gateway.token;
    }
    if (Object.keys(gw).length > 0) out.gateway = gw;
  }
  return out;
}

// Stable shallow equality across two parsed configs, used by the form's
// dirty detector. Treats absent gateway block and an empty gateway block as
// identical so toggling between local/gateway without filling endpoint
// fields doesn't surface a spurious "unsaved changes" notice.
export function openclawRuntimeConfigEquals(
  a: OpenclawRuntimeConfig,
  b: OpenclawRuntimeConfig,
): boolean {
  if ((a.mode ?? "local") !== (b.mode ?? "local")) return false;
  if ((a.modelOverride ?? "") !== (b.modelOverride ?? "")) return false;
  if ((a.sessionPolicy ?? "auto") !== (b.sessionPolicy ?? "auto")) return false;
  const aGw = a.gateway ?? {};
  const bGw = b.gateway ?? {};
  if ((aGw.host ?? "") !== (bGw.host ?? "")) return false;
  if ((aGw.port ?? 0) !== (bGw.port ?? 0)) return false;
  if ((aGw.token ?? "") !== (bGw.token ?? "")) return false;
  if (Boolean(aGw.tls) !== Boolean(bGw.tls)) return false;
  return true;
}
