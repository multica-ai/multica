// Which runtime brief an agent's issue runs get, held under `runtime_brief` in
// the agent's free-form `runtime_config`. The daemon reads the same key in
// `server/internal/daemon/runtime_brief_mode.go` — keep both sides in step.
const RUNTIME_BRIEF_KEY = "runtime_brief";
const RUNTIME_BRIEF_MINIMAL = "minimal";

function asRecord(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {};
}

export function hasMinimalRuntimeBrief(runtimeConfig: unknown): boolean {
  return asRecord(runtimeConfig)[RUNTIME_BRIEF_KEY] === RUNTIME_BRIEF_MINIMAL;
}

// The `runtime_config` to save for the choice. The server replaces the whole
// object, so every other key is carried over; the full brief is the absence of
// the key.
export function withMinimalRuntimeBrief(
  runtimeConfig: unknown,
  minimal: boolean,
): Record<string, unknown> {
  const { [RUNTIME_BRIEF_KEY]: _previous, ...rest } = asRecord(runtimeConfig);
  return minimal ? { ...rest, [RUNTIME_BRIEF_KEY]: RUNTIME_BRIEF_MINIMAL } : rest;
}
