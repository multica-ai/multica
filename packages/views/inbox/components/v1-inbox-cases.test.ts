// @vitest-environment node
import { describe, expect, it } from "vitest";
import { deduplicateInboxItems } from "@multica/core/inbox/queries";
import type { AgentTask, InboxItem, InboxItemType, IssueWaitingSummaryRow } from "@multica/core/types";
import type { IssueActivityState } from "../../issues/surface/activity";
import {
  buildV1InboxPlacement,
  buildV1WaitingEntries,
  buildV1WorkingEntries,
  countV1InboxUnread,
  partitionV1InboxItems,
  presentV1InboxItem,
  v1OpenQuestionMarks,
  type V1InboxPlacementInput,
} from "./v1-inbox-sections";

/**
 * What happens on an issue with agents on it, and where the viewer finds it in
 * the Multica 1.0 Inbox (MUL-12054). Each case is one issue: the notifications
 * it has, whether an agent runs or waits on it, and the single list it is in.
 */
type Shown = "Needs me" | "Updates" | "Working" | "Waiting";

type Run = "me" | "other" | "earlier" | "handoff" | "earlier handoff" | "handoff, older server" | "retry" | "earlier retry";

interface Case {
  name: string;
  items: Partial<InboxItem>[];
  /**
   * Active runs. `me` asked for it after the notifications, `other` is anyone
   * else's. `handoff` is a new run that continues what `me` asked for after them,
   * `earlier handoff` one that continues what `me` asked for before them. The
   * same goes for an automatic `retry`, which copies its source's attribution.
   */
  runs?: Run[];
  waits?: boolean;
  shown: Shown;
  /** What the sidebar's number and dot add up to. */
  unread?: { needsMe?: number; updates?: number };
  extra?: Partial<V1InboxPlacementInput>;
}

const ISSUE = "issue-1";
const at = (minute: number) => `2026-12-22T10:${String(minute).padStart(2, "0")}:00Z`;

const notification = (over: Partial<InboxItem>, index: number): InboxItem => ({
  id: `item-${index}`,
  workspace_id: "ws-1",
  recipient_type: "member",
  recipient_id: "me",
  actor_type: "agent",
  actor_id: "agent-1",
  type: "new_comment",
  severity: "info",
  issue_id: ISSUE,
  title: "Issue",
  body: null,
  issue_status: null,
  read: false,
  archived: false,
  created_at: at(index),
  details: null,
  ...over,
});

const EARLIER = "2026-12-22T09:00:00Z";
const REQUESTED_AT: Partial<Record<Run, string>> = {
  handoff: at(25),
  "earlier handoff": EARLIER,
  retry: at(25),
  "earlier retry": EARLIER,
};

const run = (who: Run, index: number): AgentTask => ({
  id: `task-${index}`,
  agent_id: "agent-1",
  runtime_id: "rt-1",
  issue_id: ISSUE,
  status: "running",
  priority: 0,
  dispatched_at: null,
  started_at: null,
  completed_at: null,
  result: null,
  error: null,
  created_at: who === "earlier" ? EARLIER : at(30),
  attribution: {
    source: who.includes("handoff") ? "delegation" : "direct_human",
    precise: true,
    requested_at: REQUESTED_AT[who],
    retry_of_task_id: who.includes("retry") ? "task-failed" : undefined,
    originator: { id: who === "other" ? "someone-else" : "me", name: "Someone" },
  },
});

