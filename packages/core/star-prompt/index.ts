"use client";

import { queryOptions } from "@tanstack/react-query";
import { create } from "zustand";
import { api } from "../api";
import { ApiError } from "../api/errors";
import { issueKeys } from "../issues/queries";
import { useAuthStore } from "../auth";
import { defaultStorage } from "../platform/storage";
import type { User } from "../types";

const DAY_MS = 24 * 60 * 60 * 1000;

// Mirrors server/internal/handler/star_prompt.go, which has the final say.
// The client checks first only so it does not ask for a showing it cannot get.
export const STAR_PROMPT_MAX_SHOWINGS = 3;
export const STAR_PROMPT_COOLDOWN_MS = 7 * DAY_MS;
/** Clean completed tasks across agents & surfaces before asking for a star. */
export const STAR_PROMPT_MIN_CLEAN_TASKS = 3;
/** Backward-compatible alias for the minimum completed work threshold. */
export const STAR_PROMPT_MIN_AGENT_DONE_ISSUES = STAR_PROMPT_MIN_CLEAN_TASKS;

const CLEAN_TASKS_STORAGE_PREFIX = "multica.star_prompt.clean_tasks.";
const MAX_RECENT_TASK_KEYS = 50;

interface StoredCleanTasks {
  count: number;
  recentKeys: string[];
}

type StarPromptUser = Pick<
  User,
  | "star_prompt_shown_count"
  | "star_prompt_last_shown_at"
  | "star_prompt_starred_at"
>;

/**
 * Whether the user may be shown the star prompt now, based on showing history
 * and cooldown. False when the server cannot record showings
 * (`star_prompt_shown_count` undefined): a prompt it cannot count would come
 * back forever.
 */
export function starPromptDue(user: StarPromptUser | null, now: number): boolean {
  if (!user || user.star_prompt_shown_count === undefined) return false;
  if (user.star_prompt_starred_at) return false;
  if (user.star_prompt_shown_count >= STAR_PROMPT_MAX_SHOWINGS) return false;
  if (user.star_prompt_last_shown_at) {
    const lastShown = Date.parse(user.star_prompt_last_shown_at);
    if (!Number.isFinite(lastShown) || now - lastShown < STAR_PROMPT_COOLDOWN_MS) return false;
  }
  return true;
}

function readCleanTasks(userId: string): StoredCleanTasks {
  try {
    const raw = defaultStorage.getItem(`${CLEAN_TASKS_STORAGE_PREFIX}${userId}`);
    if (!raw) return { count: 0, recentKeys: [] };
    const parsed = JSON.parse(raw) as Partial<StoredCleanTasks>;
    const count =
      typeof parsed.count === "number" && Number.isFinite(parsed.count) && parsed.count >= 0
        ? Math.floor(parsed.count)
        : 0;
    const recentKeys = Array.isArray(parsed.recentKeys)
      ? parsed.recentKeys.filter((k): k is string => typeof k === "string" && k.length > 0)
      : [];
    return { count, recentKeys: recentKeys.slice(-MAX_RECENT_TASK_KEYS) };
  } catch {
    return { count: 0, recentKeys: [] };
  }
}

function writeCleanTasks(userId: string, state: StoredCleanTasks): void {
  try {
    defaultStorage.setItem(
      `${CLEAN_TASKS_STORAGE_PREFIX}${userId}`,
      JSON.stringify({
        count: state.count,
        recentKeys: state.recentKeys.slice(-MAX_RECENT_TASK_KEYS),
      }),
    );
  } catch {
    // Storage quota or private browsing; keep in-memory flow non-fatal.
  }
}

export function getCleanTaskCount(userId: string | undefined): number {
  if (!userId) return 0;
  return readCleanTasks(userId).count;
}

export function hasRecordedCleanTask(key: string): boolean {
  const userId = currentUserId();
  if (!userId || !key) return false;
  return readCleanTasks(userId).recentKeys.includes(key);
}

export function recordCleanTaskKey(userId: string | undefined, key: string): number {
  if (!userId || !key) return 0;
  const prev = readCleanTasks(userId);
  if (prev.recentKeys.includes(key)) {
    return prev.count;
  }
  const next: StoredCleanTasks = {
    count: prev.count + 1,
    recentKeys: [...prev.recentKeys, key].slice(-MAX_RECENT_TASK_KEYS),
  };
  writeCleanTasks(userId, next);
  return next.count;
}

/** Capability probe state for direct local `gh` starring. */
export type GithubStarStatus = "starred" | "not_starred" | "unavailable";

interface GithubStarLocalState {
  status: GithubStarStatus | null;
  setStatus: (status: GithubStarStatus) => void;
  reset: () => void;
}

/**
 * Keeps StarPrompt and HelpLauncher in sync within the current app session
 * without repeating local CLI probes.
 */
