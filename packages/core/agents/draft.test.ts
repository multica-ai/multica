import { describe, expect, it } from "vitest";
import type { AgentDetail, RuntimeDevice } from "../types";
import {
  applyDraftModelChange,
  applyDraftRuntimeChange,
  buildCreateAgentRequest,
  buildDuplicateDraft,
  restrictedSkillsLeftOut,
  buildInvocationTargets,
  deriveDuplicateAccess,
  isDraftDescriptionWithinLimit,
  type AgentDraft,
} from "./draft";
import {
  agentDescriptionLength,
  isAgentDescriptionWithinLimit,
} from "./constants";

const draft = (): AgentDraft => ({
  qoderAgentId: "",
  name: "Old name",
  description: "Old description",
  instructions: "Old instructions",
  conversationStarters: [],
  avatarUrl: null,
  runtimeId: "runtime-1",
  model: "model-1",
  thinkingLevel: "",
  serviceTier: "",
  skillIds: new Set(["skill-1"]),
  permissionScope: "private",
  memberIds: new Set(),
  teamIds: new Set(),
});

const CODEX_RUNTIME: RuntimeDevice = {
  id: "runtime-1",
  workspace_id: "ws-1",
  name: "Codex laptop",
  provider: "codex",
  status: "online",
  owner_id: "user-1",
  visibility: "private",
} as RuntimeDevice;

const OTHER_RUNTIME: RuntimeDevice = {
  ...CODEX_RUNTIME,
  id: "runtime-2",
  name: "Spare laptop",
} as RuntimeDevice;

const sourceAgent = (overrides: Partial<AgentDetail> = {}): AgentDetail =>
  ({
    id: "agent-1",
    workspace_id: "ws-1",
    runtime_id: "runtime-1",
    name: "Fast Codex",
    description: "Ships quickly",
    instructions: "Be quick",
    avatar_url: null,
    runtime_mode: "managed",
    runtime_config: {},
    custom_args: ["--verbose"],
    visibility: "private",
    permission_mode: "private",
    invocation_targets: [],
    status: "idle",
    max_concurrent_tasks: 9,
    model: "gpt-5.6-sol",
    thinking_level: "high",
    service_tier: "priority",
    owner_id: "user-1",
    skills: [{ id: "skill-1", name: "Review", description: "" }],
    created_at: "2026-07-28T00:00:00Z",
    updated_at: "2026-07-28T00:00:00Z",
    archived_at: null,
    archived_by: null,
    ...overrides,
  }) as AgentDetail;

describe("duplicate access", () => {
  it("preserves scoped member and team grants when duplicating an agent", () => {
    const access = deriveDuplicateAccess({
      permission_mode: "public_to",
      invocation_targets: [
        { target_type: "member", target_id: "member-1" },
        { target_type: "team", target_id: "team-1" },
      ],
    });
    const duplicateDraft = {
      ...draft(),
      ...access,
    };

    expect(access.permissionScope).toBe("members");
    expect(buildInvocationTargets(duplicateDraft)).toEqual([
      { target_type: "member", target_id: "member-1" },
      { target_type: "team", target_id: "team-1" },
    ]);
  });

  it("keeps workspace-wide duplicate access workspace-wide", () => {
    expect(
      deriveDuplicateAccess({
        permission_mode: "public_to",
        invocation_targets: [{ target_type: "workspace", target_id: null }],
      }).permissionScope,
    ).toBe("workspace");
  });

  it("starts the copy as Only me when the plan cannot add a member list", () => {
    const source = sourceAgent({
      permission_mode: "public_to",
      invocation_targets: [
        { target_type: "member", target_id: "member-1" },
        { target_type: "team", target_id: "team-1" },
      ],
    });
    const duplicate = buildDuplicateDraft(source, {
      runtimes: [CODEX_RUNTIME],
      currentUserId: "user-1",
      fallbackRuntimeId: "runtime-1",
      nameSuffix: " copy",
      canAddInvocationMembers: false,
    });
    expect(duplicate).toMatchObject({ permissionScope: "private", memberIds: new Set(), teamIds: new Set() });
    expect(buildInvocationTargets(duplicate)).toEqual([]);
    // Workspace-wide access is free, so it is copied either way.
    expect(
      deriveDuplicateAccess(
        { permission_mode: "public_to", invocation_targets: [{ target_type: "workspace", target_id: null }] },
        false,
      ).permissionScope,
    ).toBe("workspace");
  });
});