function look({ items, runs = [], waits = false, extra }: Omit<Case, "name" | "shown" | "unread">) {
  const raw = items.map(notification);
  const activityByIssueId = new Map<string, IssueActivityState>(
    runs.length > 0
      ? [[ISSUE, { isWorking: true, isQueued: false, runningTasks: runs.map(run), queuedTasks: [] }]]
      : [],
  );
  const waitingByIssueId = new Map(
    waits ? [[ISSUE, { issue_id: ISSUE, created_at: at(40) } as IssueWaitingSummaryRow]] : [],
  );
  const placement = buildV1InboxPlacement({
    items: raw,
    activityByIssueId,
    waitingIssueIds: new Set(waitingByIssueId.keys()),
    pendingAppRequests: [],
    ...extra,
  });
  const rows = deduplicateInboxItems(raw);
  const split = partitionV1InboxItems(rows, placement);
  const scope = { subscribedIssueIds: new Set([ISSUE]), snoozedIssueIds: new Set<string>() };
  const working = buildV1WorkingEntries({
    workingInboxItems: split.working,
    activityByIssueId,
    excludedIssueIds: new Set([...split.needsMe, ...split.updates].flatMap((item) => item.issue_id ?? [])),
    includeSubscribedActive: true,
    ...scope,
  });
  const waiting = buildV1WaitingEntries({ waitingByIssueId, inboxItems: rows, placement, ...scope });
  const shown: Shown[] = [
    ...split.needsMe.map(() => "Needs me" as const),
    ...split.updates.map(() => "Updates" as const),
    ...working.map(() => "Working" as const),
    ...waiting.map(() => "Waiting" as const),
  ];
  return { shown, unread: countV1InboxUnread(rows, placement) };
}

const QUESTION = { type: "agent_question", severity: "action_required" } as const;
/** The viewer commented to put an agent to work after the question. */
const ASIDE = { ...QUESTION, settled_at: at(20) };
const FOLLOW_UP = { type: "question_follow_up", severity: "action_required", read: true } as const;
const RESULT = { details: { squad_result: "true" } };
const APPROVED_WAITING_FOR_CI = { details: { squad_result: "true", request_waiting: "true" } };

