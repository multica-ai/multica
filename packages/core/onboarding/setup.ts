import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";
import { projectKeys } from "../projects/queries";
import { runtimeKeys } from "../runtimes/queries";
import type { AgentRuntime, RuntimeTrial, User } from "../types";

/**
 * The setup flow of a new workspace (MUL-11767). It runs before the app has
 * navigated to that workspace, so every read names the workspace by slug.
 */
export const setupKeys = {
  trials: (wsId: string) => [...runtimeKeys.all(wsId), "trials"] as const,
  guidedProject: (wsId: string) => [...projectKeys.all(wsId), "guided"] as const,
};

/** Polled only while a trial runs: nothing is pushed when it ends. */
export function runtimeTrialsOptions(wsId: string, wsSlug?: string) {
  return queryOptions({
    queryKey: setupKeys.trials(wsId),
    queryFn: () => api.listRuntimeTrials(wsSlug),
    refetchInterval: (query) =>
      query.state.data?.some((trial) => trial.status === "running") ? 1000 : false,
  });
}

export function guidedProjectOptions(wsId: string, wsSlug?: string) {
  return queryOptions({
    queryKey: setupKeys.guidedProject(wsId),
    queryFn: () => api.getGuidedProject(wsSlug),
  });
}

/** Why a trial failed, reduced to what the person can do about it. */
export type TrialProblem = "sign_in" | "quota" | "network" | "outdated" | "missing" | "unknown";

export function trialProblem(reason: string | undefined): TrialProblem {
  switch (reason) {
    case "agent_error.provider_auth_or_access":
    case "agent_error.missing_config":
      return "sign_in";
    case "agent_error.provider_quota_limit":
    case "agent_error.provider_capacity_or_rate_limit":
      return "quota";
    case "agent_error.provider_network":
    case "agent_error.provider_server_error":
      return "network";
    case "agent_error.runtime_version_unsupported":
      return "outdated";
    case "agent_error.runtime_missing_executable":
      return "missing";
    default:
      return "unknown";
  }
}

export type SetupStep = "workspace" | "about_you" | "runtime" | "teammate" | "apps";

export const SETUP_STEPS: readonly SetupStep[] = ["workspace", "about_you", "runtime", "teammate", "apps"];

/** Whether the person has been past "what should we call you", role or not. */
export function hasIntroducedThemselves(user: Pick<User, "onboarding_questionnaire">): boolean {
  const { role, role_skipped } = user.onboarding_questionnaire;
  return (typeof role === "string" && role !== "") || role_skipped === true;
}

export function passedRuntimeIds(
  runtimes: readonly Pick<AgentRuntime, "id" | "status">[],
  trials: readonly RuntimeTrial[],
): string[] {
  const passed = new Set(trials.filter((t) => t.status === "passed").map((t) => t.runtime_id));
  return runtimes.filter((rt) => rt.status === "online" && passed.has(rt.id)).map((rt) => rt.id);
}

/**
 * Where setup continues, read from what already exists rather than from a
 * saved position, so it is the same place on the web, on the desktop and
 * after a reload.
 */
export function resumeStep(facts: {
  hasWorkspace: boolean;
  introduced: boolean;
  hasPassedRuntime: boolean;
  hasTeammate: boolean;
}): SetupStep {
  if (!facts.hasWorkspace) return "workspace";
  if (!facts.introduced) return "about_you";
  if (facts.hasTeammate) return "apps";
  return facts.hasPassedRuntime ? "teammate" : "runtime";
}
