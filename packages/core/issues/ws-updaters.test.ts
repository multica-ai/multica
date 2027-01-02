import { beforeEach, describe, expect, it } from "vitest";
import { QueryClient } from "@tanstack/react-query";
import {
  agentActivityKeys,
  agentRunCountsKeys,
  agentTaskSnapshotKeys,
  agentTasksKeys,
} from "../agents/queries";
import {
  onIssueCreated,
  onIssueDeleted,
  onIssueLabelsChanged,
  onIssueMetadataChanged,
  onIssuePropertiesChanged,
  onIssueReactionAdded,
  onIssueReactionRemoved,
  onIssueUpdated,
  patchIssueLabels,
  patchIssueProperties,
  patchIssueReactions,
  removeReactionFromList,
} from "./ws-updaters";
import { flushCoalescedRefresh } from "../realtime/coalesced-refresh";
import { issueKeys } from "./queries";
import { NO_PROJECT_SIDEBAR_SOURCE } from "./sidebar-list";
import { labelKeys } from "../labels/queries";
import { EMPTY_INBOX_FILTERS } from "../inbox/filters";
import { archivedInboxFacetsOptions, archivedInboxPagesOptions } from "../inbox/queries";
import { projectKeys } from "../projects/queries";
import type {
  AgentActivityBucket,
  AgentRunCount,
  AgentTask,
  Attachment,
  Issue,
  IssueReaction,
  IssueLabelsResponse,
  IssueTableRowsResponse,
  IssueSubscriber,
  IssueUsageSummary,
  Label,
  ListIssuesCache,
  TimelineEntry,
} from "../types";

const WS_ID = "ws-1";
const ISSUE_ID = "issue-1";
const OTHER_ISSUE_ID = "issue-2";
const PARENT_ISSUE_ID = "parent-1";
const AGENT_ID = "agent-1";
const PROJECT_ID = "project-1";

const labelA: Label = {
  id: "label-a",
  workspace_id: WS_ID,
  name: "bug",
  color: "#ef4444",
  created_at: "2025-01-01T00:00:00Z",
  updated_at: "2025-01-01T00:00:00Z",
};

const labelB: Label = {
  id: "label-b",
  workspace_id: WS_ID,
  name: "feature",
  color: "#22c55e",
  created_at: "2025-01-01T00:00:00Z",
  updated_at: "2025-01-01T00:00:00Z",
};

const baseIssue: Issue = {
  id: ISSUE_ID,
  workspace_id: WS_ID,
  number: 1,
  identifier: "MUL-1",
  title: "Test",
  description: null,
  status: "todo",
  priority: "none",
  assignee_type: null,
  assignee_id: null,
  creator_type: "member",
  creator_id: "user-1",
  parent_issue_id: null,
  project_id: null,
  position: 0,
  stage: null,
  start_date: null,
  due_date: null,
  metadata: {},
  properties: {},
  labels: [labelA],
  created_at: "2025-01-01T00:00:00Z",
  updated_at: "2025-01-01T00:00:00Z",
};

const parentedIssue: Issue = {
  ...baseIssue,
  parent_issue_id: PARENT_ISSUE_ID,
};

const otherIssue: Issue = {
  ...baseIssue,
  id: OTHER_ISSUE_ID,
  identifier: "MUL-2",
  title: "Other",
};

function makeListCache(...issues: Issue[]): ListIssuesCache {
  return {
    byStatus: {
      unstarted: { issues, total: issues.length },
    },
  };
}

const tableRowKey = [
  ...issueKeys.tableRows(
    WS_ID,
    {
      scope: { kind: "workspace" },
      filters: {},
      sort: { field: "position", direction: "asc" },
    },
    { kind: "none" },
    null,
    false,
    null,
  ),
  "page",
  null,
] as const;

function seedTableRow(qc: QueryClient, issue = baseIssue) {
  qc.setQueryData<IssueTableRowsResponse>(tableRowKey, {
    query_fingerprint: "sha256:table",
    group_key: null,
    parent_id: null,
    total: 1,
    rows: [{ issue, direct_child_count: 0 }],
    branch_total: 1,
    next_cursor: null,
  });
}

function makeTask(issueId = ISSUE_ID): AgentTask {
  return {
    id: `task-${issueId}`,
    agent_id: AGENT_ID,
    runtime_id: "runtime-1",
    issue_id: issueId,
    status: "completed",
    priority: 0,
    dispatched_at: null,
    started_at: "2025-01-01T00:00:00Z",
    completed_at: "2025-01-01T00:01:00Z",
    result: null,
    error: null,
    created_at: "2025-01-01T00:00:00Z",
  };
}

function expectInvalidated(qc: QueryClient, queryKey: readonly unknown[]) {
  expect(qc.getQueryState(queryKey)?.isInvalidated).toBe(true);
}

describe("onIssueLabelsChanged", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient();
  });

  it("patches the per-issue label cache when present (LabelPicker source)", () => {
    qc.setQueryData<IssueLabelsResponse>(labelKeys.byIssue(WS_ID, ISSUE_ID), {
      labels: [labelA],
    });

    onIssueLabelsChanged(qc, WS_ID, ISSUE_ID, [labelB]);

    expect(
      qc.getQueryData<IssueLabelsResponse>(labelKeys.byIssue(WS_ID, ISSUE_ID)),
    ).toEqual({ labels: [labelB] });
  });

  it("uses the picker cache revision to reject an older label snapshot", () => {
    const labelKey = labelKeys.byIssue(WS_ID, ISSUE_ID);
    qc.setQueryData<IssueLabelsResponse>(labelKey, {
      labels: [labelA],
      issue_revision: 3,
    });

    onIssueLabelsChanged(qc, WS_ID, ISSUE_ID, [labelB], 2);

    expect(qc.getQueryData<IssueLabelsResponse>(labelKey)).toEqual({
      labels: [labelA],
      issue_revision: 3,
    });
  });

  it("advances the picker cache labels and revision together", () => {
    const labelKey = labelKeys.byIssue(WS_ID, ISSUE_ID);
    qc.setQueryData<IssueLabelsResponse>(labelKey, {
      labels: [labelA],
      issue_revision: 3,
    });

    onIssueLabelsChanged(qc, WS_ID, ISSUE_ID, [labelB], 4);

    expect(qc.getQueryData<IssueLabelsResponse>(labelKey)).toEqual({
      labels: [labelB],
      issue_revision: 4,
    });
  });

  it("re-asks a label-filtered archive and its facets once a label change lands", () => {
    const filters = { ...EMPTY_INBOX_FILTERS, labels: [labelB.id] };
    const pages = archivedInboxPagesOptions(WS_ID, filters).queryKey;
    const facets = archivedInboxFacetsOptions(WS_ID, filters).queryKey;
    qc.setQueryData(pages, { pages: [{ items: [], nextCursor: null, hasMore: false }], pageParams: [null] });
    qc.setQueryData(facets, { statuses: {}, priorities: {}, actors: {}, types: {}, projects: {}, assignees: {}, labels: {}, unreadCount: 0 });

    onIssueLabelsChanged(qc, WS_ID, ISSUE_ID, [labelB], 2);

    expectInvalidated(qc, pages);
    expectInvalidated(qc, facets);
  });

  it("leaves the archive alone for an optimistic label patch", () => {
    const pages = archivedInboxPagesOptions(WS_ID, EMPTY_INBOX_FILTERS).queryKey;
    qc.setQueryData(pages, { pages: [{ items: [], nextCursor: null, hasMore: false }], pageParams: [null] });

    patchIssueLabels(qc, WS_ID, ISSUE_ID, [labelB]);

    expect(qc.getQueryState(pages)?.isInvalidated).toBe(false);
  });

  it("leaves the per-issue label cache untouched when the picker has not fetched", () => {
    onIssueLabelsChanged(qc, WS_ID, ISSUE_ID, [labelB]);

    expect(qc.getQueryData(labelKeys.byIssue(WS_ID, ISSUE_ID))).toBeUndefined();
  });

  it("still patches the list, Table row, and detail caches", () => {
    qc.setQueryData<ListIssuesCache>(issueKeys.list(WS_ID), {
      byStatus: { unstarted: { issues: [baseIssue], total: 1 } },
    });
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), baseIssue);
    seedTableRow(qc);

    onIssueLabelsChanged(qc, WS_ID, ISSUE_ID, [labelB]);

    const list = qc.getQueryData<ListIssuesCache>(issueKeys.list(WS_ID));
    expect(list?.byStatus.unstarted?.issues[0]?.labels).toEqual([labelB]);

    const detail = qc.getQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID));
    expect(detail?.labels).toEqual([labelB]);
    expect(
      qc.getQueryData<IssueTableRowsResponse>(tableRowKey)?.rows[0]?.issue
        .labels,
    ).toEqual([labelB]);
  });

  it("patches the Project Gantt cache so label filters react in place", () => {
    const PROJECT_ID = "project-1";
    qc.setQueryData<Issue[]>(issueKeys.projectGantt(WS_ID, PROJECT_ID), [
      baseIssue,
      otherIssue,
    ]);

    onIssueLabelsChanged(qc, WS_ID, ISSUE_ID, [labelB]);

    const gantt = qc.getQueryData<Issue[]>(
      issueKeys.projectGantt(WS_ID, PROJECT_ID),
    );
    expect(gantt?.find((i) => i.id === ISSUE_ID)?.labels).toEqual([labelB]);
    // Other issues in the same cache must not have their labels mutated.
    expect(gantt?.find((i) => i.id === OTHER_ISSUE_ID)?.labels).toEqual([
      labelA,
    ]);
  });

  it("defers label-filtered flat-window invalidation until commit", () => {
    const flatKey = issueKeys.flat(
      WS_ID,
      "workspace:all",
      { label_ids: [labelB.id] },
      { sort_by: "position" },
    );
    qc.setQueryData(flatKey, {
      pages: [{ issues: [baseIssue], total: 1 }],
      pageParams: [0],
    });

    patchIssueLabels(qc, WS_ID, ISSUE_ID, [labelB]);
    expect(qc.getQueryState(flatKey)?.isInvalidated).toBe(false);

    onIssueLabelsChanged(qc, WS_ID, ISSUE_ID, [labelB]);
    expectInvalidated(qc, flatKey);
  });

  it("patches the parent's children cache so the sub-issues panel stays fresh", () => {
    const child = { ...baseIssue, parent_issue_id: PARENT_ISSUE_ID };
    const childrenKey = issueKeys.children(WS_ID, PARENT_ISSUE_ID);
    qc.setQueryData<Issue[]>(childrenKey, [
      child,
      otherIssue,
    ]);
    // A children cache that does NOT hold the issue must keep its reference
    // (no pointless rerender of unrelated sub-issue panels).
    const unrelated = [otherIssue];
    qc.setQueryData<Issue[]>(issueKeys.children(WS_ID, "parent-9"), unrelated);

    onIssueLabelsChanged(qc, WS_ID, ISSUE_ID, [labelB]);

    const children = qc.getQueryData<Issue[]>(
      issueKeys.children(WS_ID, PARENT_ISSUE_ID),
    );
    expect(children?.find((i) => i.id === ISSUE_ID)?.labels).toEqual([labelB]);
    expect(children?.find((i) => i.id === OTHER_ISSUE_ID)?.labels).toEqual([
      labelA,
    ]);
    expect(qc.getQueryData<Issue[]>(issueKeys.children(WS_ID, "parent-9"))).toBe(
      unrelated,
    );
    // The committed WS/mutation snapshot also marks active children queries
    // stale, preventing an older in-flight response from overwriting the patch.
    expectInvalidated(qc, childrenKey);
  });

  it("invalidates batched children caches (Map-shaped, not patchable)", () => {
    const batchedKey = issueKeys.childrenByParents(WS_ID, [PARENT_ISSUE_ID]);
    qc.setQueryData(batchedKey, new Map([[PARENT_ISSUE_ID, [baseIssue]]]));

    onIssueLabelsChanged(qc, WS_ID, ISSUE_ID, [labelB]);

    expectInvalidated(qc, batchedKey);
  });
});