const CASES: Case[] = [
  // Closing an issue retires ordinary follow-ups only once the whole row is read.
  { name: "a read mention on a finished issue", items: [{ type: "mentioned", issue_status: "done", read: true }], shown: "Updates" },
  { name: "a read assignment on a cancelled issue", items: [{ type: "issue_assigned", issue_status: "cancelled", read: true }], shown: "Updates" },
  { name: "a custom completion status while another agent runs", items: [{ type: "task_failed", issue_status: "shipped", read: true }], extra: { categoryOf: () => "done" }, runs: ["other"], shown: "Updates" },
  { name: "a read follow-up on a finished issue with a wait", items: [{ ...FOLLOW_UP, issue_status: "done" }], waits: true, shown: "Updates" },
  { name: "an unread mention on a finished issue", items: [{ type: "mentioned", issue_status: "done" }], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "a read mention followed by unread news on a finished issue", items: [{ type: "mentioned", issue_status: "done", read: true }, { issue_status: "done" }], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "a finished issue with only archived unread news", items: [{ archived: true }, { type: "mentioned", issue_status: "done", read: true }], shown: "Updates" },
  { name: "an open mention just marked read", items: [{ type: "mentioned", issue_status: "done", read: true }], extra: { openRow: { key: ISSUE, section: "needs_me" } }, shown: "Needs me" },
  { name: "a read question on a cancelled issue", items: [{ ...QUESTION, read: true, issue_status: "cancelled" }], shown: "Needs me" },
  { name: "a pending approval on a finished issue", items: [{ type: "mentioned", issue_status: "done", read: true }], extra: { pendingAppRequests: [{ id: "req", issue_id: ISSUE, status: "pending", can_decide: true }] }, shown: "Needs me" },
  { name: "an old read mention on an open issue", items: [{ type: "mentioned", read: true, issue_status: "in_progress", created_at: "2025-01-01T00:00:00Z" }], shown: "Needs me" },

  // Something only the viewer can settle: Needs me, until they do.
  { name: "an agent asks a question while another one runs", items: [QUESTION], runs: ["other"], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "the question was opened, not answered", items: [{ ...QUESTION, read: true }], runs: ["other"], shown: "Needs me" },
  { name: "a newer answer lands on top of an open question", items: [QUESTION, RESULT], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "an agent @mentions the viewer to merge, then waits for the merge", items: [{ type: "mentioned" }], waits: true, shown: "Needs me", unread: { needsMe: 1 } },
  { name: "the mention was opened, not handled", items: [{ type: "mentioned", read: true }], runs: ["other"], shown: "Needs me" },
  { name: "a teammate @mentions the viewer while an agent runs", items: [{ type: "mentioned", actor_type: "member" }], runs: ["other"], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "the viewer's agent @mentions them and hands over to a reviewer", items: [{ type: "mentioned" }], runs: ["earlier handoff"], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "the viewer's agent @mentions them, fails and is retried automatically", items: [{ type: "mentioned" }], runs: ["earlier retry"], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "a handoff from a server that does not say when it was asked for", items: [{ type: "mentioned", read: true }], runs: ["handoff, older server"], shown: "Needs me" },
  { name: "a run fails while another agent goes on", items: [{ type: "task_failed" }], runs: ["other"], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "the issue is handed to the viewer before the agent's run ends", items: [{ type: "issue_assigned" }], runs: ["other"], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "every sub-issue of the viewer's issue is done", items: [{ type: "children_done" }], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "an issue comes back from a snooze", items: [{ ...RESULT, read: true, snoozed_until: at(20) }], runs: ["other"], shown: "Needs me" },
  { name: "creating an issue in the background failed", items: [{ type: "quick_create_failed", issue_id: null }], shown: "Needs me", unread: { needsMe: 1 } },

  { name: "dismissed without answering", items: [FOLLOW_UP], shown: "Needs me" },
  { name: "a teammate runs after dismissal", items: [FOLLOW_UP], runs: ["other"], shown: "Needs me" },
  { name: "a teammate dismissed an unread card", items: [{ ...FOLLOW_UP, read: false }], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "I started a run after dismissal", items: [FOLLOW_UP], runs: ["me"], shown: "Working" },
  { name: "a separate question is still open", items: [FOLLOW_UP, QUESTION], runs: ["me"], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "a new question after the one set aside", items: [ASIDE, { ...QUESTION, created_at: at(21) }], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "a new mention after the question was set aside", items: [ASIDE, { type: "mentioned", created_at: at(21) }], runs: ["other"], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "one of two questions is answered and its agent runs", items: [{ ...QUESTION, archived: true }, QUESTION], runs: ["me"], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "a question set aside comes back from a later snooze", items: [{ ...ASIDE, snoozed_until: at(40) }, RESULT], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "a server that does not record questions set aside", items: [QUESTION, RESULT], runs: ["me"], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "an app approval from before the viewer put an agent to work", items: [{ type: "app_action_requested", settled_at: at(20) }], extra: { pendingAppRequests: undefined }, runs: ["me"], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "a new mention after the settled one", items: [{ type: "mentioned", settled_at: at(1) }, { type: "mentioned" }], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "a settled issue comes back from a later snooze", items: [{ type: "mentioned", settled_at: at(10), snoozed_until: at(20) }], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "a snooze ends in the same second, after the reply", items: [{ type: "mentioned", settled_at: "2026-12-22T10:20:00.100Z", snoozed_until: "2026-12-22T10:20:00.900Z" }], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "the settled time is unreadable", items: [{ type: "mentioned", settled_at: "soon" }], shown: "Needs me", unread: { needsMe: 1 } },
  { name: "the snooze ends while the run asked for before it goes on", items: [{ type: "mentioned", snoozed_until: at(40) }], runs: ["me"], shown: "Needs me", unread: { needsMe: 1 } },

  // Finished, or simply news: shown once in Updates.
  { name: "the agent answers what the viewer asked instead of answering the question", items: [ASIDE, RESULT], shown: "Updates", unread: { updates: 1 } },
  { name: "the same, read", items: [{ ...ASIDE, read: true }, { ...RESULT, read: true }], shown: "Updates" },
  { name: "the same while another agent still runs", items: [ASIDE, RESULT], runs: ["other"], shown: "Updates", unread: { updates: 1 } },
  { name: "a question set aside whose run ended without a word", items: [{ ...ASIDE, read: true }], shown: "Updates" },
  { name: "a question set aside after its snooze ended", items: [{ ...ASIDE, snoozed_until: at(10) }], shown: "Updates", unread: { updates: 1 } },
  { name: "the agent answers what the viewer replied to an earlier mention", items: [{ type: "mentioned", read: true, settled_at: at(1) }, RESULT], shown: "Updates", unread: { updates: 1 } },
  { name: "an assignment and a failure settled by a new run that is over", items: [{ type: "issue_assigned", settled_at: at(20) }, { type: "task_failed", settled_at: at(20) }], shown: "Updates", unread: { updates: 1 } },
  { name: "a reply in the same second, after the snooze ended", items: [{ type: "mentioned", snoozed_until: "2026-12-22T10:20:00.100Z", settled_at: "2026-12-22T10:20:00.900Z" }], shown: "Updates", unread: { updates: 1 } },
  { name: "a followed handoff becomes the result after the viewer started another run", items: [{ ...RESULT, result_at: at(40) }], runs: ["me"], shown: "Updates", unread: { updates: 1 } },
  { name: "a followed handoff becomes the result before the run the viewer asked for is queued", items: [{ ...RESULT, result_at: at(20) }], runs: ["me"], shown: "Updates", unread: { updates: 1 } },
  { name: "a followed handoff becomes the result before the run the viewer asked for is queued, then handed over", items: [{ ...RESULT, result_at: at(20) }], runs: ["handoff"], shown: "Updates", unread: { updates: 1 } },
  { name: "a followed handoff becomes the result before the run the viewer asked for is queued, then retried", items: [{ ...RESULT, result_at: at(20) }], runs: ["retry"], shown: "Updates", unread: { updates: 1 } },
  { name: "a followed handoff becomes the result while work the viewer asked for before it was handed over", items: [{ ...RESULT, result_at: at(40) }], runs: ["handoff"], shown: "Updates", unread: { updates: 1 } },
  { name: "the time it became the result is unreadable", items: [{ ...RESULT, result_at: "soon" }], shown: "Updates", unread: { updates: 1 } },
  { name: "the viewer replied after the snooze ended", items: [{ type: "mentioned", snoozed_until: at(10), settled_at: at(20) }], shown: "Updates", unread: { updates: 1 } },
  { name: "the agent is done and nothing else runs", items: [RESULT], shown: "Updates", unread: { updates: 1 } },
  { name: "the finished result was read", items: [{ ...RESULT, read: true }], shown: "Updates" },
  { name: "one of three agents asked separately is done, the others still run", items: [RESULT], runs: ["other", "earlier"], shown: "Updates", unread: { updates: 1 } },
  { name: "one of them is done, another waits for CI", items: [APPROVED_WAITING_FOR_CI, RESULT], waits: true, shown: "Updates", unread: { updates: 1 } },
  { name: "the same two the other way round", items: [RESULT, APPROVED_WAITING_FOR_CI], waits: true, shown: "Updates", unread: { updates: 1 } },
  { name: "a teammate comments while an agent runs", items: [{ actor_type: "member" }], runs: ["other"], shown: "Updates", unread: { updates: 1 } },
  { name: "a report waited for something that never came", items: [APPROVED_WAITING_FOR_CI], shown: "Updates", unread: { updates: 1 } },
  { name: "a report from a server that does not mark waits", items: [RESULT], waits: true, shown: "Updates", unread: { updates: 1 } },

  // An agent is on it and nothing is new for the viewer.
  { name: "the viewer put an agent to work instead of answering", items: [ASIDE], runs: ["me"], shown: "Working" },
  { name: "the same with several questions", items: [ASIDE, ASIDE], runs: ["me"], shown: "Working" },
  { name: "the result was read and another agent still runs", items: [{ ...RESULT, read: true }], runs: ["other"], shown: "Working" },
  { name: "the viewer asked for more after the result", items: [RESULT], runs: ["me"], shown: "Working" },
  { name: "the viewer asked for more after a handoff became the result", items: [{ ...RESULT, result_at: at(20), settled_at: at(22) }], runs: ["me"], shown: "Working" },
  { name: "the viewer asked for more after a handoff became the result, and it was handed over", items: [{ ...RESULT, result_at: at(20), settled_at: at(22) }], runs: ["handoff"], shown: "Working" },
  { name: "the viewer asked for more after a handoff became the result, and it was retried", items: [{ ...RESULT, result_at: at(20), settled_at: at(22) }], runs: ["retry"], shown: "Working" },
  { name: "the viewer started a new run after a failure", items: [{ type: "task_failed" }], runs: ["me"], shown: "Working" },
  { name: "the agent the viewer asked after a mention hands over to a reviewer", items: [{ type: "mentioned", read: true }], runs: ["handoff"], shown: "Working" },
  { name: "the run the viewer asked for after a mention is retried automatically", items: [{ type: "mentioned", read: true }], runs: ["retry"], shown: "Working" },
  { name: "agents hand over to each other, followed live", items: [{ details: { squad_handoff: "true" } }], runs: ["other"], shown: "Working" },
  { name: "a failed run is picked up by the leader, followed live", items: [{ type: "task_failed", details: { squad_handoff: "true" } }], runs: ["other"], shown: "Working" },
  { name: "a result the viewer asked more about, picked up by another agent", items: [{ ...RESULT, settled_at: at(20) }], runs: ["other"], shown: "Working" },
  { name: "the status moves while an agent runs", items: [{ type: "status_changed" }], runs: ["other"], shown: "Working" },
  { name: "CI finished and the agent is back on it", items: [APPROVED_WAITING_FOR_CI], runs: ["other"], shown: "Working" },

  // An agent stopped until something happens and starts again by itself.
  { name: "approved, waiting for CI", items: [APPROVED_WAITING_FOR_CI], waits: true, shown: "Waiting" },
  { name: "the same after opening it", items: [{ ...APPROVED_WAITING_FOR_CI, read: true }], waits: true, shown: "Waiting" },
  { name: "the status moved before the agent started to wait", items: [{ type: "status_changed" }], waits: true, shown: "Waiting" },
  { name: "nothing in the Inbox, the agent waits on a followed issue", items: [], waits: true, shown: "Waiting" },
];

