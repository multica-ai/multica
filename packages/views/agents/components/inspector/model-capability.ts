import type { RuntimeModel, RuntimeModelThinkingLevel } from "@multica/core/types";

// Claude Code appends a context-window modifier to some runtime-native model
// IDs (for example, claude-opus-5[1m]). Restrict inheritance to a numeric
// context size so arbitrary bracketed variants remain fail-closed.
const CLAUDE_CONTEXT_WINDOW_TAG = /\[[1-9]\d*[km]\]$/;

// Antigravity legacy persisted models may carry a trailing effort suffix
// (for example, gemini-4-neon-high) while modern discovery groups variants
// under their base model ID (gemini-4-neon) with per-model supported_levels.
const ANTIGRAVITY_EFFORT_SUFFIX = /^(.+)-(none|low|medium|high|xhigh|max)$/;

export function parseAntigravityEffortVariant(
  model: string,
): { baseId: string; level: string } | null {
  const match = ANTIGRAVITY_EFFORT_SUFFIX.exec(model);
  if (!match) return null;
  return { baseId: match[1]!, level: match[2]! };
}

export function modelIdForCapabilityLookup(
  provider: string,
  model: string,
): string {
  return provider === "claude"
    ? model.replace(CLAUDE_CONTEXT_WINDOW_TAG, "")
    : model;
}

/**
 * Resolves the catalog entry used for capability display and cleanup. The raw
 * model remains the value persisted and sent to the runtime; only this lookup
 * identity is normalized.
 */
export function findModelCapabilityEntry(
  models: readonly RuntimeModel[],
  model: string,
  provider: string,
): RuntimeModel | undefined {
  if (!model) return undefined;
  if (provider === "antigravity") {
    // Prefer an exact catalog ID match first (base models, single-variant
    // models, and legacy ungrouped catalogs). Only when no exact entry exists,
    // allow a legacy effort-suffixed slug to map onto its grouped base entry
    // AND require the catalog to advertise that exact suffix in supported_levels
    // so invalid slugs like gemini-3.1-pro-xhigh stay fail-closed (mirrors
    // antigravityModelError and CheckThinkingLevelWith).
    const exact = models.find((entry) => entry.id === model);
    if (exact) return exact;
    const variant = parseAntigravityEffortVariant(model);
    if (!variant) return undefined;
    return models.find(
      (entry) =>
        entry.id === variant.baseId &&
        entry.thinking?.supported_levels.some((l) => l.value === variant.level),
    );
  }
  const lookupId = modelIdForCapabilityLookup(provider, model);
  // Normalize the catalog side too. Claude discovery reports what the CLI
  // would really run, tag included (`claude-opus-5[1m]`), so comparing a
  // stripped query against raw catalog ids would miss the entry for the very
  // model the user just picked — and hiding a model's own effort picker is how
  // that failure would show up (MUL-6961). Mirrors the daemon's lookup in
  // ValidateThinkingLevelWith.
  return models.find(
    (entry) => modelIdForCapabilityLookup(provider, entry.id) === lookupId,
  );
}

/**
 * Returns the built-in effort level encoded in a legacy Antigravity model ID
 * (e.g. `gemini-4-neon-high` -> `{ value: "high", label: "High" }`) only when
 * the catalog entry resolved by `findModelCapabilityEntry` confirms that suffix
 * is a supported level of its grouped base model.
 */
export function antigravityInheritedThinkingLevel(
  entry: RuntimeModel | undefined,
  model: string,
  provider: string,
): RuntimeModelThinkingLevel | undefined {
  if (provider !== "antigravity" || !entry || entry.id === model) {
    return undefined;
  }
  const variant = parseAntigravityEffortVariant(model);
  if (!variant || variant.baseId !== entry.id) return undefined;
  return entry.thinking?.supported_levels.find((l) => l.value === variant.level);
}

/**
 * Providers whose protocol refuses a reasoning-capable model selection that
 * carries no level: zcode's session/create answers -32603 "Reasoning level is
 * required" (verified against the 0.16.9 binary), so the empty
 * "no override / follow CLI config" thinking_level is not a launchable state
 * there. The UI must persist an explicit level — the catalog's
 * `default_level` stands in until the user picks one.
 */
export function thinkingLevelRequiredForProvider(provider: string): boolean {
  return provider === "zcode";
}