describe("onIssueMetadataChanged", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient();
  });

  it("replaces metadata in both detail and list caches (no merge)", () => {
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), {
      ...baseIssue,
      metadata: { pr_number: 1, stale: "yes" },
    });
    qc.setQueryData<ListIssuesCache>(issueKeys.list(WS_ID), {
      byStatus: {
        unstarted: {
          issues: [{ ...baseIssue, metadata: { pr_number: 1 } }],
          total: 1,
        },
      },
    });
    seedTableRow(qc, {
      ...baseIssue,
      metadata: { pr_number: 1, stale: "yes" },
    });

    onIssueMetadataChanged(qc, WS_ID, ISSUE_ID, { pr_number: 2 });

    const detail = qc.getQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID));
    expect(detail?.metadata).toEqual({ pr_number: 2 });
    const list = qc.getQueryData<ListIssuesCache>(issueKeys.list(WS_ID));
    expect(list?.byStatus.unstarted?.issues[0]?.metadata).toEqual({ pr_number: 2 });
    expect(
      qc.getQueryData<IssueTableRowsResponse>(tableRowKey)?.rows[0]?.issue
        .metadata,
    ).toEqual({ pr_number: 2 });
  });

  it("leaves untouched caches as undefined (no spurious writes)", () => {
    onIssueMetadataChanged(qc, WS_ID, ISSUE_ID, { foo: "bar" });

    expect(qc.getQueryData(issueKeys.detail(WS_ID, ISSUE_ID))).toBeUndefined();
    expect(qc.getQueryData(issueKeys.list(WS_ID))).toBeUndefined();
  });

  it("re-sorts an updated_at-sorted board but not a position-sorted one", () => {
    // A metadata write bumps updated_at server-side (MUL-5016), so a board
    // sorted by "Updated date" must refetch; a position-sorted board must not.
    const boardUpdatedKey = issueKeys.listSorted(WS_ID, {
      sort_by: "updated_at",
      sort_direction: "desc",
    });
    const boardPositionKey = issueKeys.listSorted(WS_ID, { sort_by: "position" });
    qc.setQueryData<ListIssuesCache>(boardUpdatedKey, makeListCache(baseIssue));
    qc.setQueryData<ListIssuesCache>(boardPositionKey, makeListCache(baseIssue));

    onIssueMetadataChanged(qc, WS_ID, ISSUE_ID, { foo: "bar" });

    expectInvalidated(qc, boardUpdatedKey);
    expect(qc.getQueryState(boardPositionKey)?.isInvalidated).toBe(false);
  });
});

describe("issue property snapshots", () => {
  it("patches per-parent children and invalidates every children projection on commit", () => {
    const qc = new QueryClient();
    const childrenKey = issueKeys.children(WS_ID, PARENT_ISSUE_ID);
    const unrelatedKey = issueKeys.children(WS_ID, "parent-9");
    const batchedKey = issueKeys.childrenByParents(WS_ID, [PARENT_ISSUE_ID]);
    const child = {
      ...parentedIssue,
      properties: { estimate: 1, environment: "staging" },
    };
    const unrelated = [otherIssue];
    qc.setQueryData<Issue[]>(childrenKey, [child, otherIssue]);
    qc.setQueryData<Issue[]>(unrelatedKey, unrelated);
    qc.setQueryData(batchedKey, new Map([[PARENT_ISSUE_ID, [child]]]));

    // The optimistic leg is deterministic: patch immediately without a
    // premature refetch that could still return the pre-mutation value.
    patchIssueProperties(qc, WS_ID, ISSUE_ID, {
      estimate: 2,
      environment: "staging",
    });

    expect(
      qc.getQueryData<Issue[]>(childrenKey)?.find((candidate) => candidate.id === ISSUE_ID)
        ?.properties,
    ).toEqual({ estimate: 2, environment: "staging" });
    expect(qc.getQueryState(childrenKey)?.isInvalidated).toBe(false);
    expect(qc.getQueryData<Issue[]>(unrelatedKey)).toBe(unrelated);

    // The committed response/event keeps the immediate patch, then marks both
    // per-parent and batched projections stale for authoritative convergence.
    onIssuePropertiesChanged(qc, WS_ID, ISSUE_ID, {
      estimate: 3,
      environment: "staging",
    });

    expect(
      qc.getQueryData<Issue[]>(childrenKey)?.find((candidate) => candidate.id === ISSUE_ID)
        ?.properties,
    ).toEqual({ estimate: 3, environment: "staging" });
    expectInvalidated(qc, childrenKey);
    expectInvalidated(qc, batchedKey);
    expect(qc.getQueryData<Issue[]>(unrelatedKey)).toBe(unrelated);
  });

  it("keeps optimistic patches local, then invalidates property windows after commit", () => {
    const qc = new QueryClient();
    const flatKey = issueKeys.flat(
      WS_ID,
      "workspace:all",
      {},
      { sort_by: "property:estimate", properties: { estimate: ["3"] } },
    );
    qc.setQueryData(flatKey, {
      pages: [{ issues: [baseIssue], total: 1 }],
      pageParams: [0],
    });
    seedTableRow(qc);

    patchIssueProperties(qc, WS_ID, ISSUE_ID, { estimate: 3 });

    expect(qc.getQueryState(flatKey)?.isInvalidated).toBe(false);
    expect(
      qc.getQueryData<{ pages: { issues: Issue[] }[] }>(flatKey)?.pages[0]
        ?.issues[0]?.properties,
    ).toEqual({ estimate: 3 });
    expect(
      qc.getQueryData<IssueTableRowsResponse>(tableRowKey)?.rows[0]?.issue
        .properties,
    ).toEqual({ estimate: 3 });

    onIssuePropertiesChanged(qc, WS_ID, ISSUE_ID, { estimate: 4 });

    expectInvalidated(qc, flatKey);
  });

  it("re-sorts an updated_at-sorted board but not a position-sorted one after commit", () => {
    // A property write also bumps updated_at server-side (MUL-5016), so a board
    // sorted by "Updated date" (no property param) must refetch on commit while
    // a position-sorted board stays put.
    const qc = new QueryClient();
    const boardUpdatedKey = issueKeys.listSorted(WS_ID, {
      sort_by: "updated_at",
      sort_direction: "desc",
    });
    const boardPositionKey = issueKeys.listSorted(WS_ID, { sort_by: "position" });
    qc.setQueryData<ListIssuesCache>(boardUpdatedKey, makeListCache(baseIssue));
    qc.setQueryData<ListIssuesCache>(boardPositionKey, makeListCache(baseIssue));

    // Optimistic leg patches only — no premature refetch of either board.
    patchIssueProperties(qc, WS_ID, ISSUE_ID, { estimate: 3 });
    expect(qc.getQueryState(boardUpdatedKey)?.isInvalidated).toBe(false);

    onIssuePropertiesChanged(qc, WS_ID, ISSUE_ID, { estimate: 4 });

    expectInvalidated(qc, boardUpdatedKey);
    expect(qc.getQueryState(boardPositionKey)?.isInvalidated).toBe(false);
  });
});