describe("where an issue shows in the Multica 1.0 Inbox", () => {
  it.each(CASES.map((given) => [given.name, given.shown, given] as const))("%s → %s", (_name, shown, { unread, ...given }) => {
    expect(look(given)).toEqual({ shown: [shown], unread: { needsMe: 0, updates: 0, ...unread } });
  });

  it("does not take someone else's new run, or the viewer's earlier one, for asking again", () => {
    expect(look({ items: [RESULT], runs: ["other"] }).shown).toEqual(["Updates"]);
    expect(look({ items: [RESULT], runs: ["earlier"] }).shown).toEqual(["Updates"]);
    // A run alone does not set a question aside: answering another one starts one too.
    expect(look({ items: [QUESTION], runs: ["me"] }).shown).toEqual(["Needs me"]);
    expect(look({ items: [QUESTION], runs: ["handoff"] }).shown).toEqual(["Needs me"]);
  });

  it("keeps the open row in its section until the viewer leaves it", () => {
    const read = { ...RESULT, read: true };
    const open = (section: "needs_me" | "updates") => ({ extra: { openRow: { key: ISSUE, section } } });

    // Opening a result reads it. It moves on to Working or Waiting afterwards.
    expect(look({ items: [read], runs: ["other"], ...open("updates") }).shown).toEqual(["Updates"]);
    expect(look({ items: [read], waits: true, ...open("updates") }).shown).toEqual(["Updates"]);
    // Asking for more moves it at once: the viewer sees the run start.
    expect(look({ items: [read], runs: ["me"], ...open("updates") }).shown).toEqual(["Working"]);
    // It can still turn into something to do.
    expect(look({ items: [read, QUESTION], ...open("updates") }).shown).toEqual(["Needs me"]);
  });

  it("keeps an archived row that is still open where it was", () => {
    const kept = { ...notification(RESULT, 1), archived: true };
    const place = (section: "needs_me" | "updates") =>
      partitionV1InboxItems(
        [kept],
        buildV1InboxPlacement({ items: [], activityByIssueId: new Map(), openRow: { key: ISSUE, section } }),
      );
    expect(place("needs_me").needsMe).toEqual([kept]);
    expect(place("updates").updates).toEqual([kept]);
  });

  it("goes by severity for a type only a newer server knows", () => {
    const type = "something_new" as InboxItemType;
    expect(look({ items: [{ type, severity: "action_required" }] }).shown).toEqual(["Needs me"]);
    expect(look({ items: [{ type, severity: "info" }] }).shown).toEqual(["Updates"]);
  });
});

