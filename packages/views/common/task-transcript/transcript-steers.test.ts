// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { DeliveredSteer } from "@multica/core/issues/run-steering";
import { buildSteps } from "./build-steps";
import { groupTranscriptSteps, interleaveTranscriptSteers, transcriptRowKey } from "./transcript-steers";

const at = (seconds: number) => new Date(Date.UTC(2026, 5, 8, 8, 0, seconds)).toISOString();
const steer = (id: string, seconds: number): DeliveredSteer => ({
  id, actorType: "user", actorId: "author", content: id, deliveredAt: at(seconds),
});

describe("transcript steering rows", () => {
  it("breaks a group around delivery, using receipt time rather than comment order", () => {
    const steps = buildSteps([1, 2, 3, 4].map((seq) => ({
      seq, type: "tool_use", tool: "Read", input: { path: `/file-${seq}.ts` }, created_at: at(seq * 10),
    })));
    const rows = groupTranscriptSteps(interleaveTranscriptSteers(steps, [steer("later", 35), steer("earlier", 15)]));
    expect(rows.map(transcriptRowKey)).toEqual(["step:1", "steer:earlier", "step:2", "step:3", "steer:later", "step:4"]);
    expect(rows.some((row) => row.kind === "group")).toBe(false);
  });

  it("keeps existing sequence order when old messages have no timestamp and supports replies without messages", () => {
    const steps = buildSteps([
      { seq: 1, type: "text", content: "Missing timestamp" },
      { seq: 2, type: "text", content: "Known timestamp", created_at: at(20) },
    ]);
    expect(interleaveTranscriptSteers(steps, [steer("reply", 10)]).map(transcriptRowKey)).toEqual(["step:1", "steer:reply", "step:2"]);
    expect(interleaveTranscriptSteers([], [steer("reply", 10)]).map(transcriptRowKey)).toEqual(["steer:reply"]);
  });
});
