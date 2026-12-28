import { describe, expect, it } from "vitest";
import {
  MULTICA_V1_FLAG,
  NEW_PROJECT_FLAG,
  isProjectWorkbenchEnabled,
} from "./keys";

describe("isProjectWorkbenchEnabled", () => {
  const cases: Array<{
    name: string;
    workspace: { feature_flags?: Record<string, boolean> | null } | null | undefined;
    expected: boolean;
  }> = [
    { name: "undefined workspace", workspace: undefined, expected: false },
    { name: "null workspace", workspace: null, expected: false },
    { name: "missing feature_flags", workspace: {}, expected: false },
    {
      name: "both flags off",
      workspace: { feature_flags: { [NEW_PROJECT_FLAG]: false, [MULTICA_V1_FLAG]: false } },
      expected: false,
    },
    {
      name: "new_project on, multica_v1 off",
      workspace: { feature_flags: { [NEW_PROJECT_FLAG]: true, [MULTICA_V1_FLAG]: false } },
      expected: true,
    },
    {
      name: "new_project off, multica_v1 on",
      workspace: { feature_flags: { [NEW_PROJECT_FLAG]: false, [MULTICA_V1_FLAG]: true } },
      expected: true,
    },
    {
      name: "new_project absent, multica_v1 on",
      workspace: { feature_flags: { [MULTICA_V1_FLAG]: true } },
      expected: true,
    },
    {
      name: "both flags on",
      workspace: { feature_flags: { [NEW_PROJECT_FLAG]: true, [MULTICA_V1_FLAG]: true } },
      expected: true,
    },
  ];

  it.each(cases)("$name -> $expected", ({ workspace, expected }) => {
    expect(isProjectWorkbenchEnabled(workspace)).toBe(expected);
  });
});
