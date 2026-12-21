// @vitest-environment node
import { describe, expect, it } from "vitest";
import { hasActiveSkillRef } from "@multica/core/markdown";
import { composerActions, type ComposerActionInput } from "./composer-actions";

const chatDuringReply: ComposerActionInput = {
  isSending: true,
  allowSubmitWhileSending: true,
  canSteerWhileSending: true,
  hasStop: true,
  hasQueueAction: true,
  hasContent: true,
  hasInFlightUpload: false,
  submitting: false,
  disabled: false,
};

describe("composerActions", () => {
  it("offers Send (steer) with a long-press Queue alternative by default during a confirmed steerable reply", () => {
    expect(composerActions(chatDuringReply)).toEqual({
      canSend: true,
      showStop: false,
      offersAlternate: true,
      primaryQueues: false,
      alternateQueues: true,
    });
  });

  it("swaps primary to Queue and the long-press alternative to Steer when defaultReplyMode is after_run", () => {
    expect(
      composerActions({ ...chatDuringReply, defaultReplyMode: "after_run" }),
    ).toEqual({
      canSend: true,
      showStop: false,
      offersAlternate: true,
      primaryQueues: true,
      alternateQueues: false,
    });
  });

  it("locks primary to Queue and offers no alternative when capability is false or unconfirmed", () => {
    expect(
      composerActions({ ...chatDuringReply, canSteerWhileSending: false }),
    ).toEqual({
      canSend: true,
      showStop: false,
      offersAlternate: false,
      primaryQueues: true,
      alternateQueues: false,
    });

    expect(
      composerActions({ ...chatDuringReply, canSteerWhileSending: undefined }),
    ).toEqual({
      canSend: true,
      showStop: false,
      offersAlternate: false,
      primaryQueues: true,
      alternateQueues: false,
    });
  });

  it("locks to Queue when a pasted explicit skill link is present and unlocks when quoted or removed", () => {
    const pastedSkill = "[$release-notes](slash://skill/550e8400-e29b-41d4-a716-446655440000) summary";
    expect(
      composerActions({
        ...chatDuringReply,
        canSteerWhileSending: !hasActiveSkillRef(pastedSkill),
      }),
    ).toEqual({
      canSend: true,
      showStop: false,
      offersAlternate: false,
      primaryQueues: true,
      alternateQueues: false,
    });

    const quotedSkill = "> [$release-notes](slash://skill/550e8400-e29b-41d4-a716-446655440000)";
    expect(
      composerActions({
        ...chatDuringReply,
        canSteerWhileSending: !hasActiveSkillRef(quotedSkill),
      }),
    ).toEqual({
      canSend: true,
      showStop: false,
      offersAlternate: true,
      primaryQueues: false,
      alternateQueues: true,
    });
  });

  it("keeps Stop for an empty composer during a reply", () => {
    expect(composerActions({ ...chatDuringReply, hasContent: false })).toEqual({
      canSend: false,
      showStop: true,
      offersAlternate: false,
      primaryQueues: false,
      alternateQueues: true,
    });
  });

  it("keeps Stop reachable while an attachment uploads", () => {
    expect(composerActions({ ...chatDuringReply, hasInFlightUpload: true })).toEqual({
      canSend: false,
      showStop: true,
      offersAlternate: false,
      primaryQueues: false,
      alternateQueues: true,
    });
  });

  it("holds a disabled Send, not Stop, while the send is in flight", () => {
    expect(composerActions({
      ...chatDuringReply,
      hasContent: false,
      submitting: true,
    })).toEqual({
      canSend: false,
      showStop: false,
      offersAlternate: false,
      primaryQueues: false,
      alternateQueues: true,
    });
  });

  it("stays stop-only during a reply when the server cannot take sends", () => {
    expect(composerActions({
      ...chatDuringReply,
      allowSubmitWhileSending: false,
    })).toEqual({
      canSend: false,
      showStop: true,
      offersAlternate: false,
      primaryQueues: false,
      alternateQueues: true,
    });
  });

  it("offers Send without a Stop control while the head has not started", () => {
    // Chat withholds Stop for a queued head; content can still be sent.
    expect(composerActions({ ...chatDuringReply, hasStop: false })).toEqual({
      canSend: true,
      showStop: false,
      offersAlternate: true,
      primaryQueues: false,
      alternateQueues: true,
    });
  });

  it("sends normally when idle, without a queue action", () => {
    expect(composerActions({ ...chatDuringReply, isSending: false })).toEqual({
      canSend: true,
      showStop: false,
      offersAlternate: false,
      primaryQueues: false,
      alternateQueues: true,
    });
  });

  it("blocks every send while disabled", () => {
    expect(composerActions({ ...chatDuringReply, disabled: true }).canSend).toBe(false);
  });
});
