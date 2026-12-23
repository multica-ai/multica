import {
  COMMAND_PROVIDER,
  commandExecutable,
  parseCommandRuntimeConfig,
  serializeCommandRuntimeConfig,
} from "./command-runtime-config";
import { qoderAgentId } from "./qoder-runtime-config";
import { isRuntimeUsableForUser } from "../runtimes/access";
import type {
  Agent,
  AgentInvocationTargetInput,
  AgentPermissionScope,
  AgentConversationStarter,
  CreateAgentRequest,
  RuntimeDevice,
} from "../types";
import {
  AGENT_MAX_CONCURRENT_TASKS_MAX,
  AGENT_MAX_CONCURRENT_TASKS_MIN,
  isAgentDescriptionWithinLimit,
} from "./constants";

// Declared with the other agent wire types so `StoredAgentDraft` can name it
// without types/ having to import from agents/.
export type { AgentPermissionScope };

const QODER_PROVIDER = "qoder_cloud";

/**
 * The in-progress configuration of an agent being created. Shared by every
 * creation surface (manual, duplicate, AI builder) so the same field set is
 * validated, seeded and submitted the same way regardless of entry point.
 */
export interface AgentDraft {
  name: string;
  description: string;
  instructions: string;
  conversationStarters: AgentConversationStarter[];
  avatarUrl: string | null;
  /** Stable across edits, even while an explicit avatar overrides it. */
  defaultAvatarUrl?: string;
  runtimeId: string;
  qoderAgentId: string;
  command: string;
  model: string;
  /** Runtime-native reasoning/effort token, scoped to `model`. */
  thinkingLevel: string;
  /** Runtime-native execution tier (Codex Speed), scoped to `model`. */
  serviceTier: string;
  skillIds: Set<string>;
  permissionScope: AgentPermissionScope;
  memberIds: Set<string>;
  /** Team grants are not editable in this form yet, but duplicates must preserve them. */
  teamIds: Set<string>;
}

export const EMPTY_AGENT_DRAFT: AgentDraft = {
  name: "",
  description: "",
  instructions: "",
  conversationStarters: [],
  avatarUrl: null,
  runtimeId: "",
  qoderAgentId: "",
  command: "",
  model: "",
  thinkingLevel: "",
  serviceTier: "",
  skillIds: new Set(),
  permissionScope: "private",
  memberIds: new Set(),
  teamIds: new Set(),
};

/**
 * Draft fields whose only meaning comes from the currently selected
 * runtime + model pair. A runtime change invalidates all three; a model
 * change invalidates the two that hang off the exact model catalog. Keeping
 * them together is what stops an orphan `thinking_level` / `service_tier`
 * from being persisted for a model that never advertised it — the daemon
 * would silently fall back at execution time and the settings page would
 * disagree with what actually ran (MUL-5390).
 */
export function applyDraftRuntimeChange(
  draft: AgentDraft,
  runtimeId: string,
): AgentDraft {
  return {
    ...draft,
    runtimeId,
    qoderAgentId: "",
    command: "",
    model: "",
    thinkingLevel: "",
    serviceTier: "",
  };
}

/** Model change: drop the per-model capability overrides, keep the runtime. */
export function applyDraftModelChange(
  draft: AgentDraft,
  model: string,
): AgentDraft {
  if (model === draft.model) return draft;
  return { ...draft, model, thinkingLevel: "", serviceTier: "" };
}

/**
 * Mirrors the server's `utf8.RuneCountInString` check. The textarea has no
 * hard cap (a UTF-16 `maxLength` would disagree with the counter on emoji),
 * so this gate is what keeps the create button from submitting into a 400.
 */
export function isDraftDescriptionWithinLimit(description: string): boolean {
  return isAgentDescriptionWithinLimit(description);
}

