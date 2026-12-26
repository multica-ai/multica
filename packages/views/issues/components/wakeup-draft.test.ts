// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  buildWakeupInput,
  emptyWakeupDraft,
  parseRecurrenceTime,
  wakesAssigneeOnComments,
  type WakeupDraft,
} from "./wakeup-draft";

const now = new Date(2026, 8, 24, 15, 0, 0);
const draft = (patch: Partial<WakeupDraft>): WakeupDraft => ({
  ...emptyWakeupDraft("agent", "Asia/Shanghai", now),
  instruction: "Check the result",
  ...patch,
});

describe("buildWakeupInput", () => {
  it("requires a condition, an agent and bounded instructions", () => {
    expect(buildWakeupInput(draft({}), now)).toEqual({ error: "missing_condition" });
    expect(buildWakeupInput(draft({ condition: "at", agentId: "" }), now)).toEqual({ error: "missing_agent" });
    expect(buildWakeupInput(draft({ condition: "at", instruction: "  " }), now)).toEqual({ error: "instruction_invalid" });
    expect(buildWakeupInput(draft({ condition: "at", instruction: "字".repeat(4001) }), now)).toEqual({ error: "instruction_invalid" });
  });

  it("schedules a single time from a preset or a future custom time", () => {
    expect(buildWakeupInput(draft({ condition: "at", atPreset: "10m" }), now)).toEqual({
      input: { agent_id: "agent", instruction: "Check the result", kind: "at", mode: "once", at: new Date(2026, 8, 24, 15, 10).toISOString() },
    });
    const tomorrow = buildWakeupInput(draft({ condition: "at", atPreset: "tomorrow" }), now);
    expect(tomorrow).toMatchObject({ input: { at: new Date(2026, 8, 25, 9, 0).toISOString() } });
    expect(buildWakeupInput(draft({ condition: "at", atPreset: "custom", atCustom: "2026-09-24T14:00" }), now)).toEqual({ error: "future_time" });
    expect(buildWakeupInput(draft({ condition: "at", atPreset: "custom", atCustom: "" }), now)).toEqual({ error: "future_time" });
  });

  it("gives recurring checks an end date and the viewer's timezone", () => {
    const daily = buildWakeupInput(draft({ condition: "recurring", recurrence: "daily", until: "2026-09-30" }), now);
    expect(daily).toEqual({
      input: {
        agent_id: "agent", instruction: "Check the result", kind: "cron", cron_expression: "0 9 * * *",
        timezone: "Asia/Shanghai", mode: "continuous", expires_at: "2026-09-30T15:59:59.000Z",
      },
    });
    expect(buildWakeupInput(draft({ condition: "recurring", recurrence: "hourly", until: "2026-09-30" }), now)).toMatchObject({
      input: { kind: "every", interval_seconds: 3600 },
    });
    expect(buildWakeupInput(draft({ condition: "recurring", recurrence: "weekdays", until: "2026-09-30" }), now)).toMatchObject({
      input: { cron_expression: "0 9 * * 1-5" },
    });
    expect(buildWakeupInput(draft({ condition: "recurring", until: "2026-09-23" }), now)).toEqual({ error: "until_future" });
  });

  it("ends recurring checks at the end of the until day in the schedule's timezone, not the browser's", () => {
    const deviceTZ = process.env.TZ;
    const at = new Date("2026-12-21T00:00:00Z");
    const cases = [
      { device: "Asia/Shanghai", schedule: "America/Los_Angeles", end: "2026-12-24T07:59:59.000Z" },
      { device: "America/Los_Angeles", schedule: "Asia/Shanghai", end: "2026-12-23T15:59:59.000Z" },
      { device: "UTC", schedule: "Asia/Kolkata", end: "2026-12-23T18:29:59.000Z" },
    ];
    try {
      for (const { device, schedule, end } of cases) {
        process.env.TZ = device;
        expect(
          buildWakeupInput(draft({ condition: "recurring", recurrence: "daily", until: "2026-12-23", timezone: schedule }), at),
        ).toMatchObject({ input: { timezone: schedule, expires_at: end } });
      }
    } finally {
      if (deviceTZ === undefined) delete process.env.TZ;
      else process.env.TZ = deviceTZ;
    }
  });

  it("keeps the whole until day when a DST change falls on it", () => {
    const at = new Date("2026-12-21T00:00:00Z");
    const endOf = (until: string, timezone: string, recurrence: WakeupDraft["recurrence"] = "daily") => {
      const result = buildWakeupInput(draft({ condition: "recurring", recurrence, until, timezone }), at);
      return "input" in result ? result.input.expires_at : result.error;
    };
    // Spring forward at 02:00.
    expect(endOf("2027-03-14", "America/New_York")).toBe("2027-03-15T03:59:59.000Z");
    // Midnight repeats (23:00-23:59 runs twice): an hourly check at the second 23:30 still runs.
    expect(endOf("2027-04-03", "America/Santiago", "hourly")).toBe("2027-04-04T03:59:59.000Z");
    // Midnight is skipped (23:59:59 jumps to 01:00).
    expect(endOf("2027-09-04", "America/Santiago")).toBe("2027-09-05T03:59:59.000Z");
    // Half-hour DST shift.
    expect(endOf("2027-04-03", "Australia/Lord_Howe")).toBe("2027-04-03T12:59:59.000Z");
  });

  it("falls back to the browser's day for a zone this runtime does not know", () => {
    const at = new Date("2026-12-21T00:00:00Z");
    expect(
      buildWakeupInput(draft({ condition: "recurring", until: "2026-12-23", timezone: "Not/AZone" }), at),
    ).toMatchObject({ input: { expires_at: new Date(2026, 11, 23, 23, 59, 59).toISOString() } });
  });

  it("maps each recurrence and the chosen time onto cron and calendar", () => {
    const at = (recurrence: WakeupDraft["recurrence"], time: string, until = "2026-09-30") => {
      const result = buildWakeupInput(draft({ condition: "recurring", recurrence, recurrenceTime: time, until }), now);
      if (!("input" in result)) throw new Error("expected an input");
      return result.input;
    };
    expect(at("hourly", "14:30")).toMatchObject({ kind: "every", interval_seconds: 3600 });
    expect(at("hourly", "14:30").calendar).toBeFalsy();
    expect(at("daily", "14:30")).toMatchObject({ kind: "cron", cron_expression: "30 14 * * *" });
    expect(at("daily", "14:30").calendar).toBeFalsy();
    expect(at("weekdays", "08:05")).toMatchObject({ cron_expression: "5 8 * * 1-5" });
    expect(at("weekdays", "08:05").calendar).toBeFalsy();
    expect(at("workday", "09:15")).toMatchObject({
      kind: "cron", cron_expression: "15 9 * * 1-5", calendar: "workday",
    });
    expect(at("holiday", "09:15")).toMatchObject({
      kind: "cron", cron_expression: "15 9 * * *", calendar: "holiday",
    });
    expect("calendar" in at("daily", "09:00")).toBe(false);
  });

  it("defaults the recurrence time to 09:00 and rejects a malformed one back to it", () => {
    expect(emptyWakeupDraft("agent", "Asia/Shanghai").recurrenceTime).toBe("09:00");
    const daily = buildWakeupInput(draft({ condition: "recurring", recurrence: "daily", until: "2026-09-30" }), now);
    expect(daily).toMatchObject({ input: { cron_expression: "0 9 * * *" } });
    expect(parseRecurrenceTime("09:07")).toEqual({ hour: 9, minute: 7 });
    expect(parseRecurrenceTime("9:7")).toEqual({ hour: 9, minute: 7 });
    expect(parseRecurrenceTime("24:00")).toBeNull();
    expect(parseRecurrenceTime("09:60")).toBeNull();
    expect(parseRecurrenceTime("")).toBeNull();
  });

  it("waits for a reply with a deadline and a timeout action", () => {
    expect(buildWakeupInput(draft({ condition: "reply", replyActor: { type: "member", id: "user" }, waitDays: 3 }), now)).toEqual({
      input: {
        agent_id: "agent", instruction: "Check the result", kind: "event", mode: "once",
        expires_in_seconds: 259200, on_timeout: "wake", event_types: ["comment.created"],
        filter_actor_type: "member", filter_actor_id: "user",
      },
    });
    const anyone = buildWakeupInput(draft({ condition: "reply", mode: "continuous", onTimeout: "end" }), now);
    expect(anyone).toMatchObject({ input: { mode: "continuous", on_timeout: "end" } });
    expect("input" in anyone && anyone.input.filter_actor_type).toBeFalsy();
  });

  it("waits for runs to end, optionally from one agent", () => {
    expect(buildWakeupInput(draft({ condition: "run_end", runAgentId: "emacs" }), now)).toMatchObject({
      input: { event_types: ["task.completed", "task.failed", "task.cancelled"], filter_agent_id: "emacs" },
    });
  });

  it("requires at least one custom event", () => {
    expect(buildWakeupInput(draft({ condition: "custom" }), now)).toEqual({ error: "missing_events" });
    expect(buildWakeupInput(draft({ condition: "custom", events: ["issue.labels_changed"] }), now)).toMatchObject({
      input: { event_types: ["issue.labels_changed"] },
    });
  });
});

