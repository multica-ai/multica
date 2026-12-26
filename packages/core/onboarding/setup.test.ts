// @vitest-environment node
import { describe, expect, it } from "vitest";
import { hasIntroducedThemselves, passedRuntimeIds, resumeStep, trialProblem } from "./setup";

describe("setup", () => {
  it("resumes at the first thing that is missing", () => {
    const facts = { hasWorkspace: true, introduced: true, hasPassedRuntime: true, hasTeammate: true };
    expect(resumeStep(facts)).toBe("apps");
    expect(resumeStep({ ...facts, hasTeammate: false })).toBe("teammate");
    expect(resumeStep({ ...facts, hasTeammate: false, hasPassedRuntime: false })).toBe("runtime");
    expect(resumeStep({ ...facts, introduced: false })).toBe("about_you");
    expect(resumeStep({ ...facts, hasWorkspace: false })).toBe("workspace");
    // A teammate already works here, so its computer being off does not send anyone back.
    expect(resumeStep({ ...facts, hasPassedRuntime: false })).toBe("apps");
  });

  it("counts a runtime only while it is online and its last trial passed", () => {
    const trial = (runtime_id: string, status: "passed" | "failed" | "running") => ({ runtime_id, task_id: "", status });
    expect(
      passedRuntimeIds(
        [{ id: "a", status: "online" }, { id: "b", status: "offline" }, { id: "c", status: "online" }, { id: "d", status: "online" }],
        [trial("a", "passed"), trial("b", "passed"), trial("c", "failed"), trial("d", "running")],
      ),
    ).toEqual(["a"]);
  });

  it("reads a skipped role as answered", () => {
    expect(hasIntroducedThemselves({ onboarding_questionnaire: {} })).toBe(false);
    expect(hasIntroducedThemselves({ onboarding_questionnaire: { role: null, role_skipped: true } })).toBe(true);
    expect(hasIntroducedThemselves({ onboarding_questionnaire: { role: "engineer" } })).toBe(true);
  });

  it("maps failure reasons, and an unknown one to no claim", () => {
    expect(trialProblem("agent_error.provider_auth_or_access")).toBe("sign_in");
    expect(trialProblem("something_new")).toBe("unknown");
    expect(trialProblem(undefined)).toBe("unknown");
  });
});
