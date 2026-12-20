// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseTranscriptHash, transcriptHash } from "./transcript-link";

const TASK_ID = "0b7f3c2e-1d4a-4b6e-9f00-123456789abc";

describe("transcript deep link", () => {
  it("round-trips a task id through the fragment", () => {
    expect(transcriptHash(TASK_ID)).toBe(`#transcript-${TASK_ID}`);
    expect(parseTranscriptHash(transcriptHash(TASK_ID))).toBe(TASK_ID);
  });

  it("ignores fragments that name something else", () => {
    expect(parseTranscriptHash("")).toBeUndefined();
    expect(parseTranscriptHash(`#comment-${TASK_ID}`)).toBeUndefined();
    expect(parseTranscriptHash("#transcript-")).toBeUndefined();
    expect(parseTranscriptHash("#transcript-a/b")).toBeUndefined();
  });
});