describe("platform conditions", () => {
  const input = (patch: Partial<WakeupDraft>, propertyType?: string) => buildWakeupInput(draft(patch), now, propertyType);

  it("turns each condition choice into the predicate the platform checks", () => {
    expect(input({ condition: "field", field: "status", fieldTarget: "in_review" })).toMatchObject({
      input: { kind: "event", mode: "once", condition: { type: "issue_field", field: "status", value: "in_review" }, expires_in_seconds: 604800 },
    });
    expect(input({ condition: "field", field: "assignee", assignee: { type: "squad", id: "sq" } })).toMatchObject({
      input: { condition: { type: "issue_field", field: "assignee", assignee_type: "squad", assignee_id: "sq" } },
    });
    expect(input({ condition: "field", field: "label", fieldTarget: "lbl" })).toMatchObject({
      input: { condition: { type: "issue_field", field: "label", label_id: "lbl" } },
    });
    expect(input({ condition: "children", stage: 2 })).toMatchObject({ input: { condition: { type: "children_done", stage: 2 } } });
    expect(input({ condition: "children", stage: null })).toMatchObject({ input: { condition: { type: "children_done" } } });
    expect(input({ condition: "pull_request", prEvent: "merged" })).toMatchObject({ input: { condition: { type: "pull_request", event: "merged" } } });
    expect(input({ condition: "pull_request", prEvent: "conflicts" })).toMatchObject({ input: { condition: { type: "pull_request", event: "conflicts" } } });
    expect(input({ condition: "other_issue", otherIssue: { id: "i2", identifier: "MUL-2" }, otherState: "ended" })).toMatchObject({
      input: { condition: { type: "other_issue", issue_id: "i2", state: "ended" } },
    });
    expect(input({ condition: "other_issue", otherIssue: { id: "i2", identifier: "MUL-2" }, otherState: "blocked" })).toMatchObject({
      input: { condition: { type: "other_issue", issue_id: "i2", state: "blocked" } },
    });
    // Conditions never send raw events.
    const children = input({ condition: "children" });
    expect("input" in children && children.input.event_types).toBeUndefined();
  });

  it("types a property value the way the property stores it", () => {
    const property = (fieldValue: string, type: string) =>
      input({ condition: "field", field: "property", fieldTarget: "p", fieldValue }, type);
    expect(property("opt-1", "select")).toMatchObject({ input: { condition: { property_id: "p", value: "opt-1" } } });
    expect(property("false", "checkbox")).toMatchObject({ input: { condition: { value: false } } });
    expect(property("3", "number")).toMatchObject({ input: { condition: { value: 3 } } });
    expect(property("3a", "number")).toMatchObject({ input: { condition: { value: "3a" } } });
  });

  it("asks for the missing value or issue", () => {
    expect(input({ condition: "field", field: "status" })).toEqual({ error: "missing_value" });
    expect(input({ condition: "field", field: "assignee" })).toEqual({ error: "missing_value" });
    expect(input({ condition: "field", field: "property", fieldTarget: "p", fieldValue: "  " })).toEqual({ error: "missing_value" });
    expect(input({ condition: "other_issue" })).toEqual({ error: "missing_issue" });
  });

  it("caps a repeating wait and leaves a single one uncapped", () => {
    expect(input({ condition: "reply", mode: "continuous", maxFires: 10 })).toMatchObject({ input: { max_fires: 10 } });
    const once = input({ condition: "reply" });
    expect("input" in once && once.input.max_fires).toBeUndefined();
  });
});

describe("wakesAssigneeOnComments", () => {
  it("flags rules that wake the agent assignee on members' comments", () => {
    const reply = draft({ condition: "reply", agentId: "agent" });
    expect(wakesAssigneeOnComments(reply, "agent")).toBe(true);
    expect(wakesAssigneeOnComments({ ...reply, replyActor: { type: "member", id: "u" } }, "agent")).toBe(true);
    // Agents' comments do not start the assignee's runs.
    expect(wakesAssigneeOnComments({ ...reply, replyActor: { type: "agent", id: "a" } }, "agent")).toBe(false);
    expect(wakesAssigneeOnComments(draft({ condition: "custom", agentId: "agent", events: ["comment.created"] }), "agent")).toBe(true);
    expect(wakesAssigneeOnComments(draft({ condition: "custom", agentId: "agent", events: ["issue.status_changed"] }), "agent")).toBe(false);
    expect(wakesAssigneeOnComments(reply, "someone-else")).toBe(false);
    expect(wakesAssigneeOnComments(reply, null)).toBe(false);
  });
});
