import type { OnboardingStep } from "./types";

/**
 * Canonical persisted onboarding order for progress and navigation.
 * Welcome is an unpersisted introduction; source attribution is collected later.
 * About-you combines personalization questions. Runtime is the final form step;
 * its connected path creates an ordinary starter agent and opens a blank chat.
 */
export const ONBOARDING_STEP_ORDER: readonly OnboardingStep[] = [
  "about_you",
  "workspace",
  "runtime",
] as const;
