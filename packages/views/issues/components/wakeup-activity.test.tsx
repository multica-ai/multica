import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderHook } from "@testing-library/react";
import type { TimelineEntry } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import { getTestResources } from "../../test/i18n";
import { useT } from "../../i18n";
import { useWakeupText } from "./wakeup-presentation";
import { formatWakeupActivity, wakeupActivityChip } from "./wakeup-activity";

vi.mock("./wakeup-condition-names", () => ({
  useConditionNames: () => ({ status: (key: string) => key, label: () => undefined, property: () => undefined, actor: (_type: string, id: string) => id }),
}));
vi.mock("../../common/use-viewing-timezone", () => ({ useViewingTimezone: () => "UTC" }));

const names: Record<string, string> = { a: "Emacs", u: "Jiayuan", g: "Grok" };
const getActorName = (_type: string, id: string) => names[id] ?? id;
const entry = (action: string, details: Record<string, unknown>, patch: Partial<TimelineEntry> = {}): TimelineEntry =>
  ({ type: "activity", id: action, actor_type: "system", actor_id: "", action, details, created_at: "2026-09-24T00:00:00Z", ...patch }) as TimelineEntry;
const reply = { id: "w", kind: "event", mode: "once", event_types: ["comment.created"], agent_id: "a", filter_actor_type: "member", filter_actor_id: "u", created_by: "u" };
const at = { id: "w-at", kind: "at", mode: "once", next_fire_at: "2026-09-24T00:00:00Z", agent_id: "a", created_by: "u" };
const hourly = { id: "w-hourly", kind: "every", mode: "continuous", interval_seconds: 3600, agent_id: "a", created_by: "u" };

function helpers() {
  const { result } = renderHook(() => ({ t: useT("issues").t, text: useWakeupText() }), {
    wrapper: ({ children }) => (
      <I18nProvider locale="zh-Hans" resources={getTestResources("zh-Hans")}>
        {children}
      </I18nProvider>
    ),
  });
  return result.current;
}