describe("auxiliary issue activity ordering", () => {
  it.each([
    ["labels", (qc: QueryClient) => onIssueLabelsChanged(qc, WS_ID, ISSUE_ID, [labelB])],
    ["metadata", (qc: QueryClient) => onIssueMetadataChanged(qc, WS_ID, ISSUE_ID, { state: "changed" })],
    ["properties", (qc: QueryClient) => onIssuePropertiesChanged(qc, WS_ID, ISSUE_ID, { estimate: 5 })],
  ])("re-sorts last_activity after committed %s changes", (_kind, apply) => {
    const qc = new QueryClient();
    const activityKey = issueKeys.listSorted(WS_ID, {
      sort_by: "last_activity",
      sort_direction: "desc",
    });
    const positionKey = issueKeys.listSorted(WS_ID, { sort_by: "position" });
    qc.setQueryData<ListIssuesCache>(activityKey, makeListCache(baseIssue));
    qc.setQueryData<ListIssuesCache>(positionKey, makeListCache(baseIssue));

    apply(qc);

    expectInvalidated(qc, activityKey);
    expect(qc.getQueryState(positionKey)?.isInvalidated).toBe(false);
    qc.clear();
  });
});

describe("issue reactions on the detail cache", () => {
  const reaction: IssueReaction = {
    id: "reaction-1",
    issue_id: ISSUE_ID,
    actor_type: "member",
    actor_id: "user-1",
    emoji: "+1",
    created_at: "2025-01-01T00:00:00Z",
  };
  const detailKey = issueKeys.detail(WS_ID, ISSUE_ID);
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient();
  });

  it("adds a reaction without advancing the snapshot revision, and marks it stale", () => {
    qc.setQueryData<Issue>(detailKey, { ...baseIssue, revision: 3 });

    onIssueReactionAdded(qc, WS_ID, ISSUE_ID, reaction, 4);
    onIssueReactionAdded(qc, WS_ID, ISSUE_ID, reaction, 4);

    const detail = qc.getQueryData<Issue>(detailKey);
    expect(detail?.reactions).toEqual([reaction]);
    expect(detail?.revision).toBe(3);
    expectInvalidated(qc, detailKey);
  });

  it("removes the actor's reaction for that emoji", () => {
    const other = { ...reaction, id: "reaction-2", actor_id: "user-2" };
    qc.setQueryData<Issue>(detailKey, { ...baseIssue, revision: 3, reactions: [reaction, other] });

    onIssueReactionRemoved(qc, WS_ID, ISSUE_ID, reaction, 4);

    expect(qc.getQueryData<Issue>(detailKey)?.reactions).toEqual([other]);
  });

  it("ignores events the cached snapshot already includes", () => {
    const readded = { ...reaction, id: "reaction-3" };
    qc.setQueryData<Issue>(detailKey, { ...baseIssue, revision: 5, reactions: [readded] });

    onIssueReactionRemoved(qc, WS_ID, ISSUE_ID, reaction, 4);

    expect(qc.getQueryData<Issue>(detailKey)?.reactions).toEqual([readded]);
  });

  it("ignores an event older than one already applied", () => {
    qc.setQueryData<Issue>(detailKey, { ...baseIssue, revision: 3 });

    onIssueReactionRemoved(qc, WS_ID, ISSUE_ID, reaction, 5);
    onIssueReactionAdded(qc, WS_ID, ISSUE_ID, reaction, 4);

    expect(qc.getQueryData<Issue>(detailKey)?.reactions).toBeUndefined();
  });

  it("patches and refetches the detail for an unversioned event", () => {
    qc.setQueryData<Issue>(detailKey, { ...baseIssue, revision: 3 });

    onIssueReactionAdded(qc, WS_ID, ISSUE_ID, reaction);

    expect(qc.getQueryData<Issue>(detailKey)?.reactions).toEqual([reaction]);
    expectInvalidated(qc, detailKey);
  });

  it("patches the detail directly for a local write without a revision", () => {
    qc.setQueryData<Issue>(detailKey, { ...baseIssue, revision: 3, reactions: [reaction] });

    patchIssueReactions(qc, WS_ID, ISSUE_ID, removeReactionFromList(reaction));

    expect(qc.getQueryData<Issue>(detailKey)?.reactions).toEqual([]);
    expect(qc.getQueryState(detailKey)?.isInvalidated).toBe(false);
  });
});

