import type { StoredAgentDraft } from "../types";
import { EMPTY_AGENT_DRAFT, type AgentDraft } from "./draft";

export type { StoredAgentDraft };

export function toStoredAgentDraft(
  draft: AgentDraft,
  appliedMessageId: string | null,
  dismissedMessageId: string | null = null,
): StoredAgentDraft {
  return {
    name: draft.name,
    description: draft.description,
    instructions: draft.instructions,
    conversation_starters: draft.conversationStarters,
    avatar_url: draft.avatarUrl,
    default_avatar_url: draft.defaultAvatarUrl,
    model: draft.model,
    remote_agent_id: draft.remoteAgentId,
    environment_id: draft.environmentId || undefined,
    ...(draft.qoderAgentId !== undefined ? { qoder_agent_id: draft.qoderAgentId } : {}),
    thinking_level: draft.thinkingLevel,
    service_tier: draft.serviceTier,
    skill_ids: [...draft.skillIds],
    permission_scope: draft.permissionScope,
    member_ids: [...draft.memberIds],
    team_ids: [...draft.teamIds],
    applied_message_id: appliedMessageId,
    ...(dismissedMessageId ? { dismissed_message_id: dismissedMessageId } : {}),
  };
}

/**
 * Rebuilds the editable draft. `runtimeId` comes from the caller because the
 * server owns it — see the note on {@link StoredAgentDraft}.
 */
export function fromStoredAgentDraft(
  stored: StoredAgentDraft,
  runtimeId: string,
): AgentDraft {
  return {
    ...EMPTY_AGENT_DRAFT,
    name: stored.name,
    description: stored.description,
    instructions: stored.instructions,
    conversationStarters: stored.conversation_starters ?? [],
    avatarUrl: stored.avatar_url,
    defaultAvatarUrl: stored.default_avatar_url,
    runtimeId,
    model: stored.model,
    ...(stored.environment_id ? { environmentId: stored.environment_id } : {}),
    remoteAgentId: stored.remote_agent_id ?? "",
    ...(stored.qoder_agent_id !== undefined ? { qoderAgentId: stored.qoder_agent_id } : {}),
    thinkingLevel: stored.thinking_level,
    serviceTier: stored.service_tier,
    skillIds: new Set(stored.skill_ids),
    permissionScope: stored.permission_scope,
    memberIds: new Set(stored.member_ids),
    teamIds: new Set(stored.team_ids),
  };
}

/**
 * Whether two drafts would serialize identically — the autosave's "has anything
 * actually changed" test. Compared on the stored form so a `Set` rebuilt with
 * the same members does not read as an edit and cause a pointless write.
 */
export function storedAgentDraftsEqual(
  a: StoredAgentDraft,
  b: StoredAgentDraft,
): boolean {
  const comparable = ({ remote_agent_id, qoder_agent_id, ...fields }: StoredAgentDraft) =>
    JSON.stringify({ ...fields, remote_agent_id: remote_agent_id ?? "", qoder_agent_id });
  return comparable(a) === comparable(b);
}