describe("wakeup timeline entries", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-09-23T10:00:00Z"));
  });
  afterEach(() => vi.useRealTimers());

  it("reads each entry as one sentence", () => {
    const { t, text } = helpers();
    const read = (e: TimelineEntry) => formatWakeupActivity(e, t, text, getActorName);
    expect(read(entry("wakeup_created", { wakeup: reply }, { actor_type: "agent", actor_id: "a" }))).toBe(
      "添加了唤醒：当此任务有新评论时（由 Jiayuan 触发） · 唤醒 Emacs",
    );
    expect(read(entry("wakeup_created", { wakeup: at }))).toBe(
      "为 Emacs 添加了唤醒：9月24日 00:00",
    );
    expect(read(entry("wakeup_created", { wakeup: hourly }))).toBe(
      "为 Emacs 添加了唤醒：每小时",
    );
    expect(read(entry("wakeup_triggered", { wakeup: { ...reply, condition: { type: "pull_request", event: "checks_finished" } } }))).toBe(
      "当关联 PR 的 CI 结束时，唤醒了 Emacs",
    );
    expect(read(entry("wakeup_triggered", { wakeup: { ...reply, condition: { type: "pull_request", event: "conflicts" } } }))).toBe(
      "当关联 PR 出现合并冲突时，唤醒了 Emacs",
    );
    expect(read(entry("wakeup_triggered", { wakeup: reply, events: ["wakeup.manual"], actor_type: "member", actor_id: "u" }))).toBe(
      "Jiayuan 立即唤醒了 Emacs",
    );
    expect(read(entry("wakeup_triggered", { rule: "blockers_done", target_type: "agent", target_id: "a", outcome: "woke" }))).toBe(
      "等待的任务已结束，唤醒了 Emacs",
    );
    expect(read(entry("wakeup_triggered", { rule: "child_done", stage: 1, total: 2, target_type: "agent", target_id: "a", outcome: "woke" }))).toBe(
      "第 1 阶段的 2 个子任务已全部结束，唤醒了 Emacs",
    );
    expect(read(entry("wakeup_triggered", { rule: "child_done", total: 3, target_type: "member", target_id: "u", outcome: "notified" }))).toBe(
      "3 个子任务已全部结束，已通知 Jiayuan",
    );
    expect(read(entry("wakeup_triggered", { rule: "child_done", total: 3, target_type: "member", target_id: "u", outcome: "notified", reason: "invocation_not_allowed" }))).toBe(
      "3 个子任务已全部结束，未唤醒智能体，已通知 Jiayuan",
    );
    const delivered = { rule: "child_done", timing: "delivered", target_type: "agent", target_id: "a", outcome: "woke" };
    expect(read(entry("wakeup_triggered", { ...delivered, total: 3, undelivered: 0 }))).toBe("3 个子任务已全部交付，唤醒了 Emacs");
    expect(read(entry("wakeup_triggered", { ...delivered, total: 3, undelivered: 1 }))).toBe(
      "3 个子任务已停下，其中 1 个没有交付，唤醒了 Emacs",
    );
    expect(read(entry("wakeup_triggered", { ...delivered, total: 1, undelivered: 0 }))).toBe("子任务已交付，唤醒了 Emacs");
    expect(read(entry("wakeup_triggered", { ...delivered, total: 1, undelivered: 1 }))).toBe("子任务已停下，但没有交付，唤醒了 Emacs");
    expect(read(entry("wakeup_instruction_updated", { rule: "child_done" }, { actor_type: "member", actor_id: "u" }))).toBe(
      "修改了唤醒指令",
    );
    expect(read(entry("wakeup_triggered", { rule: "child_done", total: 3, target_type: "agent", target_id: "a", outcome: "merged" }))).toBe(
      "3 个子任务已全部结束，并入了 Emacs 待开始的运行",
    );
    expect(read(entry("wakeup_triggered", { rule: "child_done", stage: 2, total: 1, outcome: "none" }))).toBe(
      "第 2 阶段的子任务已结束",
    );
    expect(read(entry("wakeup_triggered", { rule: "child_done", stage: 1, total: 2, target_type: "agent", target_id: "a", outcome: "acknowledged" }))).toBe(
      "第 1 阶段的 2 个子任务已全部结束，Emacs 正在处理，未重复唤醒",
    );
    expect(read(entry("wakeup_triggered", { rule: "child_done", total: 1, target_type: "agent", target_id: "a", outcome: "none", reason: "project_access_blocked" }))).toBe(
      "子任务已结束，因无项目访问权限未唤醒 Emacs",
    );
    expect(read(entry("wakeup_triggered", { wakeup: reply, outcome: "merged" }))).toBe(
      "当此任务有新评论时（由 Jiayuan 触发），并入了 Emacs 待开始的运行",
    );
    expect(read(entry("wakeup_triggered", { wakeup: reply, outcome: "acknowledged" }))).toBe(
      "当此任务有新评论时（由 Jiayuan 触发），由 Emacs 自己触发，未重复唤醒",
    );
    expect(read(entry("wakeup_timed_out", { wakeup: reply, woke: true }))).toContain("唤醒了 Emacs 处理超时");
    expect(read(entry("wakeup_paused", { wakeup: reply, reason: "loop" }))).toBe("已暂停：与其他唤醒规则互相触发");
    expect(read(entry("wakeup_checkin", { wakeup: reply, note: "进度 72%" }, { actor_type: "agent", actor_id: "g", coalesced_count: 3 }))).toBe(
      "静默检查 3 次 · 最近一次：进度 72%",
    );
    expect(read(entry("wakeup_disabled", { wakeup: reply }, { actor_type: "member", actor_id: "u" }))).toBe(
      "停用了唤醒规则：当此任务有新评论时（由 Jiayuan 触发） · 唤醒 Emacs",
    );
    expect(read(entry("wakeup_enabled", { wakeup: reply }, { actor_type: "member", actor_id: "u" }))).toBe(
      "启用了唤醒规则：当此任务有新评论时（由 Jiayuan 触发） · 唤醒 Emacs",
    );
    expect(read(entry("wakeup_deleted", { wakeup: reply }, { actor_type: "member", actor_id: "u" }))).toBe(
      "删除了唤醒规则：当此任务有新评论时（由 Jiayuan 触发） · 唤醒 Emacs",
    );
  });

  it("distinguishes calendar markers in rule labels and creation activity", () => {
    const { t, text } = helpers();
    const cases: ["none" | "workday" | "holiday" | undefined, string, string][] = [
      [undefined, "37 6 * * 1-5", "周一至周五"],
      ["none", "37 6 * * 1-5", "周一至周五"],
      ["workday", "37 6 * * 1-5", "工作日（含调休）"],
      ["holiday", "37 6 * * *", "节假日（含调休）"],
    ];
    for (const [calendar, cron_expression, label] of cases) {
      const wakeup = { ...hourly, kind: "cron" as const, mode: "continuous" as const, calendar, cron_expression, timezone: "UTC" };
      const expected = `06:37 · ${label}`;
      expect(text.trigger({ ...wakeup, issue_id: "", agent_name: "Emacs", event_types: [], filter_task_id: null, next_fire_at: null })).toBe(expected);
      expect(formatWakeupActivity(entry("wakeup_created", { wakeup }), t, text, getActorName)).toBe(
        `为 Emacs 添加了唤醒：${expected}`,
      );
    }
  });

  it("does not repeat \"wake\" when a time rule is added", () => {
    const { t, text } = helpers();
    const read = (e: TimelineEntry) => formatWakeupActivity(e, t, text, getActorName);
    const at = { ...reply, kind: "at", event_types: [], next_fire_at: "2026-10-21T09:00:00Z" };
    const hourly = { ...reply, kind: "every", mode: "continuous", event_types: [], interval_seconds: 3600 };
    expect(read(entry("wakeup_created", { wakeup: at }))).toBe("为 Emacs 添加了唤醒：10月21日 09:00");
    expect(read(entry("wakeup_created", { wakeup: hourly }))).toBe("为 Emacs 添加了唤醒：每小时");
  });

  it("tags an entry with the rule it came from", () => {
    const { t, text } = helpers();
    const chip = (e: TimelineEntry) => wakeupActivityChip(e, t, text, getActorName);
    expect(chip(entry("wakeup_triggered", { rule: "child_done" }))).toBe("系统规则");
    expect(chip(entry("wakeup_triggered", { wakeup: reply }))).toBe("Jiayuan 创建");
    expect(chip(entry("wakeup_triggered", { wakeup: { ...reply, created_by_agent_id: "a" } }))).toBe("Emacs 创建");
    expect(chip(entry("wakeup_checkin", { wakeup: reply, note: "无变化" }))).toBe("当此任务有新评论时（由 Jiayuan 触发）");
    expect(chip(entry("wakeup_checkin", { wakeup: reply, note: "无变化", triggered_by_type: "member", triggered_by_id: "u" }))).toBe(
      "Jiayuan 立即唤醒 · 当此任务有新评论时（由 Jiayuan 触发）",
    );
    expect(chip(entry("wakeup_created", { wakeup: reply }))).toBeNull();
  });

});
