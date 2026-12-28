// @vitest-environment node
import { afterEach, describe, expect, it } from "vitest";
import type { TimelineEntry } from "@multica/core/types";

import { formatActivity, formatWakeupActivityChip } from "./format-activity";
import { i18n } from "./i18n/singleton";

const noActor = () => "";

function entry(action: string, details: Record<string, unknown>): TimelineEntry {
  return {
    type: "activity",
    id: "a1",
    actor_type: "member",
    actor_id: "m1",
    created_at: "2026-09-24T00:00:00Z",
    action,
    details,
  };
}

describe("formatActivity duplicate marks (MUL-7349)", () => {
  afterEach(async () => {
    await i18n.changeLanguage("en");
  });

  it("keeps the English copy web uses", async () => {
    await i18n.changeLanguage("en");
    const f = (action: string, details: Record<string, unknown>) =>
      formatActivity(entry(action, details), noActor);

    expect(f("duplicate_marked", { original_identifier: "MUL-1" })).toBe(
      "marked this issue as a duplicate of MUL-1",
    );
    expect(
      f("duplicate_unmarked", {
        original_identifier: "MUL-1",
        reason: "original_deleted",
      }),
    ).toBe("removed the duplicate mark, MUL-1 was deleted");
    expect(
      f("duplicate_unmarked", { original_identifier: "MUL-1", to: "todo" }),
    ).toBe("unmarked this issue as a duplicate of MUL-1 and moved it to Todo");
    expect(f("duplicate_unmarked", { original_identifier: "MUL-1" })).toBe(
      "unmarked this issue as a duplicate of MUL-1",
    );
    expect(f("duplicate_added", { duplicate_identifier: "MUL-2" })).toBe(
      "marked MUL-2 as a duplicate of this issue",
    );
    expect(f("duplicate_removed", { duplicate_identifier: "MUL-2" })).toBe(
      "unmarked MUL-2 as a duplicate of this issue",
    );
  });

  it("renders Chinese copy with the localized status label", async () => {
    await i18n.changeLanguage("zh-Hans");
    expect(
      formatActivity(
        entry("duplicate_unmarked", { original_identifier: "MUL-1", to: "todo" }),
        noActor,
      ),
    ).toBe("取消了这个任务对 MUL-1 的重复标记，并移至 待办");
    expect(
      formatActivity(entry("duplicate_added", { duplicate_identifier: "MUL-2" }), noActor),
    ).toBe("把 MUL-2 标记为这个任务的重复");
  });

  it("formats human property, relation, and run intervention activities", async () => {
    await i18n.changeLanguage("en");
    const actor = (_t: string | null | undefined, id: string | null | undefined) =>
      id === "a1" ? "Lambda" : id === "a2" ? "Emacs" : "";

    expect(formatActivity(entry("project_changed", { to_id: "p1", to_name: "Core" }), actor))
      .toBe("moved to project Core");
    expect(formatActivity(entry("label_added", { label_name: "daemon" }), actor))
      .toBe("added label daemon");
    expect(formatActivity(entry("blocker_added", { blocker_identifier: "MUL-9" }), actor))
      .toBe("added blocker MUL-9");
    expect(formatActivity(entry("pr_linked", { pr_number: "42" }), actor))
      .toBe("linked PR #42");
    expect(formatActivity(entry("task_cancelled", { agent_id: "a1" }), actor))
      .toBe("stopped Lambda\u2019s run");
    expect(formatActivity(entry("task_reassigned", { from_agent_id: "a1", to_agent_id: "a2" }), actor))
      .toBe("switched queued run from Lambda to Emacs");

    await i18n.changeLanguage("zh-Hans");
    expect(formatActivity(entry("task_cancelled", { agent_id: "a1" }), actor))
      .toBe("停止了 Lambda 的运行");
  });

  it("formats single and coalesced wakeup_checkin activities", async () => {
    await i18n.changeLanguage("en");
    expect(formatActivity(entry("wakeup_checkin", { note: "CI running" }), noActor))
      .toBe("silent check: CI running");
    expect(
      formatActivity({ ...entry("wakeup_checkin", { note: "Still green" }), coalesced_count: 3 }, noActor),
    ).toBe("3 silent checks · latest: Still green");

    await i18n.changeLanguage("zh-Hans");
    expect(formatActivity(entry("wakeup_checkin", { note: "进度 72%" }), noActor))
      .toBe("静默检查：进度 72%");
    expect(
      formatActivity({ ...entry("wakeup_checkin", { note: "进度 85%" }), coalesced_count: 3 }, noActor),
    ).toBe("静默检查 3 次 · 最近一次：进度 85%");
  });

  it("formats wakeup_triggered and wakeup source chips across en and zh-Hans", async () => {
    const actor = (_t: string | null | undefined, id: string | null | undefined) =>
      id === "a1" ? "Lambda" : id === "u1" ? "Jiayuan" : "";
    const statusWakeup = { id: "w1", kind: "event", mode: "continuous", event_types: ["issue.status_changed"], agent_id: "a1", created_by: "u1" };
    const commentWakeup = { id: "w2", kind: "event", mode: "continuous", event_types: ["comment.created"], agent_id: "a1", created_by: "u1" };
    const hourlyWakeup = { id: "w3", kind: "every", mode: "continuous", interval_seconds: 3600, agent_id: "a1", created_by: "u1" };

    await i18n.changeLanguage("zh-Hans");
    expect(formatActivity(entry("wakeup_triggered", { wakeup: statusWakeup }), actor))
      .toBe("当此任务的状态变化时，唤醒了 Lambda");
    expect(formatActivity(entry("wakeup_triggered", { wakeup: commentWakeup }), actor))
      .toBe("当此任务有新评论时，唤醒了 Lambda");
    expect(formatActivity(entry("wakeup_triggered", { wakeup: statusWakeup, events: ["wakeup.manual"], actor_type: "member", actor_id: "u1" }), actor))
      .toBe("Jiayuan 立即唤醒了 Lambda");
    expect(formatWakeupActivityChip(entry("wakeup_checkin", { wakeup: statusWakeup, note: "无变化" }), actor))
      .toBe("当此任务的状态变化时");
    expect(formatWakeupActivityChip(entry("wakeup_checkin", { wakeup: commentWakeup, note: "常规讨论" }), actor))
      .toBe("当此任务有新评论时");
    expect(formatWakeupActivityChip(entry("wakeup_checkin", { wakeup: hourlyWakeup, note: "运行中" }), actor))
      .toBe("每小时");
    expect(formatWakeupActivityChip(entry("wakeup_checkin", { wakeup: statusWakeup, note: "手动检查", triggered_by_type: "member", triggered_by_id: "u1" }), actor))
      .toBe("Jiayuan 立即唤醒 · 当此任务的状态变化时");

    await i18n.changeLanguage("en");
    expect(formatActivity(entry("wakeup_triggered", { wakeup: statusWakeup }), actor))
      .toBe("When this issue's status changes · woke Lambda");
    expect(formatWakeupActivityChip(entry("wakeup_checkin", { wakeup: commentWakeup, note: "chatter" }), actor))
      .toBe("When this issue receives a new comment");
    expect(formatWakeupActivityChip(entry("wakeup_checkin", { wakeup: statusWakeup, note: "clear", triggered_by_type: "member", triggered_by_id: "u1" }), actor))
      .toBe("Jiayuan woke now · When this issue's status changes");
  });

  it("formats system wakeups (blockers_done and child_done) with exact outcomes across en, zh-Hans, and zh-Hant", async () => {
    const actor = (_t: string | null | undefined, id: string | null | undefined) =>
      id === "a1" ? "Lambda" : id === "u1" ? "Jiayuan" : "";

    await i18n.changeLanguage("zh-Hans");
    expect(formatActivity(entry("wakeup_triggered", { rule: "blockers_done", target_type: "agent", target_id: "a1", outcome: "woke" }), actor))
      .toBe("等待的任务已结束，唤醒了 Lambda");
    expect(formatActivity(entry("wakeup_triggered", { rule: "blockers_done", target_type: "member", target_id: "u1", outcome: "notified" }), actor))
      .toBe("等待的任务已结束，已通知 Jiayuan");
    expect(formatActivity(entry("wakeup_triggered", { rule: "blockers_done", outcome: "none" }), actor))
      .toBe("等待的任务已结束");
    expect(formatActivity(entry("wakeup_triggered", { rule: "child_done", stage: 1, total: 2, target_type: "member", target_id: "u1", outcome: "notified" }), actor))
      .toBe("第 1 阶段的 2 个子任务已全部结束，已通知 Jiayuan");
    expect(formatActivity(entry("wakeup_triggered", { rule: "child_done", total: 1, outcome: "none" }), actor))
      .toBe("子任务已结束");
    expect(formatActivity(entry("wakeup_triggered", { rule: "child_done", total: 1, target_type: "agent", target_id: "a1", outcome: "none", reason: "project_access_blocked" }), actor))
      .toBe("子任务已结束，因无项目访问权限未唤醒 Lambda");
    expect(formatActivity(entry("wakeup_triggered", { rule: "child_done", timing: "delivered", total: 3, undelivered: 0, target_type: "agent", target_id: "a1", outcome: "woke" }), actor))
      .toBe("3 个子任务已全部交付，唤醒了 Lambda");
    expect(formatActivity(entry("wakeup_triggered", { rule: "child_done", timing: "delivered", total: 3, undelivered: 2, target_type: "agent", target_id: "a1", outcome: "woke" }), actor))
      .toBe("3 个子任务已停下，其中 2 个没有交付，唤醒了 Lambda");
    expect(formatWakeupActivityChip(entry("wakeup_checkin", { wakeup: { id: "w-blk", kind: "event", condition: { type: "blockers_done" } }, note: "ok" }), actor))
      .toBe("当等待的任务结束时");

    await i18n.changeLanguage("zh-Hant");
    expect(formatActivity(entry("wakeup_triggered", { rule: "blockers_done", target_type: "member", target_id: "u1", outcome: "notified" }), actor))
      .toBe("等待的任務已結束，已通知 Jiayuan");
    expect(formatActivity(entry("wakeup_triggered", { rule: "child_done", stage: 2, total: 1, outcome: "none" }), actor))
      .toBe("第 2 階段的子任務已結束");

    await i18n.changeLanguage("en");
    expect(formatActivity(entry("wakeup_triggered", { rule: "blockers_done", target_type: "agent", target_id: "a1", outcome: "woke" }), actor))
      .toBe("Waiting tasks ended · woke Lambda");
    expect(formatActivity(entry("wakeup_triggered", { rule: "blockers_done", target_type: "member", target_id: "u1", outcome: "notified" }), actor))
      .toBe("Waiting tasks ended · notified Jiayuan");
    expect(formatActivity(entry("wakeup_triggered", { rule: "blockers_done", target_type: "member", target_id: "u1", outcome: "notified", reason: "invocation_not_allowed" }), actor))
      .toBe("Waiting tasks ended · agent not woken, notified Jiayuan");
    expect(formatActivity(entry("wakeup_instruction_updated", { rule: "child_done" }), actor))
      .toBe("changed the wakeup instruction");
    expect(formatActivity(entry("wakeup_triggered", { rule: "blockers_done", outcome: "none" }), actor))
      .toBe("Waiting tasks ended");
    expect(formatActivity(entry("wakeup_triggered", { rule: "child_done", total: 3, target_type: "agent", target_id: "a1", outcome: "merged" }), actor))
      .toBe("All 3 sub-issues finished · joined Lambda's waiting run");
    expect(formatWakeupActivityChip(entry("wakeup_checkin", { wakeup: { id: "w-blk", kind: "event", condition: { type: "blockers_done" } }, note: "ok" }), actor))
      .toBe("When waiting tasks end");
  });
});
