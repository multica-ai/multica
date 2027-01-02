import { describe, expect, it } from "vitest";
import {
  MULTICA_V1_FLAG,
  NEW_INBOX_FLAG,
  NEW_LAYOUT_FLAG,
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
      name: "layout and inbox alone do not enable projects",
      workspace: { feature_flags: { [NEW_LAYOUT_FLAG]: true, [NEW_INBOX_FLAG]: true } },
      expected: false,
    },
    {
      name: "server up to v0.19.1 with both flags off",
      workspace: { feature_flags: { [NEW_PROJECT_FLAG]: false, [MULTICA_V1_FLAG]: false } },
      expected: false,
    },
    {
      name: "current server, classic layout",
      workspace: { feature_flags: { [NEW_PROJECT_FLAG]: true, [MULTICA_V1_FLAG]: false } },
      expected: true,
    },
    {
      name: "server up to v0.19.1 with multica_v1 on",
      workspace: { feature_flags: { [NEW_PROJECT_FLAG]: false, [MULTICA_V1_FLAG]: true } },
      expected: true,
    },
    {
      name: "server before v0.18.0 with multica_v1 on",
      workspace: { feature_flags: { [MULTICA_V1_FLAG]: true } },
      expected: true,
    },
    {
      name: "current server, 1.0 layout",
      workspace: { feature_flags: { [NEW_PROJECT_FLAG]: true, [MULTICA_V1_FLAG]: true } },
      expected: true,
    },
  ];

  it.each(cases)("$name -> $expected", ({ workspace, expected }) => {
    expect(isProjectWorkbenchEnabled(workspace)).toBe(expected);
  });
});