export const useGithubStarLocalStore = create<GithubStarLocalState>((set) => ({
  status: null,
  setStatus: (status) => set({ status }),
  reset: () => set({ status: null }),
}));

/** A real completed agent deliverable that can earn a star prompt. */
export interface StarPromptMoment {
  wsId: string;
  source: "issue_done" | "task_completed";
  agentId?: string;
  issueId?: string;
  taskId?: string;
  chatSessionId?: string;
  /** Deduplicated clean completed tasks recorded for the signed-in user. */
  completedCount: number;
}

interface StarPromptStore {
  moment: StarPromptMoment | null;
  reportAgentIssueDone: (input: { wsId: string; agentId: string; issueId: string }) => void;
  reportTaskCompleted: (input: {
    wsId: string;
    taskId: string;
    agentId?: string;
    issueId?: string;
    chatSessionId?: string;
  }) => void;
  clearMoment: () => void;
}

function currentUserId(): string | undefined {
  return typeof useAuthStore.getState === "function" ? useAuthStore.getState().user?.id : undefined;
}

export const useStarPromptStore = create<StarPromptStore>((set) => ({
  moment: null,
  reportAgentIssueDone: ({ wsId, agentId, issueId }) => {
    const completedCount = recordCleanTaskKey(currentUserId(), `issue:${issueId}`);
    set({
      moment: {
        wsId,
        source: "issue_done",
        agentId,
        issueId,
        completedCount,
      },
    });
  },
  reportTaskCompleted: ({ wsId, taskId, agentId, issueId, chatSessionId }) => {
    // Deduplicate by deliverable outcome: an issue's agent run finishing and
    // the user later marking that same issue Done share one `issue:<id>` key
    // so a single issue never counts twice.
    const dedupKey = issueId ? `issue:${issueId}` : `task:${taskId}`;
    const completedCount = recordCleanTaskKey(currentUserId(), dedupKey);
    set({
      moment: {
        wsId,
        source: "task_completed",
        agentId,
        issueId,
        taskId,
        chatSessionId,
        completedCount,
      },
    });
  },
  clearMoment: () => set({ moment: null }),
}));

/** Issues assigned to one agent in the workspace whose status is in the done category. */
export function agentDoneIssueCountOptions(wsId: string, agentId: string) {
  return queryOptions({
    queryKey: [...issueKeys.all(wsId), "done-count-by-agent", agentId] as const,
    queryFn: async () => {
      const res = await api.listIssues({
        workspace_id: wsId,
        status_categories: ["done"],
        assignee_filters: [{ type: "agent", id: agentId }],
        limit: 1,
      });
      return res.total;
    },
    staleTime: 0,
  });
}

function applyUser(requesterId: string, user: User) {
  const current = useAuthStore.getState().user;
  // The response can land after a logout or an account switch.
  if (current?.id !== requesterId || user.id !== requesterId) return;
  useAuthStore.getState().setUser({
    ...current,
    star_prompt_shown_count: user.star_prompt_shown_count,
    star_prompt_last_shown_at: user.star_prompt_last_shown_at,
    star_prompt_starred_at: user.star_prompt_starred_at,
  });
}

/**
 * Asks the server for one showing. True means show the prompt now; false means
 * another tab or device took it, the deployment turned the prompt off, or the
 * request failed.
 */
export async function claimStarPromptShowing(): Promise<boolean> {
  const requester = useAuthStore.getState().user;
  if (!requester) return false;
  try {
    applyUser(requester.id, await api.claimStarPromptShowing());
    return true;
  } catch {
    return false;
  }
}

/** Retires the prompt for good once a GitHub star is confirmed. */
export async function markStarPromptStarred(): Promise<void> {
  const requester = useAuthStore.getState().user;
  if (!requester) return;
  applyUser(requester.id, { ...requester, star_prompt_starred_at: new Date().toISOString() });
  applyUser(requester.id, await api.markStarPromptStarred());
}

/**
 * Permanently retires the prompt when the user chooses "Don't ask again",
 * without marking them as having starred on GitHub.
 *
 * Only treats HTTP 404 (older servers predating `/api/me/star-prompt/dismiss`)
 * as a local-only compatibility fallback; real server/network failures (e.g.
 * 503) propagate so the caller can keep the card open and let the user retry.
 */
export async function dismissStarPromptPermanently(): Promise<void> {
  const requester = useAuthStore.getState().user;
  if (!requester) return;
  try {
    applyUser(requester.id, await api.dismissStarPrompt());
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) {
      applyUser(requester.id, {
        ...requester,
        star_prompt_shown_count: Math.max(
          requester.star_prompt_shown_count ?? 0,
          STAR_PROMPT_MAX_SHOWINGS,
        ),
        star_prompt_last_shown_at: requester.star_prompt_last_shown_at ?? new Date().toISOString(),
      });
      return;
    }
    throw err;
  }
}