describe("agent conversation starters", () => {
  it("copies starters into a duplicate and the create request", () => {
    const conversationStarters = [
      { label: "Review a PR", prompt: "Review the open pull request." },
    ];
    const duplicate = buildDuplicateDraft(
      sourceAgent({ conversation_starters: conversationStarters }),
      {
        runtimes: [CODEX_RUNTIME],
        currentUserId: "user-1",
        fallbackRuntimeId: "runtime-2",
        nameSuffix: " (Copy)",
      },
    );

    expect(duplicate.conversationStarters).toEqual(conversationStarters);
    expect(
      buildCreateAgentRequest({ draft: duplicate, runtimeId: "runtime-1" })
        .conversation_starters,
    ).toEqual(conversationStarters);
  });

  it("trims prompt fields before submission", () => {
    const request = buildCreateAgentRequest({
      draft: {
        ...draft(),
        conversationStarters: [
          { label: "  Plan a release  ", prompt: "  Plan the next release.  " },
        ],
      },
      runtimeId: "runtime-1",
    });

    expect(request.conversation_starters).toEqual([
      { label: "Plan a release", prompt: "Plan the next release." },
    ]);
  });

  it("omits the field when there are no starters", () => {
    const request = buildCreateAgentRequest({
      draft: draft(),
      runtimeId: "runtime-1",
    });

    expect(request).not.toHaveProperty("conversation_starters");
  });
});