export function buildInvocationTargets(
  draft: AgentDraft,
): AgentInvocationTargetInput[] {
  if (draft.permissionScope === "private") return [];
  if (draft.permissionScope === "workspace") {
    return [{ target_type: "workspace" }];
  }
  return [
    ...[...draft.memberIds].map((targetId) => ({
      target_type: "member" as const,
      target_id: targetId,
    })),
    ...[...draft.teamIds].map((targetId) => ({
      target_type: "team" as const,
      target_id: targetId,
    })),
  ];
}

export function deriveDuplicateAccess(
  agent: Pick<Agent, "permission_mode" | "invocation_targets">,
  canAddInvocationMembers = true,
): Pick<AgentDraft, "permissionScope" | "memberIds" | "teamIds"> {
  if (agent.permission_mode !== "public_to") {
    return {
      permissionScope: "private",
      memberIds: new Set(),
      teamIds: new Set(),
    };
  }

  const targets = agent.invocation_targets ?? [];
  if (targets.some((target) => target.target_type === "workspace")) {
    return {
      permissionScope: "workspace",
      memberIds: new Set(),
      teamIds: new Set(),
    };
  }

  const memberIds = targets
    .filter((target) => target.target_type === "member" && target.target_id)
    .map((target) => target.target_id as string);
  const teamIds = targets
    .filter((target) => target.target_type === "team" && target.target_id)
    .map((target) => target.target_id as string);
  if ((memberIds.length === 0 && teamIds.length === 0) || !canAddInvocationMembers) {
    return {
      permissionScope: "private",
      memberIds: new Set(),
      teamIds: new Set(),
    };
  }
  return {
    permissionScope: "members",
    memberIds: new Set(memberIds),
    teamIds: new Set(teamIds),
  };
}

/**
 * Seeds the create draft from the agent being duplicated.
 *
 * `model` / `thinkingLevel` / `serviceTier` only mean something on the runtime
 * they were chosen for, so they ride along only when the copy stays on that
 * exact runtime. When the source runtime is gone, private to somebody else or
 * offline, the draft falls back to another runtime and the three are cleared
 * for the user to pick again — the same rule `multica agent copy` already
 * enforces server-side (cmd_agent_copy.go). Before MUL-5390 the fallback kept
 * the source `model` and silently persisted a cross-provider value.
 */
export function buildDuplicateDraft(
  source: Agent,
  options: {
    runtimes: RuntimeDevice[];
    currentUserId: string | null;
    fallbackRuntimeId: string;
    nameSuffix: string;
    /**
     * False when the plan lacks `agent_invocation_members`: a member list on
     * the new agent would be refused, so the copy starts as "Only me".
     * Defaults to true.
     */
    canAddInvocationMembers?: boolean;
  },
): AgentDraft {
  const keepsRuntime =
    !!source.runtime_id &&
    options.runtimes.some(
      (runtime) =>
        runtime.id === source.runtime_id &&
        isRuntimeUsableForUser(runtime, options.currentUserId),
    );
  return {
    ...EMPTY_AGENT_DRAFT,
    name: `${source.name}${options.nameSuffix}`,
    description: source.description ?? "",
    instructions: source.instructions ?? "",
    conversationStarters: (source.conversation_starters ?? []).map((item) => ({ ...item })),
    avatarUrl: source.avatar_url ?? null,
    runtimeId: keepsRuntime
      ? (source.runtime_id as string)
      : options.fallbackRuntimeId,
    qoderAgentId: keepsRuntime ? qoderAgentId(source.runtime_config) : "",
    command: keepsRuntime ? commandExecutable(source.runtime_config) : "",
    model: keepsRuntime ? source.model ?? "" : "",
    thinkingLevel: keepsRuntime ? source.thinking_level ?? "" : "",
    serviceTier: keepsRuntime ? source.service_tier ?? "" : "",
    // A restricted skill can't be added to a new agent by someone who can't
    // open it, so the copy leaves it out (see restrictedSkillsLeftOut).
    skillIds: new Set(source.skills.filter((skill) => !skill.restricted).map((skill) => skill.id)),
    ...deriveDuplicateAccess(source, options.canAddInvocationMembers ?? true),
  };
}