describe("project progress invalidation", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient();
    qc.setQueryData(projectKeys.list(WS_ID), [
      {
        id: PROJECT_ID,
        workspace_id: WS_ID,
        title: "Project",
        description: null,
        icon: null,
        status: "in_progress",
        priority: "none",
        lead_type: null,
        lead_id: null,
        issue_count: 1,
        done_count: 0,
        resource_count: 0,
        created_at: "2025-01-01T00:00:00Z",
        updated_at: "2025-01-01T00:00:00Z",
      },
    ]);
  });

  it("marks project counters for the coalesced window when an issue status changes", async () => {
    qc.setQueryData(projectKeys.members(WS_ID, PROJECT_ID), []);
    qc.setQueryData(projectKeys.subscription(WS_ID, PROJECT_ID), {});

    onIssueUpdated(qc, WS_ID, {
      id: ISSUE_ID,
      status: "done",
    });

    expect(qc.getQueryState(projectKeys.list(WS_ID))?.isInvalidated).toBe(false);
    await flushCoalescedRefresh(qc, WS_ID);
    expectInvalidated(qc, projectKeys.list(WS_ID));
    expect(qc.getQueryState(projectKeys.members(WS_ID, PROJECT_ID))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(projectKeys.subscription(WS_ID, PROJECT_ID))?.isInvalidated).toBe(false);
  });

  it("does NOT invalidate project list or detail on title/description edits when status and project did not change", async () => {
    const projectIssue: Issue = { ...baseIssue, project_id: PROJECT_ID, revision: 1 };
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), projectIssue);
    qc.setQueryData(projectKeys.detail(WS_ID, PROJECT_ID), { id: PROJECT_ID });

    // Full Issue payload from server with explicit statusChanged=false, projectChanged=false.
    onIssueUpdated(
      qc,
      WS_ID,
      { ...projectIssue, title: "Updated title", description: "Updated body", revision: 2 },
      { statusChanged: false, projectChanged: false },
    );
    await flushCoalescedRefresh(qc, WS_ID);

    expect(qc.getQueryState(projectKeys.list(WS_ID))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(projectKeys.detail(WS_ID, PROJECT_ID))?.isInvalidated).toBe(false);

    // Also holds without server flags (older backend) when the issue is cached.
    onIssueUpdated(qc, WS_ID, {
      ...projectIssue,
      title: "Updated again",
      revision: 3,
    });
    await flushCoalescedRefresh(qc, WS_ID);

    expect(qc.getQueryState(projectKeys.list(WS_ID))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(projectKeys.detail(WS_ID, PROJECT_ID))?.isInvalidated).toBe(false);
  });

  it("refreshes only the old and new projects on a project move, leaving unrelated projects and non-issue queries alone", async () => {
    const projectIssue: Issue = { ...baseIssue, project_id: PROJECT_ID, revision: 1 };
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), projectIssue);
    qc.setQueryData(projectKeys.detail(WS_ID, PROJECT_ID), { id: PROJECT_ID });
    qc.setQueryData(projectKeys.detail(WS_ID, "project-2"), { id: "project-2" });
    qc.setQueryData(projectKeys.detail(WS_ID, "project-3"), { id: "project-3" });
    qc.setQueryData(projectKeys.members(WS_ID, PROJECT_ID), []);

    onIssueUpdated(
      qc,
      WS_ID,
      { ...projectIssue, project_id: "project-2", revision: 2 },
      { statusChanged: false, projectChanged: true },
    );
    await flushCoalescedRefresh(qc, WS_ID);

    expectInvalidated(qc, projectKeys.list(WS_ID));
    expectInvalidated(qc, projectKeys.detail(WS_ID, PROJECT_ID));
    expectInvalidated(qc, projectKeys.detail(WS_ID, "project-2"));
    expect(qc.getQueryState(projectKeys.detail(WS_ID, "project-3"))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(projectKeys.members(WS_ID, PROJECT_ID))?.isInvalidated).toBe(false);
  });

  it("skips project refresh when a non-project issue changes status", async () => {
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), { ...baseIssue, project_id: null, revision: 1 });

    onIssueUpdated(
      qc,
      WS_ID,
      { ...baseIssue, project_id: null, status: "done", revision: 2 },
      { statusChanged: true, projectChanged: false },
    );
    await flushCoalescedRefresh(qc, WS_ID);

    expect(qc.getQueryState(projectKeys.list(WS_ID))?.isInvalidated).toBe(false);
  });

  it("does NOT invalidate childProgress on non-status, non-parent edits to a sub-issue", () => {
    const child: Issue = { ...parentedIssue, revision: 1 };
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), child);
    qc.setQueryData(issueKeys.childProgress(WS_ID), { [PARENT_ISSUE_ID]: { total: 1, done: 0 } });

    onIssueUpdated(
      qc,
      WS_ID,
      { ...child, title: "Renamed sub-issue", revision: 2 },
      { statusChanged: false, projectChanged: false, parentChanged: false },
    );
    expect(qc.getQueryState(issueKeys.childProgress(WS_ID))?.isInvalidated).toBe(false);

    onIssueUpdated(
      qc,
      WS_ID,
      { ...child, status: "done", revision: 3 },
      { statusChanged: true, projectChanged: false, parentChanged: false },
    );
    expectInvalidated(qc, issueKeys.childProgress(WS_ID));
  });

  it("refreshes the project's activity on a reassignment that keeps status and project", async () => {
    const projectIssue: Issue = { ...baseIssue, project_id: PROJECT_ID, revision: 1 };
    const feedKey = [...projectKeys.activity(WS_ID, PROJECT_ID), 30];
    const otherFeedKey = [...projectKeys.activity(WS_ID, "project-2"), 30];
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), projectIssue);
    qc.setQueryData(feedKey, { pages: [], pageParams: [] });
    qc.setQueryData(otherFeedKey, { pages: [], pageParams: [] });

    onIssueUpdated(
      qc,
      WS_ID,
      { ...projectIssue, assignee_type: "member", assignee_id: "user-2", revision: 2 },
      { assigneeChanged: true, statusChanged: false, projectChanged: false },
    );
    await flushCoalescedRefresh(qc, WS_ID);

    expectInvalidated(qc, feedKey);
    expect(qc.getQueryState(otherFeedKey)?.isInvalidated).toBe(false);
    expect(qc.getQueryState(projectKeys.list(WS_ID))?.isInvalidated).toBe(false);
  });

  it("refreshes the project's paged activity feed on a title edit but not on a description autosave", async () => {
    const projectIssue: Issue = { ...baseIssue, project_id: PROJECT_ID, revision: 1 };
    const feedKey = [...projectKeys.activity(WS_ID, PROJECT_ID), 30];
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), projectIssue);
    qc.setQueryData(feedKey, { pages: [], pageParams: [] });
    qc.setQueryData(projectKeys.detail(WS_ID, PROJECT_ID), { id: PROJECT_ID });

    onIssueUpdated(
      qc,
      WS_ID,
      { ...projectIssue, description: "Autosaved body", revision: 2 },
      { assigneeChanged: false, statusChanged: false, projectChanged: false },
    );
    await flushCoalescedRefresh(qc, WS_ID);
    expect(qc.getQueryState(feedKey)?.isInvalidated).toBe(false);

    onIssueUpdated(
      qc,
      WS_ID,
      { ...projectIssue, description: "Autosaved body", title: "Renamed", revision: 3 },
      { assigneeChanged: false, statusChanged: false, projectChanged: false },
    );
    await flushCoalescedRefresh(qc, WS_ID);
    expectInvalidated(qc, feedKey);
    expect(qc.getQueryState(projectKeys.detail(WS_ID, PROJECT_ID))?.isInvalidated).toBe(false);
  });

  it("refreshes the feed on a title change this tab already wrote optimistically", async () => {
    // The local mutation already put the new title in the cache.
    const projectIssue: Issue = { ...baseIssue, project_id: PROJECT_ID, title: "Renamed", revision: 1 };
    const feedKey = [...projectKeys.activity(WS_ID, PROJECT_ID), 30];
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), projectIssue);
    qc.setQueryData(feedKey, { pages: [], pageParams: [] });

    onIssueUpdated(
      qc,
      WS_ID,
      { ...projectIssue, revision: 2 },
      { assigneeChanged: false, statusChanged: false, projectChanged: false, titleChanged: true },
    );
    await flushCoalescedRefresh(qc, WS_ID);

    expectInvalidated(qc, feedKey);
  });

  it("leaves the feed alone for an autosave of an uncached issue when every flag is false", async () => {
    const feedKey = [...projectKeys.activity(WS_ID, PROJECT_ID), 30];
    qc.setQueryData(feedKey, { pages: [], pageParams: [] });

    onIssueUpdated(
      qc,
      WS_ID,
      { ...baseIssue, project_id: PROJECT_ID, description: "Autosaved body", revision: 2 },
      {
        assigneeChanged: false,
        statusChanged: false,
        projectChanged: false,
        titleChanged: false,
        priorityChanged: false,
        startDateChanged: false,
        dueDateChanged: false,
        duplicateMarkChanged: false,
      },
    );
    await flushCoalescedRefresh(qc, WS_ID);

    expect(qc.getQueryState(feedKey)?.isInvalidated).toBe(false);
    expect(qc.getQueryState(projectKeys.list(WS_ID))?.isInvalidated).toBe(false);
  });

  it("refreshes every project when a move's source project is no longer in the cache", async () => {
    // The detail refetch already landed the post-move snapshot at this revision.
    const moved: Issue = { ...baseIssue, project_id: null, revision: 2 };
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), moved);
    qc.setQueryData(projectKeys.detail(WS_ID, PROJECT_ID), { id: PROJECT_ID });

    onIssueUpdated(qc, WS_ID, moved, { statusChanged: false, projectChanged: true });
    await flushCoalescedRefresh(qc, WS_ID);

    expectInvalidated(qc, projectKeys.list(WS_ID));
    expectInvalidated(qc, projectKeys.detail(WS_ID, PROJECT_ID));
  });

  it("catches a status change whose own event arrives after a later title edit", async () => {
    const projectIssue: Issue = { ...baseIssue, project_id: PROJECT_ID, status: "todo", revision: 1 };
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), projectIssue);
    qc.setQueryData(projectKeys.detail(WS_ID, PROJECT_ID), { id: PROJECT_ID });

    // v3 (title edit) lands first, carrying v2's status change in its snapshot.
    onIssueUpdated(
      qc,
      WS_ID,
      { ...projectIssue, status: "done", title: "Renamed", revision: 3 },
      { statusChanged: false, projectChanged: false },
    );
    // v2 (the status change) is then dropped as older than the cache.
    onIssueUpdated(
      qc,
      WS_ID,
      { ...projectIssue, status: "done", revision: 2 },
      { statusChanged: true, projectChanged: false },
    );
    await flushCoalescedRefresh(qc, WS_ID);

    expectInvalidated(qc, projectKeys.list(WS_ID));
    expectInvalidated(qc, projectKeys.detail(WS_ID, PROJECT_ID));
  });

  it("refreshes childProgress when a sub-issue moves project, without a children cache", () => {
    const child: Issue = { ...parentedIssue, project_id: PROJECT_ID, revision: 1 };
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), child);
    qc.setQueryData(issueKeys.childProgress(WS_ID), { [PARENT_ISSUE_ID]: { total: 1, done: 0 } });

    onIssueUpdated(
      qc,
      WS_ID,
      { ...child, project_id: "project-2", revision: 2 },
      { statusChanged: false, projectChanged: true, parentChanged: false },
    );

    expectInvalidated(qc, issueKeys.childProgress(WS_ID));
  });

  it("marks the project counters for the coalesced window when a project issue is created", async () => {
    qc.setQueryData(projectKeys.members(WS_ID, PROJECT_ID), []);
    qc.setQueryData(projectKeys.subscription(WS_ID, PROJECT_ID), {});

    onIssueCreated(qc, WS_ID, {
      ...baseIssue,
      project_id: PROJECT_ID,
    });

    // Every open tab receives every issue:created, so the refetch waits for
    // the window instead of running once per created issue.
    expect(qc.getQueryState(projectKeys.list(WS_ID))?.isInvalidated).toBe(false);
    await flushCoalescedRefresh(qc, WS_ID);
    expectInvalidated(qc, projectKeys.list(WS_ID));
    // Members and subscription do not depend on the project's issues.
    expect(qc.getQueryState(projectKeys.members(WS_ID, PROJECT_ID))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(projectKeys.subscription(WS_ID, PROJECT_ID))?.isInvalidated).toBe(false);
  });

  it("marks the project counters for the coalesced window when an issue is deleted", async () => {
    onIssueDeleted(qc, WS_ID, ISSUE_ID);

    expect(qc.getQueryState(projectKeys.list(WS_ID))?.isInvalidated).toBe(false);
    await flushCoalescedRefresh(qc, WS_ID);
    expectInvalidated(qc, projectKeys.list(WS_ID));
  });
});