// MUL-5390: thinking_level / service_tier are runtime + model scoped. The create
// flow never exposed them, so a Fast Codex agent could only be configured after
// the fact and a Duplicate silently dropped the setting.
describe("agent draft execution overrides", () => {
  it("sends the selected thinking level and service tier", () => {
    const request = buildCreateAgentRequest({
      draft: {
        ...draft(),
        model: "gpt-5.6-sol",
        thinkingLevel: "high",
        serviceTier: "priority",
      },
      runtimeId: "runtime-1",
    });

    expect(request).toMatchObject({
      runtime_id: "runtime-1",
      model: "gpt-5.6-sol",
      thinking_level: "high",
      service_tier: "priority",
    });
  });

  it("omits empty overrides instead of sending an empty string", () => {
    const request = buildCreateAgentRequest({
      draft: { ...draft(), model: "" },
      runtimeId: "runtime-1",
    });

    expect(request.model).toBeUndefined();
    expect(request.thinking_level).toBeUndefined();
    expect(request.service_tier).toBeUndefined();
    expect("thinking_level" in request).toBe(true);
    expect(JSON.parse(JSON.stringify(request))).not.toHaveProperty(
      "thinking_level",
    );
  });

  it("carries the runtime-independent duplicate config", () => {
    const copiedDraft = buildDuplicateDraft(sourceAgent(), {
      runtimes: [CODEX_RUNTIME],
      currentUserId: "user-1",
      fallbackRuntimeId: "runtime-1",
      nameSuffix: " copy",
    });
    expect(copiedDraft.maxConcurrentTasks).toBe(9);

    const request = buildCreateAgentRequest({
      draft: { ...draft(), thinkingLevel: "high", serviceTier: "priority" },
      runtimeId: "runtime-1",
      duplicateSource: sourceAgent(),
    });

    expect(request.custom_args).toEqual(["--verbose"]);
    expect(request.max_concurrent_tasks).toBe(9);
    expect(request.thinking_level).toBe("high");

    const editedRequest = buildCreateAgentRequest({
      draft: { ...copiedDraft, maxConcurrentTasks: 4 },
      runtimeId: "runtime-1",
      duplicateSource: sourceAgent(),
    });
    expect(editedRequest.max_concurrent_tasks).toBe(4);
  });

  it("sends draft maxConcurrentTasks on smart and fixed creates and omits when unset", () => {
    expect(
      buildCreateAgentRequest({
        draft: draft(),
        runtimeId: "runtime-1",
      }).max_concurrent_tasks,
    ).toBeUndefined();

    expect(
      buildCreateAgentRequest({
        draft: { ...draft(), maxConcurrentTasks: 12 },
        runtimeId: "runtime-1",
        runtimeCli: "codex",
        runtimeProvider: "codex",
      }),
    ).toMatchObject({
      runtime_id: "",
      cli: "codex",
      max_concurrent_tasks: 12,
    });

    expect(
      buildCreateAgentRequest({
        draft: { ...draft(), maxConcurrentTasks: 8 },
        runtimeId: "runtime-1",
        runtimeProvider: "codex",
      }),
    ).toMatchObject({
      runtime_id: "runtime-1",
      max_concurrent_tasks: 8,
    });
  });

  it.each([0, -1, 51])(
    "omits an invalid historical duplicate concurrency of %i",
    (maxConcurrentTasks) => {
      const request = buildCreateAgentRequest({
        draft: draft(),
        runtimeId: "runtime-1",
        duplicateSource: sourceAgent({
          max_concurrent_tasks: maxConcurrentTasks,
        }),
      });

      expect(request.max_concurrent_tasks).toBeUndefined();
      expect(request).not.toHaveProperty("max_concurrent_tasks");
    },
  );

  it("clears model, thinking level and service tier on a runtime change while keeping concurrency", () => {
    const current = {
      ...draft(),
      thinkingLevel: "high",
      serviceTier: "priority",
      maxConcurrentTasks: 9,
    };

    expect(applyDraftRuntimeChange(current, "runtime-2")).toMatchObject({
      runtimeId: "runtime-2",
      model: "",
      thinkingLevel: "",
      serviceTier: "",
      maxConcurrentTasks: 9,
    });
  });

  it("clears only the per-model overrides on a model change", () => {
    const current = {
      ...draft(),
      thinkingLevel: "high",
      serviceTier: "priority",
    };
    const next = applyDraftModelChange(current, "gpt-5.4-mini");

    expect(next).toMatchObject({
      runtimeId: "runtime-1",
      model: "gpt-5.4-mini",
      thinkingLevel: "",
      serviceTier: "",
    });
    // Re-selecting the same model must not wipe a choice the user just made.
    expect(applyDraftModelChange(current, "model-1")).toBe(current);
  });

  it("copies the execution config when the duplicate stays on its runtime", () => {
    const duplicate = buildDuplicateDraft(sourceAgent(), {
      runtimes: [CODEX_RUNTIME],
      currentUserId: "user-1",
      fallbackRuntimeId: "runtime-1",
      nameSuffix: " copy",
    });

    expect(duplicate).toMatchObject({
      name: "Fast Codex copy",
      runtimeId: "runtime-1",
      model: "gpt-5.6-sol",
      thinkingLevel: "high",
      serviceTier: "priority",
    });
    expect([...duplicate.skillIds]).toEqual(["skill-1"]);
  });

  it("leaves restricted skills out of a duplicate and counts them", () => {
    const source = {
      ...sourceAgent(),
      skills: [
        { id: "skill-1", name: "review", description: "" },
        { id: "skill-2", name: "pricing", description: "", restricted: true },
      ],
    };
    const duplicate = buildDuplicateDraft(source, {
      runtimes: [CODEX_RUNTIME],
      currentUserId: "user-1",
      fallbackRuntimeId: "runtime-1",
      nameSuffix: " copy",
    });

    expect([...duplicate.skillIds]).toEqual(["skill-1"]);
    expect(restrictedSkillsLeftOut(source)).toBe(1);
    expect(restrictedSkillsLeftOut(sourceAgent())).toBe(0);
  });

  it("drops the execution config when the duplicate falls back to another runtime", () => {
    // Source runtime is gone from the list (deleted, or private to someone
    // else), so the draft lands on the fallback. Keeping the source model here
    // is what persisted a cross-provider model before MUL-5390.
    const duplicate = buildDuplicateDraft(sourceAgent(), {
      runtimes: [OTHER_RUNTIME],
      currentUserId: "user-1",
      fallbackRuntimeId: "runtime-2",
      nameSuffix: " copy",
    });

    expect(duplicate).toMatchObject({
      runtimeId: "runtime-2",
      model: "",
      thinkingLevel: "",
      serviceTier: "",
    });
  });

  it("drops the execution config when the source runtime is private to someone else", () => {
    const duplicate = buildDuplicateDraft(sourceAgent(), {
      runtimes: [
        { ...CODEX_RUNTIME, owner_id: "user-2" } as RuntimeDevice,
        { ...OTHER_RUNTIME, owner_id: "user-1" } as RuntimeDevice,
      ],
      currentUserId: "user-1",
      fallbackRuntimeId: "runtime-2",
      nameSuffix: " copy",
    });

    expect(duplicate).toMatchObject({
      runtimeId: "runtime-2",
      model: "",
      thinkingLevel: "",
      serviceTier: "",
    });
  });

  it("enforces the 255-rune description limit the create API applies", () => {
    expect(isDraftDescriptionWithinLimit("a".repeat(255))).toBe(true);
    expect(isDraftDescriptionWithinLimit("a".repeat(256))).toBe(false);
    // Runes, not UTF-16 units: 255 CJK characters are exactly at the limit.
    expect(isDraftDescriptionWithinLimit("汉".repeat(255))).toBe(true);
    expect(isDraftDescriptionWithinLimit("汉".repeat(256))).toBe(false);
    // An emoji is 2 UTF-16 units but 1 code point.
    expect(isDraftDescriptionWithinLimit("😀".repeat(128))).toBe(true);
    expect(isDraftDescriptionWithinLimit("😀".repeat(255))).toBe(true);
    expect(isDraftDescriptionWithinLimit("😀".repeat(256))).toBe(false);
  });

  it("counts description length in code points, like the server", () => {
    expect(agentDescriptionLength("😀".repeat(128))).toBe(128);
    expect("😀".repeat(128).length).toBe(256);
    expect(isAgentDescriptionWithinLimit("😀".repeat(128))).toBe(true);
    expect(isAgentDescriptionWithinLimit("😀".repeat(256))).toBe(false);
    // A ZWJ family is several code points, as utf8.RuneCountInString sees it.
    expect(agentDescriptionLength("👨‍👩‍👧")).toBe(5);
  });
});

