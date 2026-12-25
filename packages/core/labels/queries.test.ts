// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import { issueDetailOptions } from "../issues/queries";
import type { Issue, IssueLabelsResponse, Label } from "../types";
import { issueLabelsOptions, labelKeys } from "./queries";

const WS_ID = "ws-1";
const KEY = labelKeys.byIssue(WS_ID, "issue-1");
const older = { id: "label-a", name: "Older" } as Label;
const newer = { id: "label-b", name: "Newer" } as Label;

function setup(issue: Partial<Issue>) {
  const listLabelsForIssue = vi.fn();
  setApiInstance({
    getIssue: vi.fn().mockResolvedValue({ id: "issue-1", identifier: "MUL-1", ...issue }),
    listLabelsForIssue,
  } as unknown as ApiClient);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  return { qc, listLabelsForIssue };
}

describe("issue labels from the issue detail", () => {
  it("answers the labels query without a request, under the UUID even when fetched by identifier", async () => {
    const { qc, listLabelsForIssue } = setup({ labels: [newer], revision: 4 });

    await qc.fetchQuery(issueDetailOptions(WS_ID, "MUL-1"));

    expect(qc.getQueryData(KEY)).toEqual({ labels: [newer], issue_revision: 4 });
    const observer = new QueryObserver(qc, issueLabelsOptions(WS_ID, "issue-1"));
    const unsubscribe = observer.subscribe(() => {});
    expect(observer.getCurrentResult().data).toEqual([newer]);
    expect(listLabelsForIssue).not.toHaveBeenCalled();
    unsubscribe();
  });

  it("replaces an older label snapshot", async () => {
    const { qc } = setup({ labels: [newer], revision: 4 });
    qc.setQueryData<IssueLabelsResponse>(KEY, { labels: [older], issue_revision: 3 });

    await qc.fetchQuery(issueDetailOptions(WS_ID, "issue-1"));

    expect(qc.getQueryData(KEY)).toEqual({ labels: [newer], issue_revision: 4 });
  });

  it.each([
    ["older", 3],
    ["equally new", 4],
    ["unversioned", undefined],
  ])("keeps the label snapshot and its stale mark when the detail is %s", async (_case, revision) => {
    const { qc } = setup({ labels: [older], revision });
    qc.setQueryData<IssueLabelsResponse>(KEY, { labels: [newer], issue_revision: 4 });
    await qc.invalidateQueries({ queryKey: KEY });

    await qc.fetchQuery(issueDetailOptions(WS_ID, "issue-1"));

    expect(qc.getQueryData(KEY)).toEqual({ labels: [newer], issue_revision: 4 });
    expect(qc.getQueryState(KEY)?.isInvalidated).toBe(true);
  });

  it("leaves the labels query to its own request when a server omits them", async () => {
    const { qc } = setup({ revision: 4 });

    await qc.fetchQuery(issueDetailOptions(WS_ID, "issue-1"));

    expect(qc.getQueryData(KEY)).toBeUndefined();
  });
});
