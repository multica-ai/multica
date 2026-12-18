// @vitest-environment node
import { afterEach, describe, expect, it } from "vitest";
import type { TimelineEntry } from "@multica/core/types";

import { formatActivity } from "./format-activity";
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
});

// The round limit a redirect hit is configurable and
// recorded on the row; rows from before that fall back to 3, as on web.
describe("formatActivity squad handoff round limit", () => {
  afterEach(async () => {
    await i18n.changeLanguage("en");
  });

  it("shows the recorded limit and falls back to 3", async () => {
    await i18n.changeLanguage("en");
    const f = (details: Record<string, unknown>) =>
      formatActivity(entry("squad_handoff", { kind: "leader", reason: "round_limit", to_type: "agent", to_id: "a1", ...details }), noActor);
    const expected = (limit: number) => i18n.t("issues:activity.squad_handoff_reason_round_limit", { limit });
    expect(f({ limit: "30" })).toContain(expected(30));
    expect(f({})).toContain(expected(3));
    expect(expected(30)).not.toBe(expected(3));
  });
});
