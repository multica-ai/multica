// @vitest-environment node

import { describe, expect, it } from "vitest";
import { StoredAgentDraftSchema } from "../api/schemas";
import type { AgentDraft } from "./draft";
import {
  fromStoredAgentDraft,
  storedAgentDraftsEqual,
  toStoredAgentDraft,
} from "./stored-draft";

const draft = (): AgentDraft => ({
  qoderAgentId: "agent_qca",
  name: "Release manager",
  description: "Ships carefully",
  instructions: "# Role\nShip.",
  conversationStarters: [
    { label: "Plan a release", prompt: "Plan the next release." },
  ],
  avatarUrl: "🚀",
  defaultAvatarUrl: "/api/agent-avatars/v1/24.png",
  runtimeId: "runtime-1",
  model: "gpt-5.6-sol",
  thinkingLevel: "high",
  serviceTier: "priority",
  skillIds: new Set(["skill-1", "skill-2"]),
  permissionScope: "members",
  memberIds: new Set(["member-1"]),
  teamIds: new Set(["team-1"]),
});

describe("stored agent draft", () => {
  it("restores the robot behind a manual override and ignores malformed suggestions", () => {
    const saved = toStoredAgentDraft(draft(), null);
    const restored = fromStoredAgentDraft(StoredAgentDraftSchema.parse(saved), "rt");
    expect(restored.defaultAvatarUrl).toBe(draft().defaultAvatarUrl);
    expect(restored.avatarUrl).toBe(draft().avatarUrl);
    const invalid = StoredAgentDraftSchema.parse({ ...saved, default_avatar_url: 42 });
    expect(invalid.default_avatar_url).toBeUndefined();
    expect(invalid.name).toBe(saved.name);
  });

  it("round-trips every editable field", () => {
    const original = draft();
    const restored = fromStoredAgentDraft(
      toStoredAgentDraft(original, "msg-1"),
      original.runtimeId,
    );
    expect(restored).toEqual(original);
  });

  // The runtime a conversation executes on is owned by its carrier agent. A
  // copy inside the draft could only go stale and put the picker on a runtime
  // that runs nothing (MUL-5163), so the restore takes it from the caller.
  it("takes the runtime from the caller, not the stored copy", () => {
    const stored = toStoredAgentDraft(draft(), null);
    expect(stored).not.toHaveProperty("runtimeId");
    expect(fromStoredAgentDraft(stored, "runtime-2").runtimeId).toBe(
      "runtime-2",
    );
  });

  // The marker is what stops a restore from re-applying the last reply over
  // edits made after it, so it has to survive the round trip.
  it("carries the applied message marker", () => {
    expect(toStoredAgentDraft(draft(), "msg-9").applied_message_id).toBe(
      "msg-9",
    );
    expect(toStoredAgentDraft(draft(), null).applied_message_id).toBeNull();
  });

  it("stores dismissed notices separately from the applied draft", () => {
    const stored = toStoredAgentDraft(draft(), "applied", "dismissed");
    expect(StoredAgentDraftSchema.parse(stored)).toMatchObject({
      applied_message_id: "applied",
      dismissed_message_id: "dismissed",
    });
    expect(fromStoredAgentDraft(stored, "runtime-1")).toEqual(draft());
    expect(storedAgentDraftsEqual(stored, toStoredAgentDraft(draft(), "applied"))).toBe(false);
  });

  it("accepts older drafts and ignores malformed dismissal markers", () => {
    const stored = toStoredAgentDraft(draft(), "applied");
    expect(stored).not.toHaveProperty("dismissed_message_id");
    expect(StoredAgentDraftSchema.parse(stored).dismissed_message_id).toBeUndefined();
    expect(StoredAgentDraftSchema.parse({ ...stored, dismissed_message_id: 42 })).toMatchObject({
      name: stored.name,
      applied_message_id: "applied",
      dismissed_message_id: null,
    });
  });

  // Autosave compares on the stored form: a Set rebuilt with the same members
  // is a new reference every render and would otherwise write on every keystroke
  // elsewhere in the form.
  it("treats rebuilt sets with the same members as unchanged", () => {
    expect(
      storedAgentDraftsEqual(
        toStoredAgentDraft(draft(), "msg-1"),
        toStoredAgentDraft(draft(), "msg-1"),
      ),
    ).toBe(true);
    expect(
      storedAgentDraftsEqual(
        toStoredAgentDraft(draft(), "msg-1"),
        toStoredAgentDraft({ ...draft(), name: "Other" }, "msg-1"),
      ),
    ).toBe(false);
  });

  it("round-trips valid max_concurrent_tasks and drops out-of-range values on parse", () => {
    const withConcurrency = { ...draft(), maxConcurrentTasks: 12 };
    const stored = toStoredAgentDraft(withConcurrency, null);
    expect(stored.max_concurrent_tasks).toBe(12);
    expect(
      fromStoredAgentDraft(StoredAgentDraftSchema.parse(stored), "runtime-1")
        .maxConcurrentTasks,
    ).toBe(12);

    for (const invalid of [0, 51, -1, 1.5, "bad"]) {
      expect(
        StoredAgentDraftSchema.parse({
          ...stored,
          max_concurrent_tasks: invalid,
        }).max_concurrent_tasks,
      ).toBeUndefined();
    }
  });
});
