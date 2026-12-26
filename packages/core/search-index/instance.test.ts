// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";

const local = vi.hoisted(() => ({ searchIssues: vi.fn(), searchIssuesLite: vi.fn() }));
const remote = vi.hoisted(() => ({ searchIssues: vi.fn() }));
vi.mock("../api", () => ({ api: remote }));
vi.mock("./client", () => ({
  LocalSearchIndexClient: function LocalSearchIndexClient() {
    return local;
  },
  startSearchIndexWorker: () => null,
}));

import { searchIssues, searchIssuesLite } from "./instance";

beforeEach(() => {
  vi.clearAllMocks();
  local.searchIssues.mockResolvedValue(null);
  local.searchIssuesLite.mockResolvedValue(null);
  remote.searchIssues.mockResolvedValue({ issues: [], comments_incomplete: true });
});

describe("server fallback when comments cannot be searched in time", () => {
  it("leaves accepting partial results to the caller, which has to report them", async () => {
    await searchIssues({ q: "login" });
    expect(remote.searchIssues).toHaveBeenLastCalledWith({ q: "login" });
    await expect(searchIssues({ q: "login", allow_partial: true })).resolves.toMatchObject({
      comments_incomplete: true,
    });
    expect(remote.searchIssues).toHaveBeenLastCalledWith({ q: "login", allow_partial: true });
  });

  it("always accepts them for title pickers", async () => {
    await expect(searchIssuesLite({ q: "login" })).resolves.toEqual({ issues: [] });
    expect(remote.searchIssues).toHaveBeenCalledWith({ q: "login", allow_partial: true });
  });
});
