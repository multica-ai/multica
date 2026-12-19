import {
  AGENT_MAX_CONCURRENT_TASKS_MAX,
  AGENT_MAX_CONCURRENT_TASKS_MIN,
  type AgentDraft,
} from "@multica/core/agents";
import { isRuntimeUsableForUser } from "@multica/core/runtimes";
import type {
  RuntimeDevice,
  UserRuntimePreference,
} from "@multica/core/types";

export type RuntimePreferenceDraftPatch = Partial<
  Pick<
    AgentDraft,
    "model" | "thinkingLevel" | "serviceTier" | "maxConcurrentTasks"
  >
>;

/**
 * Whether a runtime from `GET /api/runtime-preferences` can be pre-selected
 * for a brand-new agent. Mirrors Step 1 availability rules (online, permitted
 * for the caller, and non-Qoder).
 */
export function isPreferredRuntimeAvailableForCreate(
  runtime: RuntimeDevice | null | undefined,
  currentUserId: string | null,
): runtime is RuntimeDevice {
  if (!runtime || runtime.provider === "qoder_cloud") return false;
  if (!isRuntimeUsableForUser(runtime, currentUserId)) return false;
  return runtime.status === "online";
}

export function resolvePreferredCreateRuntime(
  pref: UserRuntimePreference | null | undefined,
  runtimes: readonly RuntimeDevice[],
  currentUserId: string | null,
): RuntimeDevice | null {
  if (!pref?.persisted || !pref.runtime_id) return null;
  const runtime = runtimes.find((item) => item.id === pref.runtime_id) ?? null;
  return isPreferredRuntimeAvailableForCreate(runtime, currentUserId)
    ? runtime
    : null;
}

/**
 * Computes the editable field patch to seed into a fresh manual create form.
 *
 * Returns `null` when no persisted preference exists or when the preferred
 * runtime is unavailable, preserving the original create defaults. Model,
 * thinking level, and speed only ride along when Step 2 actually landed on that
 * same non-cloud runtime (and its model is still in the catalog), while
 * concurrency applies whenever valid even if the user picked another runtime
 * in Step 1.
 */
export function buildRuntimePreferenceDraftPatch(options: {
  pref: UserRuntimePreference | null | undefined;
  runtimeId: string;
  runtimes: readonly RuntimeDevice[];
  currentUserId: string | null;
}): RuntimePreferenceDraftPatch | null {
  const { pref, runtimeId, runtimes, currentUserId } = options;
  const prefRuntime = resolvePreferredCreateRuntime(
    pref,
    runtimes,
    currentUserId,
  );
  if (!pref || !prefRuntime) return null;

  const patch: RuntimePreferenceDraftPatch = {};
  if (
    Number.isInteger(pref.max_concurrent_tasks) &&
    pref.max_concurrent_tasks >= AGENT_MAX_CONCURRENT_TASKS_MIN &&
    pref.max_concurrent_tasks <= AGENT_MAX_CONCURRENT_TASKS_MAX
  ) {
    patch.maxConcurrentTasks = pref.max_concurrent_tasks;
  }

  const targetRuntime = runtimes.find((item) => item.id === runtimeId) ?? null;
  const canApplyModelSettings =
    targetRuntime !== null &&
    targetRuntime.id === prefRuntime.id &&
    prefRuntime.provider !== "qoder_cloud" &&
    pref.resolution_status !== "model_unavailable";

  if (canApplyModelSettings) {
    const model = pref.model.trim();
    const thinkingLevel = pref.thinking_level.trim();
    const serviceTier = pref.service_tier.trim();
    if (model) patch.model = model;
    if (thinkingLevel) patch.thinkingLevel = thinkingLevel;
    if (serviceTier) patch.serviceTier = serviceTier;
  }

  return Object.keys(patch).length > 0 ? patch : null;
}

/** Applies untouched preference fields onto `current` without clobbering user edits. */
export function applyRuntimePreferencePatch(
  current: AgentDraft,
  patch: RuntimePreferenceDraftPatch,
  touchedFields: ReadonlySet<keyof AgentDraft>,
): AgentDraft {
  let changed = false;
  const next: AgentDraft = { ...current };

  if (!touchedFields.has("runtimeId") && !touchedFields.has("model")) {
    if (patch.model !== undefined && next.model !== patch.model) {
      next.model = patch.model;
      changed = true;
    }
    if (
      patch.thinkingLevel !== undefined &&
      !touchedFields.has("thinkingLevel") &&
      next.thinkingLevel !== patch.thinkingLevel
    ) {
      next.thinkingLevel = patch.thinkingLevel;
      changed = true;
    }
    if (
      patch.serviceTier !== undefined &&
      !touchedFields.has("serviceTier") &&
      next.serviceTier !== patch.serviceTier
    ) {
      next.serviceTier = patch.serviceTier;
      changed = true;
    }
  }

  if (
    patch.maxConcurrentTasks !== undefined &&
    !touchedFields.has("maxConcurrentTasks") &&
    next.maxConcurrentTasks !== patch.maxConcurrentTasks
  ) {
    next.maxConcurrentTasks = patch.maxConcurrentTasks;
    changed = true;
  }

  return changed ? next : current;
}