describe("onIssueCreated — carries the label snapshot into list cache", () => {
  it("keeps the created issue's labels so members other than the creator render it already labeled", () => {
    // The backend now attaches labels in the create transaction and echoes
    // them on the issue:created event. Guard that the cache insert doesn't
    // strip them — otherwise online members would see the new issue blank
    // until a refetch (staleTime: Infinity means no self-heal).
    const qc = new QueryClient();
    qc.setQueryData<ListIssuesCache>(issueKeys.list(WS_ID), makeListCache());

    onIssueCreated(qc, WS_ID, { ...baseIssue, labels: [labelA, labelB] });

    const cache = qc.getQueryData<ListIssuesCache>(issueKeys.list(WS_ID));
    const cached = cache?.byStatus.unstarted?.issues.find((i) => i.id === ISSUE_ID);
    expect(cached?.labels).toEqual([labelA, labelB]);
  });
});

describe("onIssueUpdated — source deletion detaches sub-issues", () => {
  it("patches the detached child and invalidates the former parent's hierarchy caches", () => {
    const qc = new QueryClient();
    const child: Issue = { ...parentedIssue, stage: 2, revision: 1 };
    const oldChildrenKey = issueKeys.children(WS_ID, PARENT_ISSUE_ID);
    const batchedChildrenKey = issueKeys.childrenByParents(WS_ID, [PARENT_ISSUE_ID]);
    qc.setQueryData(issueKeys.detail(WS_ID, ISSUE_ID), child);
    qc.setQueryData<ListIssuesCache>(issueKeys.list(WS_ID), makeListCache(child));
    qc.setQueryData<Issue[]>(oldChildrenKey, [child]);
    qc.setQueryData(batchedChildrenKey, new Map([[PARENT_ISSUE_ID, [child]]]));
    qc.setQueryData(issueKeys.childProgress(WS_ID), []);

    onIssueUpdated(qc, WS_ID, {
      ...child,
      parent_issue_id: null,
      stage: null,
      revision: 2,
    });

    expect(qc.getQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID))).toMatchObject({
      parent_issue_id: null,
      stage: null,
      revision: 2,
    });
    expectInvalidated(qc, oldChildrenKey);
    expectInvalidated(qc, batchedChildrenKey);
    expectInvalidated(qc, issueKeys.childProgress(WS_ID));
  });
});

describe("onIssueUpdated — blockers stay this reader's own", () => {
  it("keeps the cached blocked_by when a broadcast carries a narrower list", () => {
    const qc = new QueryClient();
    const privateBlocker = {
      id: OTHER_ISSUE_ID,
      identifier: "MUL-2",
      title: "Private blocker",
      status: "todo",
      via: "manual",
      closed: false,
    };
    const child: Issue = {
      ...parentedIssue,
      blocked_by: [privateBlocker],
      blocked_count: 1,
      revision: 1,
    };
    const detailKey = issueKeys.detail(WS_ID, ISSUE_ID);
    const childrenKey = issueKeys.children(WS_ID, PARENT_ISSUE_ID);
    const listKey = issueKeys.list(WS_ID);
    qc.setQueryData(detailKey, child);
    qc.setQueryData(childrenKey, [child]);
    qc.setQueryData(listKey, makeListCache(child));

    // The server strips cross-project private blockers from every broadcast.
    onIssueUpdated(qc, WS_ID, {
      ...child,
      title: "Renamed",
      blocked_by: [],
      revision: 2,
    });

    const expected = {
      title: "Renamed",
      blocked_by: [privateBlocker],
      blocked_count: 1,
      revision: 2,
    };
    expect(qc.getQueryData(detailKey)).toMatchObject(expected);
    expect(qc.getQueryData<ListIssuesCache>(listKey)?.byStatus.unstarted?.issues[0])
      .toMatchObject(expected);
    expect(qc.getQueryData<Issue[]>(childrenKey)?.[0]).toMatchObject(expected);
  });
});

describe("onIssueUpdated — position move is surgical, not a list refetch", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient();
  });

  const issueA: Issue = { ...baseIssue, id: "issue-1", position: 0 };
  const issueB: Issue = { ...baseIssue, id: "issue-2", position: 10 };

  it("reorders the moved card in place and does NOT invalidate the workspace list", () => {
    qc.setQueryData<ListIssuesCache>(issueKeys.list(WS_ID), makeListCache(issueA, issueB));

    // issue-1 moves below issue-2 (position 0 -> 20) — a remote/echoed drag.
    onIssueUpdated(qc, WS_ID, { ...issueA, position: 20 });

    const list = qc.getQueryData<ListIssuesCache>(issueKeys.list(WS_ID));
    // Surgically reordered into its new slot: proof the patch alone suffices.
    expect(list?.byStatus.unstarted?.issues.map((i) => i.id)).toEqual(["issue-2", "issue-1"]);
    // The old redundant `position -> invalidate(list)` is gone — no full-board
    // refetch on top of the surgical patch (that was the flicker source).
    expect(qc.getQueryState(issueKeys.list(WS_ID))?.isInvalidated).toBe(false);
  });

  it("surgically patches the filtered myAll lists on a non-membership change (no refetch)", () => {
    qc.setQueryData<ListIssuesCache>(issueKeys.list(WS_ID), makeListCache(issueA, issueB));
    qc.setQueryData<ListIssuesCache>(issueKeys.myAll(WS_ID), makeListCache(issueA, issueB));

    // Pure position move: membership cannot change, so myAll is patched in place.
    onIssueUpdated(qc, WS_ID, { ...issueA, position: 20 });

    const my = qc.getQueryData<ListIssuesCache>(issueKeys.myAll(WS_ID));
    expect(my?.byStatus.unstarted?.issues.map((i) => i.id)).toEqual(["issue-2", "issue-1"]);
    // Reconciled in place — no full-list refetch on My Issues (that was the
    // remaining drag flicker on filtered boards).
    expect(qc.getQueryState(issueKeys.myAll(WS_ID))?.isInvalidated).toBe(false);
  });

  it("removes the card from an assignee-filtered list when the assignee changes (membership-aware, no blanket refetch)", () => {
    const assignedKey = issueKeys.myListSorted(
      WS_ID,
      "assigned",
      { assignee_id: "user-1" },
      undefined,
    );
    const mine: Issue = { ...issueA, assignee_type: "member", assignee_id: "user-1" };
    qc.setQueryData<ListIssuesCache>(assignedKey, makeListCache(mine));

    onIssueUpdated(
      qc,
      WS_ID,
      { ...mine, assignee_type: "member", assignee_id: "user-2" },
      { assigneeChanged: true },
    );

    // The card LEAVES the loaded list surgically — the fix for the residue
    // that used to wait on a refetch (and on the mutation path never came).
    const list = qc.getQueryData<ListIssuesCache>(assignedKey);
    expect(list?.byStatus.unstarted?.issues).toEqual([]);
    expect(list?.byStatus.unstarted?.total).toBe(0);
    expect(qc.getQueryState(assignedKey)?.isInvalidated).toBe(false);
  });

  it("flags union-scope (my:all) lists stale on an assignee change instead of guessing membership", () => {
    const myAllListKey = issueKeys.myListSorted(WS_ID, "all", {}, undefined);
    const mine: Issue = { ...issueA, assignee_type: "member", assignee_id: "user-1" };
    qc.setQueryData<ListIssuesCache>(myAllListKey, makeListCache(mine));

    onIssueUpdated(
      qc,
      WS_ID,
      { ...mine, assignee_type: "member", assignee_id: "user-2" },
      { assigneeChanged: true },
    );

    // Union membership (assigned ∪ created ∪ involved) is server knowledge:
    // the card is patched in place and the list refetches to reconcile.
    const list = qc.getQueryData<ListIssuesCache>(myAllListKey);
    expect(list?.byStatus.unstarted?.issues[0]?.assignee_id).toBe("user-2");
    expectInvalidated(qc, myAllListKey);
  });

  it("moves the card out of the old project's list and flags the loaded target list (legacy diff fallback, no server flag)", () => {
    // issueA.project_id is null; moving it into project-9 must reconcile both
    // ends. No server flag here — this exercises the legacy cache-diff
    // fallback that keeps a new frontend working against an older backend.
    const targetKey = issueKeys.myListSorted(
      WS_ID,
      "project:project-9",
      { project_id: "project-9" },
      undefined,
    );
    qc.setQueryData<ListIssuesCache>(targetKey, makeListCache());

    onIssueUpdated(qc, WS_ID, { ...issueA, project_id: "project-9" });

    // Never hard-inserted (its page/slot is server knowledge) — the loaded
    // target list is refetched instead.
    expect(
      qc.getQueryData<ListIssuesCache>(targetKey)?.byStatus.unstarted?.issues,
    ).toEqual([]);
    expectInvalidated(qc, targetKey);
  });

  it("drops the card from the old project's list on a server project_changed flag even when the cached project_id already matches", () => {
    // Reproduces the drift state behind MUL-3669: the detail cache already
    // carries the NEW project (e.g. a local optimistic write), so a cache
    // diff would compute projectChanged=false — the authoritative server
    // flag must still drive the membership reconcile for any list where the
    // card lingers.
    const moved: Issue = { ...issueA, project_id: "project-9" };
    const oldProjectKey = issueKeys.myListSorted(
      WS_ID,
      "project:project-1",
      { project_id: "project-1" },
      undefined,
    );
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, moved.id), moved);
    qc.setQueryData<ListIssuesCache>(oldProjectKey, makeListCache(moved));

    onIssueUpdated(qc, WS_ID, moved, { projectChanged: true });

    expect(
      qc.getQueryData<ListIssuesCache>(oldProjectKey)?.byStatus.unstarted?.issues,
    ).toEqual([]);
  });

  it("does NOT touch project lists when the server flag says project_changed=false (flag overrides the legacy diff)", () => {
    // No detail/list cache for the issue, so the legacy diff would resolve
    // oldProjectId=null and fire on the non-null incoming project_id. An explicit
    // false flag from the server is authoritative and must suppress that.
    const projectKey = issueKeys.myListSorted(
      WS_ID,
      "project:project-9",
      { project_id: "project-9" },
      undefined,
    );
    qc.setQueryData<ListIssuesCache>(projectKey, makeListCache());

    onIssueUpdated(
      qc,
      WS_ID,
      { ...issueA, project_id: "project-9" },
      { projectChanged: false },
    );

    expect(qc.getQueryState(projectKey)?.isInvalidated).toBe(false);
  });
});