/** Which notification an issue's row shows, and so where it opens (MUL-12153). */
describe("the notification a row presents", () => {
  const present = (items: Partial<InboxItem>[], extra: Partial<V1InboxPlacementInput> = {}) => {
    const raw = items.map(notification);
    const placement = buildV1InboxPlacement({ items: raw, activityByIssueId: new Map(), pendingAppRequests: [], ...extra });
    return presentV1InboxItem([...raw].reverse(), placement).id;
  };
  const APPROVAL = { type: "app_action_requested", details: { request_id: "request-1" } } as const;
  const pending = { id: "request-1", issue_id: ISSUE, status: "pending", can_decide: true };

  it.each<[string, Partial<InboxItem>[], string]>([
    ["the newest of several updates", [{}, {}, {}], "item-2"],
    ["a question over a later comment", [{}, QUESTION, {}], "item-1"],
    ["a question over a later mention", [QUESTION, { type: "mentioned" }], "item-0"],
    ["the newest open question", [QUESTION, QUESTION, {}], "item-1"],
    ["a mention over a later comment", [{ type: "mentioned" }, {}], "item-0"],
    ["a failed run over a later comment", [{ type: "task_failed" }, {}], "item-0"],
    ["the newest thing to act on", [{ type: "task_failed" }, { type: "mentioned" }, {}], "item-1"],
    ["the newest again once what it asked is settled", [{ type: "mentioned", settled_at: at(20) }, {}], "item-1"],
    ["the newest again once the question is set aside", [ASIDE, {}], "item-1"],
    ["a new question over the one set aside", [ASIDE, {}, QUESTION, {}], "item-2"],
    ["a comment over a later live handoff's question", [{}, { ...QUESTION, details: { squad_handoff: "true" } }, {}], "item-2"],
  ])("is %s", (_name, items, shown) => {
    expect(present(items)).toBe(shown);
  });

  it("is an app request only while it can still be answered", () => {
    const items = [APPROVAL, { type: "mentioned" } as const, {}];
    expect(present(items, { pendingAppRequests: [pending] })).toBe("item-0");
    expect(present(items, { pendingAppRequests: [{ ...pending, status: "approved" }] })).toBe("item-1");
    expect(present(items, { pendingAppRequests: [{ ...pending, can_decide: false }] })).toBe("item-1");
    expect(present(items, { pendingAppRequests: undefined })).toBe("item-0");
  });

  it("is the newest again once a new run took over what it asked", () => {
    const activityByIssueId = new Map<string, IssueActivityState>([
      [ISSUE, { isWorking: true, isQueued: false, runningTasks: [run("me", 1)], queuedTasks: [] }],
    ]);
    expect(present([{ type: "mentioned" }, {}], { activityByIssueId })).toBe("item-1");
  });
});