/**
 * Assembles the `POST /api/agents` body. Empty execution overrides are omitted
 * rather than sent as `""` so the runtime resolves its own default, and the
 * duplicate-only fields are the runtime-independent ones (`custom_args`,
 * concurrency) — mirroring `multica agent copy`.
 */
export function buildCreateAgentRequest(options: {
  draft: AgentDraft;
  runtimeId: string;
  /** Provider of `runtimeId`; drafts outlive runtime switches, so fields the target runtime cannot run are dropped here. */
  runtimeProvider?: string;
  /** Creation-source attribution for the `agent_created` analytics event. */
  template?: string;
  duplicateSource?: Agent | null;
}): CreateAgentRequest {
  const { runtimeId, runtimeProvider, template, duplicateSource } = options;
  const qoder = runtimeProvider === QODER_PROVIDER;
  const command = runtimeProvider === COMMAND_PROVIDER;
  // The Qoder bridge refuses skills and execution overrides, and the form
  // hides them once Qoder is chosen. Command agents similarly take a runner
  // executable in runtime_config rather than an LLM model / thinking / speed.
  const draft: AgentDraft = qoder
    ? {
        ...options.draft,
        command: "",
        model: "",
        thinkingLevel: "",
        serviceTier: "",
        skillIds: new Set(),
      }
    : command
      ? {
          ...options.draft,
          qoderAgentId: "",
          model: "",
          thinkingLevel: "",
          serviceTier: "",
        }
      : runtimeProvider
        ? { ...options.draft, qoderAgentId: "", command: "" }
        : options.draft;
  const trimmedCommand = (draft.command ?? "").trim();
  const commandConfig = trimmedCommand
    ? serializeCommandRuntimeConfig({
        ...(duplicateSource && duplicateSource.runtime_id === runtimeId
          ? parseCommandRuntimeConfig(duplicateSource.runtime_config)
          : {}),
        command: trimmedCommand,
      })
    : null;
  const request: CreateAgentRequest = {
    name: draft.name.trim(),
    description: draft.description.trim(),
    instructions: draft.instructions.trim() || undefined,
    ...(draft.conversationStarters.length > 0
      ? {
          conversation_starters: draft.conversationStarters.map((item) => ({
            label: item.label.trim(),
            prompt: item.prompt.trim(),
          })),
        }
      : {}),
    avatar_url: draft.avatarUrl ?? draft.defaultAvatarUrl,
    runtime_id: runtimeId,
    ...(draft.qoderAgentId
      ? { runtime_config: { qoder_agent_id: draft.qoderAgentId } }
      : commandConfig
        ? { runtime_config: commandConfig }
        : {}),
    model: draft.model.trim() || undefined,
    thinking_level: draft.thinkingLevel.trim() || undefined,
    service_tier: draft.serviceTier.trim() || undefined,
    permission_mode:
      draft.permissionScope === "private" ? "private" : "public_to",
    invocation_targets: buildInvocationTargets(draft),
    skill_ids: [...draft.skillIds],
    template,
  };
  if (duplicateSource) {
    if (!qoder && duplicateSource.custom_args.length > 0) {
      request.custom_args = duplicateSource.custom_args;
    }
    const sourceConcurrency = duplicateSource.max_concurrent_tasks;
    if (
      Number.isInteger(sourceConcurrency) &&
      sourceConcurrency >= AGENT_MAX_CONCURRENT_TASKS_MIN &&
      sourceConcurrency <= AGENT_MAX_CONCURRENT_TASKS_MAX
    ) {
      request.max_concurrent_tasks = sourceConcurrency;
    }
  }
  return request;
}

/** How many of an agent's skills a duplicate leaves out as restricted. */
export function restrictedSkillsLeftOut(source: Pick<Agent, "skills">): number {
  return source.skills.filter((skill) => skill.restricted).length;
}