// A board column header shows `byStatus[status].total`. On a status change the
// surgical patch shifts both bucket totals — but only if it can find the card in
// a loaded page. A paginated column loads just its first page, so an off-screen
// issue (very common when an agent flips the status of something the viewer
// never scrolled to) is absent: patchIssueInBuckets no-ops and the count would
// silently drift, with no refetch to recover it. The status-changed no-op has to
// fall back to a single-list refetch.
describe("onIssueUpdated — off-screen status change reconciles column counts", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient();
  });

  it("refetches the workspace list when a status-changed issue is not in the loaded page", () => {
    // First page only: the totals say these columns have items, but the issues
    // arrays are the loaded window — the moved issue lives beyond it.
    qc.setQueryData<ListIssuesCache>(issueKeys.list(WS_ID), {
      byStatus: {
        started: { issues: [], total: 1 },
        done: { issues: [], total: 60 },
      },
    });

    onIssueUpdated(
      qc,
      WS_ID,
      { id: "off-screen", status: "done" },
      { statusChanged: true },
    );

    expectInvalidated(qc, issueKeys.list(WS_ID));
  });

  it("refetches the filtered myAll list under the same condition", () => {
    qc.setQueryData<ListIssuesCache>(issueKeys.myAll(WS_ID), {
      byStatus: { done: { issues: [], total: 60 } },
    });

    onIssueUpdated(
      qc,
      WS_ID,
      { id: "off-screen", status: "done" },
      { statusChanged: true },
    );

    expectInvalidated(qc, issueKeys.myAll(WS_ID));
  });

  it("moves the bucket counts AND refetches when the off-screen issue's base entity is known", () => {
    // The detail cache knows the pre-change entity, so the coordinator moves
    // one unit of total between the buckets instantly — but the row itself
    // can only be placed into done's loaded window by the server, and with
    // staleTime: Infinity this invalidation is the only reconcile channel.
    // (Before the fix this branch moved counts with no stale key: an open
    // board showed "done 61" with 60 visible rows until something else
    // happened to invalidate the list.)
    const offScreen: Issue = { ...baseIssue, id: "off-screen", status: "in_review" };
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, "off-screen"), offScreen);
    qc.setQueryData<ListIssuesCache>(issueKeys.list(WS_ID), {
      byStatus: {
        started: { issues: [], total: 1 },
        done: { issues: [], total: 60 },
      },
    });

    onIssueUpdated(
      qc,
      WS_ID,
      { ...offScreen, status: "done" },
      { statusChanged: true },
    );

    const list = qc.getQueryData<ListIssuesCache>(issueKeys.list(WS_ID));
    expect(list?.byStatus.started?.total).toBe(0);
    expect(list?.byStatus.done?.total).toBe(61);
    expectInvalidated(qc, issueKeys.list(WS_ID));
  });

  it("does NOT refetch when the status-changed issue is loaded (surgical patch suffices)", () => {
    const loaded: Issue = { ...baseIssue, id: "loaded", status: "in_review" };
    qc.setQueryData<ListIssuesCache>(issueKeys.list(WS_ID), {
      byStatus: {
        started: { issues: [loaded], total: 1 },
        done: { issues: [], total: 60 },
      },
    });

    onIssueUpdated(
      qc,
      WS_ID,
      { ...loaded, status: "done" },
      { statusChanged: true },
    );

    const list = qc.getQueryData<ListIssuesCache>(issueKeys.list(WS_ID));
    expect(list?.byStatus.started?.total).toBe(0);
    expect(list?.byStatus.done?.total).toBe(61);
    // Reconciled in place — the no-flicker fast path from #4415 must hold.
    expect(qc.getQueryState(issueKeys.list(WS_ID))?.isInvalidated).toBe(false);
  });

  it("does NOT refetch an absent issue when the status did not change", () => {
    // A title/label edit of an off-screen issue cannot affect any count, so it
    // must not trigger a fallback refetch.
    qc.setQueryData<ListIssuesCache>(issueKeys.list(WS_ID), {
      byStatus: { done: { issues: [], total: 60 } },
    });

    onIssueUpdated(qc, WS_ID, { id: "off-screen", title: "renamed" });

    expect(qc.getQueryState(issueKeys.list(WS_ID))?.isInvalidated).toBe(false);
  });
});

