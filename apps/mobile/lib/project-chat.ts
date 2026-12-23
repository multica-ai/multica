import { MULTICA_V1_FLAG } from "@multica/core/feature-flags/keys";
import type {
  ChatMessage,
  ChatPendingTask,
  ChatQueuedTask,
  Project,
  Workspace,
} from "@multica/core/types";

export interface ProjectChatAccessContext {
  workbenchEnabled: boolean;
  userId: string | null | undefined;
  isGuest: boolean;
}

export function isProjectWorkbenchEnabled(
  workspace: Pick<Workspace, "feature_flags"> | null | undefined,
): boolean {
  return workspace?.feature_flags?.[MULTICA_V1_FLAG] === true;
}

export function hasProjectChat(project: Project | null | undefined): boolean {
  return Boolean(project?.lead_agent_id) && Boolean(project?.chat_session_id);
}

export function isProjectChatOwner(
  project: Project | null | undefined,
  userId: string | null | undefined,
): boolean {
  if (!project) return false;
  return (
    !project.chat_session_owner_id ||
    (Boolean(userId) && project.chat_session_owner_id === userId)
  );
}

export function canUseProjectChat(
  project: Project | null | undefined,
  ctx: ProjectChatAccessContext,
): boolean {
  if (!project || !ctx.workbenchEnabled || ctx.isGuest) return false;
  return hasProjectChat(project) && isProjectChatOwner(project, ctx.userId);
}

export function canActivateProjectChat(
  project: Project | null | undefined,
  ctx: ProjectChatAccessContext,
): boolean {
  if (!project || !ctx.workbenchEnabled || ctx.isGuest) return false;
  if (project.archived_at) return false;
  return !hasProjectChat(project) && isProjectChatOwner(project, ctx.userId);
}

/**
 * Kickoff, automated project check-ins, and wakeup turns are managed outside
 * the human follow-up queue so they never show up as queued user bubbles.
 * Mirrors web's `isSpaceUserQueuedTask`.
 */
export function isProjectUserQueuedTask(task: ChatQueuedTask): boolean {
  return Boolean(
    task.message_id &&
      !task.wakeup_id &&
      (!task.message_kind || task.message_kind === "message"),
  );
}

export function isPendingChatTurnVisible(
  messages: ChatMessage[],
  pendingTask: ChatPendingTask | null | undefined,
): boolean {
  const pendingTaskId = pendingTask?.task_id ?? null;
  if (!pendingTaskId) return false;
  return !messages.some(
    (m) => m.role === "assistant" && m.task_id === pendingTaskId,
  );
}

export function shouldShowChatEmptyState(params: {
  visibleMessages: ChatMessage[];
  pendingTask: ChatPendingTask | null | undefined;
  queuedCount: number;
}): boolean {
  if (params.visibleMessages.length > 0) return false;
  if (params.queuedCount > 0) return false;
  return !isPendingChatTurnVisible(params.visibleMessages, params.pendingTask);
}

// Older servers keep the room and project lead bound together.
export function projectChatRecipientId(project: Pick<Project, "chat_session_agent_id" | "lead_agent_id"> | undefined | null) {
  return project?.chat_session_agent_id ?? project?.lead_agent_id ?? null;
}

export function projectChatDraftKey(projectId: string): string {
  return `project-workbench:${projectId}`;
}
