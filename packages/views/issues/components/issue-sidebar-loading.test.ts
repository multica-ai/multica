// @vitest-environment node
import { describe, expect, it } from "vitest";
import { awaitingFirstAnswer } from "./issue-sidebar-loading";

describe("awaitingFirstAnswer", () => {
  it.each([
    ["a first request on its way", { isPending: true, fetchStatus: "fetching", failureCount: 0 }, true],
    ["a first request that already failed once", { isPending: true, fetchStatus: "fetching", failureCount: 1 }, false],
    ["a request held back while offline", { isPending: true, fetchStatus: "paused", failureCount: 0 }, false],
    ["a query that is switched off", { isPending: true, fetchStatus: "idle", failureCount: 0 }, false],
    ["a refresh of data already shown", { isPending: false, fetchStatus: "fetching", failureCount: 0 }, false],
  ] as const)("%s", (_name, query, awaiting) => {
    expect(awaitingFirstAnswer(query)).toBe(awaiting);
  });
});