describe("onIssueDeleted", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient();
  });

  it("removes every cache entry scoped directly to the deleted issue", () => {
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), baseIssue);
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE_ID), [
      {
        type: "activity",
        id: "activity-1",
        actor_type: "member",
        actor_id: "user-1",
        action: "created",
        created_at: "2025-01-01T00:00:00Z",
      },
    ]);
    qc.setQueryData<IssueSubscriber[]>(issueKeys.subscribers(ISSUE_ID), [
      {
        issue_id: ISSUE_ID,
        user_type: "member",
        user_id: "user-1",
        reason: "manual",
        created_at: "2025-01-01T00:00:00Z",
      },
    ]);
    qc.setQueryData<IssueUsageSummary>(issueKeys.usage(ISSUE_ID), {
      total_input_tokens: 10,
      total_output_tokens: 20,
      total_cache_read_tokens: 0,
      total_cache_write_tokens: 0,
      task_count: 1,
    });
    qc.setQueryData<Attachment[]>(issueKeys.attachments(ISSUE_ID), [
      {
        id: "attachment-1",
        workspace_id: WS_ID,
        issue_id: ISSUE_ID,
        comment_id: null,
        chat_session_id: null,
        chat_message_id: null,
        uploader_type: "member",
        uploader_id: "user-1",
        filename: "evidence.png",
        url: "s3://bucket/evidence.png",
        download_url: "https://example.test/evidence.png",
        markdown_url: "https://example.test/api/attachments/att-1/download",
        content_type: "image/png",
        size_bytes: 1,
        created_at: "2025-01-01T00:00:00Z",
      },
    ]);
    qc.setQueryData<AgentTask[]>(issueKeys.tasks(ISSUE_ID), [makeTask()]);
    qc.setQueryData<Issue[]>(issueKeys.children(WS_ID, ISSUE_ID), [otherIssue]);
    qc.setQueryData<IssueLabelsResponse>(labelKeys.byIssue(WS_ID, ISSUE_ID), {
      labels: [labelA],
    });

    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, OTHER_ISSUE_ID), otherIssue);
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(OTHER_ISSUE_ID), []);
    qc.setQueryData<IssueLabelsResponse>(
      labelKeys.byIssue(WS_ID, OTHER_ISSUE_ID),
      { labels: [labelB] },
    );

    onIssueDeleted(qc, WS_ID, ISSUE_ID);

    expect(qc.getQueryData(issueKeys.detail(WS_ID, ISSUE_ID))).toBeUndefined();
    expect(qc.getQueryData(issueKeys.timeline(ISSUE_ID))).toBeUndefined();
    expect(qc.getQueryData(issueKeys.subscribers(ISSUE_ID))).toBeUndefined();
    expect(qc.getQueryData(issueKeys.usage(ISSUE_ID))).toBeUndefined();
    expect(qc.getQueryData(issueKeys.attachments(ISSUE_ID))).toBeUndefined();
    expect(qc.getQueryData(issueKeys.tasks(ISSUE_ID))).toBeUndefined();
    expect(qc.getQueryData(issueKeys.children(WS_ID, ISSUE_ID))).toBeUndefined();
    expect(qc.getQueryData(labelKeys.byIssue(WS_ID, ISSUE_ID))).toBeUndefined();

    expect(qc.getQueryData(issueKeys.detail(WS_ID, OTHER_ISSUE_ID))).toEqual(
      otherIssue,
    );
    expect(qc.getQueryData(issueKeys.timeline(OTHER_ISSUE_ID))).toEqual([]);
    expect(qc.getQueryData(labelKeys.byIssue(WS_ID, OTHER_ISSUE_ID))).toEqual({
      labels: [labelB],
    });
  });

  it("removes the deleted issue from workspace and my-issues list caches immediately", () => {
    const myFilter = { assignee_id: AGENT_ID };
    qc.setQueryData<ListIssuesCache>(
      issueKeys.list(WS_ID),
      makeListCache(baseIssue, otherIssue),
    );
    qc.setQueryData<ListIssuesCache>(
      issueKeys.myList(WS_ID, "assigned", myFilter),
      makeListCache(baseIssue, otherIssue),
    );

    onIssueDeleted(qc, WS_ID, ISSUE_ID);

    const list = qc.getQueryData<ListIssuesCache>(issueKeys.list(WS_ID));
    const myList = qc.getQueryData<ListIssuesCache>(
      issueKeys.myList(WS_ID, "assigned", myFilter),
    );
    expect(list?.byStatus.unstarted?.issues.map((i) => i.id)).toEqual([
      OTHER_ISSUE_ID,
    ]);
    expect(list?.byStatus.unstarted?.total).toBe(1);
    expect(myList?.byStatus.unstarted?.issues.map((i) => i.id)).toEqual([
      OTHER_ISSUE_ID,
    ]);
    expect(myList?.byStatus.unstarted?.total).toBe(1);
    expectInvalidated(qc, issueKeys.list(WS_ID));
    expectInvalidated(qc, issueKeys.myList(WS_ID, "assigned", myFilter));
  });

  it("invalidates parent progress when the parent id only exists in detail cache", () => {
    qc.setQueryData<Issue>(
      issueKeys.detail(WS_ID, ISSUE_ID),
      parentedIssue,
    );
    qc.setQueryData<Issue[]>(issueKeys.children(WS_ID, PARENT_ISSUE_ID), [
      parentedIssue,
      otherIssue,
    ]);
    qc.setQueryData(issueKeys.childProgress(WS_ID), new Map());

    onIssueDeleted(qc, WS_ID, ISSUE_ID);

    const parentChildren = qc.getQueryData<Issue[]>(
      issueKeys.children(WS_ID, PARENT_ISSUE_ID),
    );
    expect(parentChildren?.map((i) => i.id)).toEqual([OTHER_ISSUE_ID]);
    expectInvalidated(qc, issueKeys.children(WS_ID, PARENT_ISSUE_ID));
    expectInvalidated(qc, issueKeys.childProgress(WS_ID));
  });

  it("invalidates parent progress when the deleted issue is only present in a children cache", () => {
    qc.setQueryData<Issue[]>(issueKeys.children(WS_ID, PARENT_ISSUE_ID), [
      parentedIssue,
      otherIssue,
    ]);
    qc.setQueryData(issueKeys.childProgress(WS_ID), new Map());

    onIssueDeleted(qc, WS_ID, ISSUE_ID);

    const parentChildren = qc.getQueryData<Issue[]>(
      issueKeys.children(WS_ID, PARENT_ISSUE_ID),
    );
    expect(parentChildren?.map((i) => i.id)).toEqual([OTHER_ISSUE_ID]);
    expectInvalidated(qc, issueKeys.children(WS_ID, PARENT_ISSUE_ID));
    expectInvalidated(qc, issueKeys.childProgress(WS_ID));
  });

  it("invalidates parent progress when the parent id only exists in a my-issues cache", () => {
    const myFilter = { assignee_id: AGENT_ID };
    qc.setQueryData<ListIssuesCache>(
      issueKeys.myList(WS_ID, "assigned", myFilter),
      makeListCache(parentedIssue, otherIssue),
    );
    qc.setQueryData<Issue[]>(issueKeys.children(WS_ID, PARENT_ISSUE_ID), [
      otherIssue,
    ]);
    qc.setQueryData(issueKeys.childProgress(WS_ID), new Map());

    onIssueDeleted(qc, WS_ID, ISSUE_ID);

    const myList = qc.getQueryData<ListIssuesCache>(
      issueKeys.myList(WS_ID, "assigned", myFilter),
    );
    expect(myList?.byStatus.unstarted?.issues.map((i) => i.id)).toEqual([
      OTHER_ISSUE_ID,
    ]);
    expectInvalidated(qc, issueKeys.children(WS_ID, PARENT_ISSUE_ID));
    expectInvalidated(qc, issueKeys.childProgress(WS_ID));
  });

  it("invalidates child progress when the deleted issue is itself a parent", () => {
    qc.setQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID), baseIssue);
    qc.setQueryData<Issue[]>(issueKeys.children(WS_ID, ISSUE_ID), [
      {
        ...otherIssue,
        parent_issue_id: ISSUE_ID,
      },
    ]);
    qc.setQueryData(
      issueKeys.childProgress(WS_ID),
      new Map([[ISSUE_ID, { done: 0, total: 1 }]]),
    );

    onIssueDeleted(qc, WS_ID, ISSUE_ID);

    expect(qc.getQueryData(issueKeys.children(WS_ID, ISSUE_ID))).toBeUndefined();
    expectInvalidated(qc, issueKeys.childProgress(WS_ID));
  });

  it("invalidates agent task and activity caches that can reference the deleted issue", () => {
    qc.setQueryData<AgentTask[]>(
      agentTaskSnapshotKeys.list(WS_ID),
      [makeTask()],
    );
    qc.setQueryData<AgentActivityBucket[]>(
      agentActivityKeys.last30d(WS_ID),
      [
        {
          agent_id: AGENT_ID,
          bucket_at: "2025-01-01T00:00:00Z",
          task_count: 1,
          failed_count: 0,
          completed_count: 1,
          cancelled_count: 0,
        },
      ],
    );
    qc.setQueryData<AgentRunCount[]>(agentRunCountsKeys.last30d(WS_ID), [
      { agent_id: AGENT_ID, run_count: 1 },
    ]);
    qc.setQueryData<AgentTask[]>(agentTasksKeys.detail(WS_ID, AGENT_ID), [
      makeTask(),
    ]);
    qc.setQueryData<AgentTask[]>(issueKeys.tasks(ISSUE_ID), [makeTask()]);

    onIssueDeleted(qc, WS_ID, ISSUE_ID);

    expectInvalidated(qc, agentTaskSnapshotKeys.list(WS_ID));
    expectInvalidated(qc, agentActivityKeys.last30d(WS_ID));
    expectInvalidated(qc, agentRunCountsKeys.last30d(WS_ID));
    expectInvalidated(qc, agentTasksKeys.detail(WS_ID, AGENT_ID));
    expect(qc.getQueryData(issueKeys.tasks(ISSUE_ID))).toBeUndefined();
  });
});

// Regression coverage for the Project Gantt cache. The Gantt view rides its
// own dedicated cache (server-filtered to `scheduled=true`); every WS-driven
// path that can shift Gantt membership has to invalidate the prefix or the
// timeline goes stale.
describe("project gantt cache invalidation", () => {
  const PROJECT_ID = "project-1";
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient();
    qc.setQueryData<Issue[]>(
      issueKeys.projectGantt(WS_ID, PROJECT_ID),
      [baseIssue],
    );
  });

  it("marks the project Gantt cache for the coalesced window on issue:created", async () => {
    onIssueCreated(qc, WS_ID, otherIssue);
    expect(qc.getQueryState(issueKeys.projectGantt(WS_ID, PROJECT_ID))?.isInvalidated).toBe(false);
    await flushCoalescedRefresh(qc, WS_ID);
    expectInvalidated(qc, issueKeys.projectGantt(WS_ID, PROJECT_ID));
  });

  it("invalidates the project Gantt cache on issue:updated", () => {
    onIssueUpdated(qc, WS_ID, {
      id: ISSUE_ID,
      start_date: "2026-01-01T00:00:00Z",
    });
    expectInvalidated(qc, issueKeys.projectGantt(WS_ID, PROJECT_ID));
  });

  it("invalidates the project Gantt cache on issue:deleted", () => {
    onIssueDeleted(qc, WS_ID, ISSUE_ID);
    expectInvalidated(qc, issueKeys.projectGantt(WS_ID, PROJECT_ID));
  });
});