/** The questions an Updates row says are still open (MUL-12436). */
describe("the open questions a row is marked with", () => {
  const mark = (...items: Partial<InboxItem>[]) => {
    const raw = items.map(notification);
    const placement = buildV1InboxPlacement({ items: raw, activityByIssueId: new Map(), pendingAppRequests: [] });
    const row = presentV1InboxItem([...raw].reverse(), placement);
    return v1OpenQuestionMarks([row], placement).get(row.id);
  };

  it.each<[string, Partial<InboxItem>[], number | undefined]>([
    ["the question set aside", [ASIDE, RESULT], 1],
    ["every one of them, read or not", [ASIDE, { ...ASIDE, read: true }, RESULT], 2],
    ["nothing once it is answered or archived", [{ ...ASIDE, archived: true }, RESULT], undefined],
    ["nothing once it is dismissed", [{ ...FOLLOW_UP, settled_at: at(20) }, RESULT], undefined],
    ["nothing for a handoff's question", [{ ...ASIDE, details: { squad_handoff: "true" } }, RESULT], undefined],
    ["nothing when the row shows the only question", [RESULT, ASIDE], undefined],
    ["both when the row shows one of two", [ASIDE, RESULT, ASIDE], 2],
  ])("counts %s", (_name, items, count) => {
    expect(mark(...items)).toBe(count);
  });
});