it("persists a per-agent QCA binding and clears it on runtime change", () => {
  const current = { ...draft(), qoderAgentId: "agent_qca" };
  expect(buildCreateAgentRequest({ draft: current, runtimeId: current.runtimeId }).runtime_config).toEqual({ qoder_agent_id: "agent_qca" });
  expect(applyDraftRuntimeChange(current, "another-runtime").qoderAgentId).toBe("");
});

it("drops settings a Qoder runtime cannot run from a draft started elsewhere", () => {
  const current: AgentDraft = {
    ...draft(),
    qoderAgentId: "agent_qca",
    thinkingLevel: "high",
    serviceTier: "priority",
    conversationStarters: [{ label: "Plan", prompt: "Plan it" }],
  };
  const request = buildCreateAgentRequest({
    draft: current,
    runtimeId: "rt-qoder",
    runtimeProvider: "qoder_cloud",
    duplicateSource: sourceAgent(),
  });
  expect(request).toMatchObject({ runtime_config: { qoder_agent_id: "agent_qca" }, skill_ids: [] });
  expect(request.model).toBeUndefined();
  expect(request.thinking_level).toBeUndefined();
  expect(request.service_tier).toBeUndefined();
  expect(request.conversation_starters).toEqual([{ label: "Plan", prompt: "Plan it" }]);
  expect(request).not.toHaveProperty("custom_args");

  const local = buildCreateAgentRequest({ draft: current, runtimeId: "runtime-1", runtimeProvider: "codex" });
  expect(local).not.toHaveProperty("runtime_config");
  expect(local.skill_ids).toEqual(["skill-1"]);
});