// Expanded sidebar rows list issues from these caches. An update refetches
// only the lists it can reorder or move the issue across.
describe("sidebar issue lists", () => {
  const PROJECT_ID = "project-1";
  const sort = { field: "updated_at", direction: "desc" } as const;
  const projectRequest = (projectId: string) => ({
    table: { scope: { kind: "project", project_id: projectId }, filters: {}, sort },
  }) as const;
  const ownKey = issueKeys.sidebar(WS_ID, `project:${PROJECT_ID}`, projectRequest(PROJECT_ID), 5);
  const otherKey = issueKeys.sidebar(WS_ID, "project:project-9", projectRequest("project-9"), 5);
  const viewKey = issueKeys.sidebar(WS_ID, "view:view-1", { table: { scope: { kind: "workspace" }, filters: {}, sort } }, 5);
  const builtinKey = issueKeys.sidebar(
    WS_ID,
    "builtin:all_issues",
    { table: { scope: { kind: "workspace" }, filters: {}, sort: { field: "updated_at", direction: "desc" } } },
    5,
  );
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient();
    qc.setQueryData(ownKey, { issues: [{ ...baseIssue, revision: 1 }], total: 1 });
    qc.setQueryData(otherKey, { issues: [], total: 0 });
    qc.setQueryData(viewKey, { issues: [], total: 0 });
    qc.setQueryData(builtinKey, { issues: [], total: 0 });
  });

  const invalidated = (key: readonly unknown[]) => qc.getQueryState(key)?.isInvalidated;

  it("refetches the issue's own lists and views, leaving other projects alone", async () => {
    onIssueUpdated(qc, WS_ID, { id: ISSUE_ID, title: "Renamed", revision: 2 });
    await flushCoalescedRefresh(qc, WS_ID);
    expect(invalidated(ownKey)).toBe(true);
    expect(invalidated(viewKey)).toBe(true);
    expect(invalidated(builtinKey)).toBe(true);
    expect(invalidated(otherKey)).toBe(false);
  });

  it("refetches the project an issue moves into", async () => {
    onIssueUpdated(qc, WS_ID, { id: ISSUE_ID, project_id: "project-9", revision: 2 }, { projectChanged: true });
    await flushCoalescedRefresh(qc, WS_ID);
    expect(invalidated(otherKey)).toBe(true);
  });

  it("refetches No project when an issue leaves its project", async () => {
    const noProjectKey = issueKeys.sidebar(
      WS_ID,
      NO_PROJECT_SIDEBAR_SOURCE,
      { table: { scope: { kind: "workspace" }, filters: { include_no_project: true }, sort } },
      5,
    );
    qc.setQueryData(noProjectKey, { issues: [], total: 0 });
    onIssueUpdated(qc, WS_ID, { id: ISSUE_ID, project_id: null, revision: 2 }, { projectChanged: true });
    await flushCoalescedRefresh(qc, WS_ID);
    expect(invalidated(noProjectKey)).toBe(true);
  });

  it("refetches every list when an issue is created or deleted", async () => {
    onIssueCreated(qc, WS_ID, otherIssue);
    await flushCoalescedRefresh(qc, WS_ID);
    expect(invalidated(otherKey)).toBe(true);

    qc.setQueryData(otherKey, { issues: [], total: 0 });
    onIssueDeleted(qc, WS_ID, ISSUE_ID);
    await flushCoalescedRefresh(qc, WS_ID);
    expect(invalidated(otherKey)).toBe(true);
  });

  describe("issue trees", () => {
    const node = (id: string, parentId: string | null) => ({
      id,
      workspace_id: WS_ID,
      number: 1,
      identifier: id,
      title: id,
      status: "todo",
      priority: "none",
      assignee_type: null,
      assignee_id: null,
      parent_issue_id: parentId,
      project_id: null,
      stage: null,
    });
    const parentTree = issueKeys.tree(WS_ID, PARENT_ISSUE_ID);
    const otherTree = issueKeys.tree(WS_ID, OTHER_ISSUE_ID);

    beforeEach(() => {
      qc.setQueryData(parentTree, {
        root_id: PARENT_ISSUE_ID,
        current_id: PARENT_ISSUE_ID,
        nodes: [node(PARENT_ISSUE_ID, null), node(ISSUE_ID, PARENT_ISSUE_ID)],
        truncated: false,
      });
      qc.setQueryData(otherTree, {
        root_id: OTHER_ISSUE_ID,
        current_id: OTHER_ISSUE_ID,
        nodes: [node(OTHER_ISSUE_ID, null)],
        truncated: false,
      });
    });

    it("refreshes the trees showing an updated issue in the coalesced window", async () => {
      onIssueUpdated(qc, WS_ID, { id: ISSUE_ID, title: "Updated", revision: 2 });
      expect(invalidated(parentTree)).toBe(false);
      await flushCoalescedRefresh(qc, WS_ID);
      expect(invalidated(parentTree)).toBe(true);
      expect(invalidated(otherTree)).toBe(false);
    });

    it("refreshes the tree an issue joins and the tree it leaves", async () => {
      onIssueUpdated(
        qc,
        WS_ID,
        { id: "moved-1", parent_issue_id: OTHER_ISSUE_ID, revision: 2 },
        { parentChanged: true, prevParentIssueId: PARENT_ISSUE_ID },
      );
      await flushCoalescedRefresh(qc, WS_ID);
      expect(invalidated(otherTree)).toBe(true);
      expect(invalidated(parentTree)).toBe(true);
    });

    it("refreshes the tree of a new sub-issue's parent only", async () => {
      onIssueCreated(qc, WS_ID, { ...otherIssue, id: "new-1", parent_issue_id: PARENT_ISSUE_ID });
      await flushCoalescedRefresh(qc, WS_ID);
      expect(invalidated(parentTree)).toBe(true);
      expect(invalidated(otherTree)).toBe(false);
    });

    it("refreshes a tree whose request is in flight, whatever its last response held", async () => {
      void qc
        .fetchQuery({ queryKey: otherTree, queryFn: () => new Promise<never>(() => {}) })
        .catch(() => {});
      expect(qc.getQueryState(otherTree)?.fetchStatus).toBe("fetching");

      onIssueDeleted(qc, WS_ID, "created-then-deleted");
      await flushCoalescedRefresh(qc, WS_ID);
      expect(invalidated(otherTree)).toBe(true);
      expect(invalidated(parentTree)).toBe(false);
    });

    it("refreshes a truncated tree on a delete past its cut, but not on other events", async () => {
      qc.setQueryData(otherTree, {
        root_id: OTHER_ISSUE_ID,
        current_id: OTHER_ISSUE_ID,
        nodes: [node(OTHER_ISSUE_ID, null)],
        truncated: true,
        truncated_reason: "depth",
      });
      onIssueUpdated(qc, WS_ID, { id: "deep-1", title: "Renamed", revision: 2 });
      await flushCoalescedRefresh(qc, WS_ID);
      expect(invalidated(otherTree)).toBe(false);

      onIssueDeleted(qc, WS_ID, "deep-1");
      await flushCoalescedRefresh(qc, WS_ID);
      expect(invalidated(otherTree)).toBe(true);
      expect(invalidated(parentTree)).toBe(false);
    });

    it("drops a deleted issue's own tree and refreshes the trees showing it", async () => {
      qc.setQueryData(issueKeys.tree(WS_ID, ISSUE_ID), { root_id: PARENT_ISSUE_ID });
      onIssueDeleted(qc, WS_ID, ISSUE_ID);
      expect(qc.getQueryData(issueKeys.tree(WS_ID, ISSUE_ID))).toBeUndefined();
      await flushCoalescedRefresh(qc, WS_ID);
      expect(invalidated(parentTree)).toBe(true);
      expect(invalidated(otherTree)).toBe(false);
    });
  });

  it("clears cached runtime_owner_user_id when issue:updated omits it on reset", () => {
    qc.setQueryData(issueKeys.detail(WS_ID, ISSUE_ID), {
      ...otherIssue,
      id: ISSUE_ID,
      revision: 7,
      runtime_owner_user_id: "user-bob",
    });

    onIssueUpdated(
      qc,
      WS_ID,
      { id: ISSUE_ID, revision: 8, creator_id: "user-alice" },
      { runtimeOwnerChanged: true },
    );
    expect(qc.getQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID))?.runtime_owner_user_id).toBeNull();

    qc.setQueryData(issueKeys.detail(WS_ID, ISSUE_ID), {
      ...otherIssue,
      id: ISSUE_ID,
      revision: 9,
      runtime_owner_user_id: "user-bob",
    });
    // Full snapshot omitting runtime_owner_user_id (even without runtimeOwnerChanged) still clears it.
    onIssueUpdated(qc, WS_ID, {
      id: ISSUE_ID,
      revision: 10,
      creator_id: "user-alice",
    });
    expect(qc.getQueryData<Issue>(issueKeys.detail(WS_ID, ISSUE_ID))?.runtime_owner_user_id).toBeNull();
  });
});
